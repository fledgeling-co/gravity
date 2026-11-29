package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/gemapi"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/redact"
)

// Background Gemini API slash commands (GAPI-1/3, TUI-14). /research can run
// for up to 90 minutes and the other media/file commands block on HTTP or a
// subprocess, so none of them may run inside the Bubble Tea Update callback:
// each is started as a cancellable background job bound to the TUI's lifetime
// context and reported through /jobs (list, `/jobs show <id>`, `/jobs stop
// <id>`). Quitting the TUI or /clear cancels every job still running.

// gapiJobPrefix distinguishes Gemini API job ids from shell job ids in /jobs.
const gapiJobPrefix = "api-"

// gapiSlashCommands are the Gemini API slash commands that run as background
// jobs.
var gapiSlashCommands = map[string]bool{
	"/research": true, "/image": true, "/analyze": true, "/files": true,
	"/tts": true, "/music": true, "/video": true, "/transcribe": true,
}

type gapiJob struct {
	id      string
	command string
	started time.Time
	ended   time.Time
	done    bool
	code    int
	cancel  context.CancelFunc
	out     syncBuffer
}

// syncBuffer is a goroutine-safe output sink for one job.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// gapiSlashJobs tracks one TUI session's background Gemini API jobs.
type gapiSlashJobs struct {
	mu     sync.Mutex
	parent context.Context
	seq    int
	jobs   map[string]*gapiJob
	wg     sync.WaitGroup
}

func newGapiSlashJobs(parent context.Context) *gapiSlashJobs {
	if parent == nil {
		parent = context.Background()
	}
	return &gapiSlashJobs{parent: parent, jobs: map[string]*gapiJob{}}
}

// start runs fn as a background job and returns its id immediately.
func (m *gapiSlashJobs) start(command string, fn func(ctx context.Context, w, errW io.Writer) int) string {
	ctx, cancel := context.WithCancel(m.parent)
	m.mu.Lock()
	m.seq++
	j := &gapiJob{id: gapiJobPrefix + strconv.Itoa(m.seq), command: command, started: time.Now(), cancel: cancel}
	m.jobs[j.id] = j
	m.wg.Add(1)
	m.mu.Unlock()
	go func() {
		defer m.wg.Done()
		defer cancel()
		code := fn(ctx, &j.out, &j.out)
		if ctx.Err() != nil && code != outcome.ExitDone {
			code = outcome.ExitInterrupted
		}
		m.mu.Lock()
		j.done, j.code, j.ended = true, code, time.Now()
		m.mu.Unlock()
	}()
	return j.id
}

// owns reports whether id names one of this manager's jobs.
func (m *gapiSlashJobs) owns(id string) bool {
	if m == nil || !strings.HasPrefix(id, gapiJobPrefix) {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.jobs[id]
	return ok
}

// cancel stops one job and reports it.
func (m *gapiSlashJobs) cancel(id string) string {
	m.mu.Lock()
	j, ok := m.jobs[id]
	m.mu.Unlock()
	if !ok {
		return "no job " + id
	}
	j.cancel()
	return "stopped " + id
}

// cancelAll stops every running job and waits for each to return, so no
// request or gemini-api child outlives the session.
func (m *gapiSlashJobs) cancelAll() {
	if m == nil {
		return
	}
	m.mu.Lock()
	for _, j := range m.jobs {
		j.cancel()
	}
	m.mu.Unlock()
	m.wg.Wait()
}

func (m *gapiSlashJobs) sortedIDs() []string {
	ids := make([]string, 0, len(m.jobs))
	for id := range m.jobs {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(a, b int) bool {
		na, _ := strconv.Atoi(strings.TrimPrefix(ids[a], gapiJobPrefix))
		nb, _ := strconv.Atoi(strings.TrimPrefix(ids[b], gapiJobPrefix))
		return na < nb
	})
	return ids
}

// lines renders every job's id, command and state for /jobs; "" when none.
func (m *gapiSlashJobs) lines() string {
	if m == nil {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var b strings.Builder
	for _, id := range m.sortedIDs() {
		j := m.jobs[id]
		state := "running " + time.Since(j.started).Round(time.Second).String()
		if j.done {
			state = fmt.Sprintf("exited %d", j.code)
		}
		fmt.Fprintf(&b, "%s  %s  %s\n", j.id, state, j.command)
	}
	return strings.TrimRight(b.String(), "\n")
}

// show renders one job's output so far, redacted.
func (m *gapiSlashJobs) show(id string, red *redact.Redactor) (string, bool) {
	if m == nil {
		return "", false
	}
	m.mu.Lock()
	j, ok := m.jobs[id]
	var done bool
	var code int
	if ok {
		done, code = j.done, j.code
	}
	m.mu.Unlock()
	if !ok {
		return "", false
	}
	out := strings.TrimRight(j.out.String(), "\n")
	if red != nil {
		out = red.Redact(out)
	}
	state := "running"
	if done {
		state = fmt.Sprintf("exited %d", code)
	}
	if out == "" {
		out = "(no output yet)"
	}
	return fmt.Sprintf("%s  %s  %s\n%s", j.id, state, j.command, out), true
}

// startGapiSlash validates and starts a Gemini API slash command as a
// background job, returning the note the TUI shows immediately. Arguments are
// tokenised like a shell (quotes group, paths with spaces stay whole). ZDR
// (MODEL-14) is checked against the live /zdr state before anything starts.
func startGapiSlash(jobs *gapiSlashJobs, name, arg string, zdr bool, red *redact.Redactor) string {
	var gate strings.Builder
	if !gemapiZDRAllowed(zdr, &gate) {
		return strings.TrimSpace(gate.String())
	}
	tokens, err := splitShellTokens(arg)
	if err != nil {
		return fmt.Sprintf("%s: %v", name, err)
	}
	tool := strings.TrimPrefix(name, "/")
	var run func(ctx context.Context, w, errW io.Writer) int
	switch name {
	case "/tts", "/music", "/video", "/transcribe":
		args := append([]string(nil), tokens...)
		// Synchronous zero-I/O preflight so missing CLI or API key surfaces immediately.
		bin, _ := gemapi.CLIAvailable(os.Getenv("GEMINI_API_BIN"))
		if _, serr := gemapi.SpawnMediaContext(context.Background(), bin, tool, resolveAPIKey(), args); serr != nil {
			return "gty: " + serr.Error()
		}
		run = func(ctx context.Context, w, errW io.Writer) int { return runMediaCmd(ctx, tool, args, w, errW) }
	default:
		inv, perr := cli.Parse(append([]string{tool}, tokens...))
		if perr != nil {
			return perr.Error()
		}
		switch name {
		case "/research":
			pos := leafArgs(inv)
			statusID := strings.TrimSpace(inv.Flags["status"])
			resumeID := strings.TrimSpace(inv.Flags["resume"])
			question := strings.TrimSpace(strings.Join(pos, " "))
			if statusID == "" && resumeID == "" && question == "" {
				return `gty research: needs a question (or --status=<id> / --resume=<id>), e.g. gty research "what changed in Go 1.26"`
			}
			if raw := strings.TrimSpace(inv.Flags["timeout"]); raw != "" {
				if d, derr := time.ParseDuration(raw); derr != nil || d <= 0 {
					return fmt.Sprintf("gty research: invalid --timeout %q (use a Go duration like 90m or 2h)", raw)
				}
			}
			if resolveAPIKey() == "" {
				return "gty: Deep Research needs an api-key account with billing (AUTH-16): run gty auth login and select an api-key account, or set GEMINI_API_KEY; see gty usage --explain"
			}
			run = func(ctx context.Context, w, errW io.Writer) int {
				return runResearchCmd(ctx, pos, inv.Flags, inv.Bools["max"], w, errW, 0)
			}
		case "/image":
			pos := leafArgs(inv)
			if strings.TrimSpace(strings.Join(pos, " ")) == "" {
				return `gty image: needs a prompt, e.g. gty image "minimalist dark blueprint"`
			}
			if resolveAPIKey() == "" {
				return "gty: image needs an api-key account with billing (AUTH-16): run gty auth login and select an api-key account, or set GEMINI_API_KEY; see gty usage --explain"
			}
			run = func(ctx context.Context, w, errW io.Writer) int { return runImageCmd(ctx, pos, inv.Flags, w, errW) }
		case "/analyze":
			pos := leafArgs(inv)
			if len(pos) == 0 {
				return `gty analyze: needs a file path, e.g. gty analyze diagram.png "describe the architecture"`
			}
			if resolveAPIKey() == "" {
				return "gty: analyze needs an api-key account with billing (AUTH-16): run gty auth login and select an api-key account, or set GEMINI_API_KEY; see gty usage --explain"
			}
			run = func(ctx context.Context, w, errW io.Writer) int {
				return runAnalyzeCmd(ctx, pos, inv.Flags, w, errW)
			}
		case "/files":
			switch inv.Command {
			case "list", "":
			case "delete":
				if len(inv.Positionals) == 0 {
					return "gty files delete: needs a file name (e.g. files/abc123)"
				}
			default:
				return fmt.Sprintf("gty files: unknown subcommand %q (use list or delete)", inv.Command)
			}
			if resolveAPIKey() == "" {
				return "gty: files needs an api-key account with billing (AUTH-16): run gty auth login and select an api-key account, or set GEMINI_API_KEY; see gty usage --explain"
			}
			run = func(ctx context.Context, w, errW io.Writer) int {
				return runFilesCmd(ctx, inv.Command, inv.Positionals, w, errW)
			}
		default:
			return "unknown Gemini API command " + name
		}
	}
	label := name
	if strings.TrimSpace(arg) != "" {
		label = name + " " + arg
	}
	if red != nil {
		label = red.Redact(label)
	}
	id := jobs.start(label, run)
	return fmt.Sprintf("%s started in the background as %s — /jobs lists it, /jobs show %s prints its output, /jobs stop %s cancels it", name, id, id, id)
}
