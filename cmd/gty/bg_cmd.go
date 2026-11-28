package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	xterm "github.com/charmbracelet/x/term"

	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/daemon"
	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/session"
	"github.com/fledgeling-co/gravity/internal/theme"
	"github.com/fledgeling-co/gravity/internal/tui"
)

// Wave 3B Opt-In Detached Sessions (`--bg`, `gty attach|logs|stop|queue`) and
// `gty agents` Active/Settled Inbox Dashboard (PRD v2 TUI-31, PERF-3).
//
// Zero background processes are ever started unless the user explicitly invokes
// `--bg` (`cmdBgStart`). Listing, inspecting, and opening `gty agents` never
// launch a daemon.

var (
	_ tui.BgSessionManager = (*bgSessionManager)(nil)
	_ tui.AgentsDashStore  = (*agentsDashAdapter)(nil)
)

// bgSessionManager implements the frozen Wave 0 tui.BgSessionManager contract
// backed by internal/daemon's opt-in Unix domain socket protocol.
type bgSessionManager struct {
	root string
	cwd  string
}

func newBgSessionManager(root, cwd string) *bgSessionManager {
	if strings.TrimSpace(root) == "" {
		root = daemon.DefaultRoot()
	}
	return &bgSessionManager{root: root, cwd: cwd}
}

func (m *bgSessionManager) List(_ context.Context) ([]tui.BgSessionInfo, error) {
	metas, err := daemon.List(m.root)
	if err != nil {
		return nil, err
	}
	out := make([]tui.BgSessionInfo, 0, len(metas))
	for _, meta := range metas {
		out = append(out, tui.BgSessionInfo{
			ID:        meta.ID,
			Title:     meta.Title,
			WorkDir:   meta.WorkDir,
			Status:    meta.Status,
			PID:       meta.PID,
			StartedAt: meta.StartedAt,
			UpdatedAt: meta.UpdatedAt,
			LastLine:  meta.LastLine,
		})
	}
	return out, nil
}

func (m *bgSessionManager) Attach(ctx context.Context, id string) (string, error) {
	resolved, err := daemon.Resolve(m.root, id)
	if err != nil {
		return "", err
	}
	live, err := daemon.Ping(ctx, m.root, resolved.ID)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("attached to %s (%s, pid %d)", live.ID, live.Status, live.PID), nil
}

func (m *bgSessionManager) Stop(ctx context.Context, id string) error {
	resolved, err := daemon.Resolve(m.root, id)
	if err != nil {
		return err
	}
	return daemon.Stop(ctx, m.root, resolved.ID)
}

func (m *bgSessionManager) Logs(ctx context.Context, id string, tail int) (string, error) {
	resolved, err := daemon.Resolve(m.root, id)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	red := workspaceRedactor(m.cwd)
	if err := daemon.Logs(ctx, m.root, resolved.ID, daemon.LogOptions{
		Tail:     tail,
		Redactor: red,
	}, &buf); err != nil {
		return "", err
	}
	return buf.String(), nil
}

// agentsDashAdapter implements tui.AgentsDashStore by merging opt-in detached
// background sessions (internal/daemon) with persisted sessions (internal/session)
// and extracting readable nested subagent audit threads from session events.
type agentsDashAdapter struct {
	bgRoot   string
	sessRoot string
	cwd      string
}

func newAgentsDashAdapter(bgRoot, sessRoot, cwd string) *agentsDashAdapter {
	if strings.TrimSpace(bgRoot) == "" {
		bgRoot = daemon.DefaultRoot()
	}
	if strings.TrimSpace(sessRoot) == "" {
		sessRoot = session.DefaultRoot()
	}
	return &agentsDashAdapter{
		bgRoot:   bgRoot,
		sessRoot: sessRoot,
		cwd:      cwd,
	}
}

func (a *agentsDashAdapter) List(_ context.Context) ([]tui.AgentSessionItem, error) {
	bgList, err := daemon.List(a.bgRoot)
	if err != nil {
		return nil, err
	}
	sessList, err := session.List(a.sessRoot, session.Query{IncludeArchived: false})
	if err != nil {
		return nil, err
	}

	// Track which persisted sessions are linked to a detached supervisor so we
	// don't emit duplicate cards for the same run.
	linkedSess := make(map[string]bool, len(bgList))
	out := make([]tui.AgentSessionItem, 0, len(bgList)+len(sessList))

	for _, b := range bgList {
		if b.SessionID != "" {
			linkedSess[b.SessionID] = true
		}
		var subs []tui.SubagentThread
		if b.SessionID != "" {
			subs, _ = loadSubagentThreads(a.sessRoot, b.SessionID, a.cwd)
		}
		out = append(out, tui.AgentSessionItem{
			ID:            b.ID,
			Title:         b.Title,
			WorkDir:       b.WorkDir,
			Branch:        b.Branch,
			Status:        b.Status,
			Detached:      true,
			PID:           b.PID,
			StartedAt:     b.StartedAt,
			UpdatedAt:     b.UpdatedAt,
			LastLine:      b.LastLine,
			NeedsApproval: b.NeedsApproval || b.Status == daemon.StatusNeedsApproval,
			Settled:       b.Settled,
			SnoozedUntil:  b.SnoozedUntil,
			Subagents:     subs,
		})
	}

	for _, s := range sessList {
		if linkedSess[s.ID] {
			continue
		}
		status := mapSessionOutcomeToDashStatus(s.Outcome, s.Locked)
		subs, _ := loadSubagentThreads(a.sessRoot, s.ID, a.cwd)
		out = append(out, tui.AgentSessionItem{
			ID:           s.ID,
			Title:        s.Title,
			WorkDir:      s.WorkDir,
			Branch:       s.GitBranch,
			Status:       status,
			Detached:     false,
			UpdatedAt:    s.UpdatedAt,
			Settled:      s.Settled,
			SnoozedUntil: s.SnoozedUntil,
			Subagents:    subs,
		})
	}
	return out, nil
}

func (a *agentsDashAdapter) SetSettled(_ context.Context, id string, settled bool) error {
	updated := false
	if m, err := daemon.Inspect(a.bgRoot, id); err == nil {
		if serr := daemon.SetSettled(a.bgRoot, m.ID, settled); serr != nil {
			return serr
		}
		updated = true
		if m.SessionID != "" {
			_ = session.SetSettled(a.sessRoot, m.SessionID, settled)
		}
	}
	if err := session.SetSettled(a.sessRoot, id, settled); err == nil {
		updated = true
	} else if !updated {
		return err
	}
	return nil
}

func (a *agentsDashAdapter) SetSnoozed(_ context.Context, id string, until time.Time) error {
	updated := false
	if m, err := daemon.Inspect(a.bgRoot, id); err == nil {
		if serr := daemon.SetSnoozed(a.bgRoot, m.ID, until); serr != nil {
			return serr
		}
		updated = true
		if m.SessionID != "" {
			_ = session.SetSnoozed(a.sessRoot, m.SessionID, until)
		}
	}
	if err := session.SetSnoozed(a.sessRoot, id, until); err == nil {
		updated = true
	} else if !updated {
		return err
	}
	return nil
}

func (a *agentsDashAdapter) Stop(ctx context.Context, id string) error {
	return daemon.Stop(ctx, a.bgRoot, id)
}

func (a *agentsDashAdapter) SubagentThreads(_ context.Context, id string) ([]tui.SubagentThread, error) {
	sessID := id
	if m, err := daemon.Inspect(a.bgRoot, id); err == nil && m.SessionID != "" {
		sessID = m.SessionID
	}
	return loadSubagentThreads(a.sessRoot, sessID, a.cwd)
}

func mapSessionOutcomeToDashStatus(out string, locked bool) string {
	if locked {
		return daemon.StatusRunning
	}
	switch strings.ToLower(strings.TrimSpace(out)) {
	case "done", "completed":
		return daemon.StatusCompleted
	case "error", "failed", "refused", "budget":
		return daemon.StatusFailed
	case "interrupted", "stopped", "cancelled":
		return daemon.StatusStopped
	default:
		return "open"
	}
}

// loadSubagentThreads reads persisted session events read-only and extracts
// every `delegate` subagent invocation and its tool/output audit log, scrubbing
// all text through Gravity's secret redactor (`t3code#538`, `codex#28058`).
func loadSubagentThreads(sessRoot, sessID, cwd string) ([]tui.SubagentThread, error) {
	if strings.TrimSpace(sessID) == "" {
		return nil, nil
	}
	s, err := session.Open(sessRoot, sessID)
	if err != nil {
		return nil, nil
	}
	defer s.Close()

	evs, err := s.Events()
	if err != nil {
		return nil, err
	}
	red := workspaceRedactor(cwd)
	scrub := func(v string) string {
		if v == "" {
			return ""
		}
		if red != nil {
			v = red.Redact(v)
		}
		return redact.Redact(v)
	}

	var threads []tui.SubagentThread
	pendingIdx := map[string]int{} // call_id -> index in threads
	seqNum := 0

	for _, ev := range evs {
		switch ev.Type {
		case session.EventToolCall:
			name, _ := ev.Data["name"].(string)
			if name != "delegate" {
				continue
			}
			seqNum++
			args, _ := ev.Data["args"].(map[string]any)
			kind, _ := args["kind"].(string)
			if kind == "" {
				kind = "subagent"
			}
			promptText, _ := args["prompt"].(string)
			callID, _ := ev.Data["id"].(string)
			if callID == "" {
				callID = fmt.Sprintf("sub-%d", seqNum)
			}
			th := tui.SubagentThread{
				ID:        callID,
				Kind:      scrub(kind),
				Prompt:    scrub(promptText),
				Status:    "running",
				StartedAt: ev.Time,
				UpdatedAt: ev.Time,
				Steps: []tui.SubagentStep{{
					Seq:     1,
					Time:    ev.Time,
					Tool:    "delegate(" + scrub(kind) + ")",
					Summary: session.SanitizeWindowTitle(scrub(promptText)),
				}},
			}
			pendingIdx[callID] = len(threads)
			threads = append(threads, th)

		case session.EventToolResult:
			name, _ := ev.Data["name"].(string)
			callID, _ := ev.Data["id"].(string)
			idx, ok := pendingIdx[callID]
			if !ok && name == "delegate" {
				// Match most recent still-running delegate thread when call ID wasn't stamped.
				for i := len(threads) - 1; i >= 0; i-- {
					if threads[i].Status == "running" {
						idx = i
						ok = true
						break
					}
				}
			}
			if !ok {
				continue
			}
			outText := extractEventOutput(ev.Data)
			errText, _ := ev.Data["error"].(string)
			isErr := errText != ""
			if b, ok := ev.Data["is_error"].(bool); ok && b {
				isErr = true
			}
			threads[idx].UpdatedAt = ev.Time
			if isErr {
				threads[idx].Status = "failed"
				msg := scrub(errText)
				if msg == "" {
					msg = scrub(outText)
				}
				threads[idx].Output = msg
				threads[idx].Steps = append(threads[idx].Steps, tui.SubagentStep{
					Seq:     len(threads[idx].Steps) + 1,
					Time:    ev.Time,
					Tool:    "result",
					Summary: "subagent failed",
					Output:  msg,
					IsError: true,
				})
			} else {
				threads[idx].Status = "done"
				cleanOut := scrub(outText)
				threads[idx].Output = cleanOut
				threads[idx].Steps = append(threads[idx].Steps, tui.SubagentStep{
					Seq:     len(threads[idx].Steps) + 1,
					Time:    ev.Time,
					Tool:    "result",
					Summary: "completed",
					Output:  cleanOut,
				})
			}
		}
	}
	return threads, nil
}

func extractEventOutput(data map[string]any) string {
	for _, k := range []string{"output", "result", "text", "content"} {
		if s, ok := data[k].(string); ok && s != "" {
			return s
		}
	}
	if res, ok := data["response"].(map[string]any); ok {
		for _, k := range []string{"output", "result", "text"} {
			if s, ok := res[k].(string); ok && s != "" {
				return s
			}
		}
	}
	return ""
}

func workspaceRedactor(cwd string) *redact.Redactor {
	r := redactorFor(cwd)
	if cwd != "" {
		rescanSecrets(cwd, r)
	}
	return r
}

// --- CLI Subcommand Handlers (TUI-31) ---------------------------------------

// cmdBgStart launches a strictly opt-in detached background session supervisor
// (`gty --bg -p "<prompt>"`, TUI-31, PERF-3).
func cmdBgStart(inv cli.Invocation, w io.Writer) int {
	cwd, _ := os.Getwd()
	return cmdBgStartIn(daemon.DefaultRoot(), cwd, inv, "", nil, w, os.Stderr)
}

func cmdBgStartIn(bgRoot, cwd string, inv cli.Invocation, bin string, customArgs []string, w, errW io.Writer) int {
	promptText := strings.TrimSpace(inv.Flags["prompt"])
	if promptText == "" {
		parts := leafArgs(inv)
		promptText = strings.TrimSpace(strings.Join(parts, " "))
	}
	if promptText == "" {
		fmt.Fprintln(errW, "gty --bg: a prompt is required (use -p \"<prompt>\" or pass prompt text)")
		return outcome.ExitUsage
	}

	args := customArgs
	if len(args) == 0 {
		args = []string{"__bg-supervise", "--prompt", promptText}
		if p := strings.TrimSpace(inv.Flags["permission"]); p != "" {
			args = append(args, "--permission", p)
		}
		if b := strings.TrimSpace(inv.Flags["backend"]); b != "" {
			args = append(args, "--backend", b)
		}
		if inv.Bools["keep-idle"] {
			args = append(args, "--keep-idle")
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	meta, err := daemon.StartDetached(ctx, bgRoot, daemon.StartOptions{
		ID:       inv.Flags["id"],
		Title:    inv.Flags["title"],
		WorkDir:  cwd,
		Prompt:   promptText,
		Binary:   bin,
		Args:     args,
		Redactor: workspaceRedactor(cwd),
	})
	if err != nil {
		return writeBgError(errW, "gty --bg", err)
	}

	if inv.Bools["json"] {
		enc := json.NewEncoder(w)
		_ = enc.Encode(meta)
		return outcome.ExitDone
	}
	fmt.Fprintf(w, "started background session %s (pid %d, status %s)\n", meta.ID, meta.PID, meta.Status)
	return outcome.ExitDone
}

// cmdBgAttach connects to a running detached background session (`gty attach <id|title>`).
func cmdBgAttach(inv cli.Invocation, w io.Writer) int {
	return cmdBgAttachIn(daemon.DefaultRoot(), inv, os.Stdin, w, os.Stderr)
}

func cmdBgAttachIn(bgRoot string, inv cli.Invocation, in io.Reader, w, errW io.Writer) int {
	args := leafArgs(inv)
	if len(args) == 0 {
		fmt.Fprintln(errW, "usage: gty attach <id|title>")
		return outcome.ExitUsage
	}
	target := strings.Join(args, " ")
	m, err := daemon.Resolve(bgRoot, target)
	if err != nil {
		return writeBgError(errW, "gty attach", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := daemon.Attach(ctx, bgRoot, m.ID, in, w); err != nil {
		return writeBgError(errW, "gty attach", err)
	}
	return outcome.ExitDone
}

// cmdBgLogs streams redacted output from a detached session (`gty logs <id|title> [--tail N] [--follow]`).
func cmdBgLogs(inv cli.Invocation, w io.Writer) int {
	cwd, _ := os.Getwd()
	return cmdBgLogsIn(daemon.DefaultRoot(), cwd, inv, w, os.Stderr)
}

func cmdBgLogsIn(bgRoot, cwd string, inv cli.Invocation, w, errW io.Writer) int {
	args := leafArgs(inv)
	if len(args) == 0 {
		fmt.Fprintln(errW, "usage: gty logs <id|title> [--tail N] [--follow]")
		return outcome.ExitUsage
	}
	target := strings.Join(args, " ")
	m, err := daemon.Resolve(bgRoot, target)
	if err != nil {
		return writeBgError(errW, "gty logs", err)
	}

	tail := 0
	rawTail := strings.TrimSpace(inv.Flags["tail"])
	if rawTail == "" {
		rawTail = strings.TrimSpace(inv.Flags["n"])
	}
	if rawTail != "" {
		n, perr := strconv.Atoi(rawTail)
		if perr != nil || n < 0 {
			fmt.Fprintf(errW, "gty logs: --tail must be a non-negative integer, got %q\n", rawTail)
			return outcome.ExitUsage
		}
		tail = n
	}

	follow := inv.Bools["follow"] || inv.Bools["f"]
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := daemon.Logs(ctx, bgRoot, m.ID, daemon.LogOptions{
		Tail:     tail,
		Follow:   follow,
		Redactor: workspaceRedactor(cwd),
	}, w); err != nil {
		return writeBgError(errW, "gty logs", err)
	}
	return outcome.ExitDone
}

// cmdBgStop terminates a detached background session (`gty stop <id|title>`).
func cmdBgStop(inv cli.Invocation, w io.Writer) int {
	return cmdBgStopIn(daemon.DefaultRoot(), inv, w, os.Stderr)
}

func cmdBgStopIn(bgRoot string, inv cli.Invocation, w, errW io.Writer) int {
	args := leafArgs(inv)
	if len(args) == 0 {
		fmt.Fprintln(errW, "usage: gty stop <id|title>")
		return outcome.ExitUsage
	}
	target := strings.Join(args, " ")
	m, err := daemon.Resolve(bgRoot, target)
	if err != nil {
		return writeBgError(errW, "gty stop", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := daemon.Stop(ctx, bgRoot, m.ID); err != nil {
		return writeBgError(errW, "gty stop", err)
	}
	fmt.Fprintf(w, "stopped %s\n", m.ID)
	return outcome.ExitDone
}

// cmdBgQueue enqueues a follow-up prompt into a running detached session
// (`gty queue <id|title> "<msg>"`).
func cmdBgQueue(inv cli.Invocation, w io.Writer) int {
	return cmdBgQueueIn(daemon.DefaultRoot(), inv, w, os.Stderr)
}

func cmdBgQueueIn(bgRoot string, inv cli.Invocation, w, errW io.Writer) int {
	args := leafArgs(inv)
	if len(args) < 2 {
		fmt.Fprintln(errW, "usage: gty queue <id|title> \"<prompt>\"")
		return outcome.ExitUsage
	}
	target := args[0]
	promptText := strings.TrimSpace(strings.Join(args[1:], " "))
	if promptText == "" {
		fmt.Fprintln(errW, "gty queue: prompt cannot be empty")
		return outcome.ExitUsage
	}
	m, err := daemon.Resolve(bgRoot, target)
	if err != nil {
		return writeBgError(errW, "gty queue", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	updated, err := daemon.Queue(ctx, bgRoot, m.ID, promptText)
	if err != nil {
		return writeBgError(errW, "gty queue", err)
	}
	fmt.Fprintf(w, "queued prompt into %s (queue depth: %d)\n", updated.ID, updated.QueuedCount)
	return outcome.ExitDone
}

// cmdAgentsDash opens the interactive `gty agents` Active/Settled Inbox
// Dashboard on a TTY, or prints a concise Active/Settled listing when piped or
// passed `--list` / `--json` (TUI-31).
func cmdAgentsDash(inv cli.Invocation, w io.Writer) int {
	cwd, _ := os.Getwd()
	interactive := xterm.IsTerminal(os.Stdin.Fd()) && xterm.IsTerminal(os.Stdout.Fd())
	runProg := func(d tui.AgentsDash) (tui.AgentsDash, error) {
		p := tea.NewProgram(d)
		final, err := p.Run()
		if err != nil {
			return d, err
		}
		if out, ok := final.(tui.AgentsDash); ok {
			return out, nil
		}
		return d, nil
	}
	onOpen := func(item tui.AgentSessionItem) int {
		if item.Detached {
			return cmdBgAttachIn(daemon.DefaultRoot(), cli.Invocation{Command: item.ID}, os.Stdin, w, os.Stderr)
		}
		if sum, err := session.Inspect(session.DefaultRoot(), item.ID); err == nil {
			return launchResumedSessionTUI(session.DefaultRoot(), cwd, sum)
		}
		fmt.Fprintf(os.Stderr, "gty agents: unable to open session %q\n", item.ID)
		return outcome.ExitError
	}
	return cmdAgentsDashIn(daemon.DefaultRoot(), session.DefaultRoot(), cwd, inv, interactive, w, os.Stderr, runProg, onOpen)
}

func cmdAgentsDashIn(
	bgRoot, sessRoot, cwd string,
	inv cli.Invocation,
	interactive bool,
	w, errW io.Writer,
	runProgram func(tui.AgentsDash) (tui.AgentsDash, error),
	onOpen func(tui.AgentSessionItem) int,
) int {
	store := newAgentsDashAdapter(bgRoot, sessRoot, cwd)
	if !interactive || inv.Bools["list"] || inv.Bools["json"] {
		items, err := store.List(context.Background())
		if err != nil {
			fmt.Fprintln(errW, "gty agents:", err)
			return outcome.ExitError
		}
		if inv.Bools["json"] {
			enc := json.NewEncoder(w)
			_ = enc.Encode(items)
			return outcome.ExitDone
		}
		if len(items) == 0 {
			fmt.Fprintln(w, "no active or settled sessions")
			return outcome.ExitDone
		}
		now := time.Now()
		for _, it := range items {
			bucket := "active"
			if it.Settled || (!it.SnoozedUntil.IsZero() && it.SnoozedUntil.After(now)) ||
				(!it.NeedsApproval && !it.Unread && (it.Status == daemon.StatusCompleted || it.Status == daemon.StatusStopped || it.Status == daemon.StatusFailed)) {
				bucket = "settled"
			}
			kind := "session"
			if it.Detached {
				kind = "bg"
			}
			title := session.SanitizeWindowTitle(it.Title)
			if title == "" {
				title = "-"
			}
			branch := session.SanitizeWindowTitle(it.Branch)
			if branch == "" {
				branch = "-"
			}
			fmt.Fprintf(w, "%-7s  %-7s  %-10s  %-24s  %-14s  %s\n",
				bucket, kind, it.Status, it.ID, branch, title)
		}
		return outcome.ExitDone
	}

	caps := theme.Detect()
	dash := tui.NewAgentsDash(store,
		tui.WithDashTheme(caps, theme.Mode(setting("theme"))),
		tui.WithDashBgManager(newBgSessionManager(bgRoot, cwd)),
	)
	final, err := runProgram(dash)
	if err != nil {
		fmt.Fprintln(errW, "gty agents:", err)
		return outcome.ExitError
	}
	if chosen, ok := final.Opened(); ok && onOpen != nil {
		return onOpen(chosen)
	}
	return outcome.ExitDone
}

// runBgSupervisor executes inside an explicitly spawned `--bg` child process
// (`gty __bg-supervise`), wiring daemon.Supervisor to Gravity's real headless
// agent loop and session store.
func runBgSupervisor(args []string) int {
	return runBgSupervisorWithTurn(args, nil)
}

func runBgSupervisorWithTurn(args []string, turnOverride daemon.TurnFunc) int {
	var promptText, permission, backend string
	var keepIdle bool
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--prompt":
			if i+1 < len(args) {
				i++
				promptText = args[i]
			}
		case "--permission":
			if i+1 < len(args) {
				i++
				permission = args[i]
			}
		case "--backend":
			if i+1 < len(args) {
				i++
				backend = args[i]
			}
		case "--keep-idle":
			keepIdle = true
		}
	}
	if permission == "" {
		permission = defaultPermission()
	}

	cwd, _ := os.Getwd()
	bgRoot := strings.TrimSpace(os.Getenv("GRAVITY_BG_ROOT"))
	if bgRoot == "" {
		bgRoot = daemon.DefaultRoot()
	}
	bgID := strings.TrimSpace(os.Getenv("GRAVITY_BG_ID"))
	sockPath := strings.TrimSpace(os.Getenv("GRAVITY_BG_SOCK"))
	red := workspaceRedactor(cwd)

	var sup *daemon.Supervisor
	turnFn := turnOverride
	if turnFn == nil {
		turnFn = func(ctx context.Context, p string, emit func(line string)) error {
			mode := runtime.PermissionMode(permission)
			if !runtime.ValidMode(mode) {
				return fmt.Errorf("unknown permission mode %q", permission)
			}
			l, mcpEnv, code := prepareLoop(cwd, defaultModelID(), mode, backend)
			if code != 0 {
				return fmt.Errorf("failed to initialize model loop (exit %d)", code)
			}
			defer mcpEnv.Close()
			if sess, sid := startSession(cwd); sess != nil {
				l.Session = sess
				l.SessionID = sid
				if sup != nil {
					sup.SetSessionID(sid)
				}
				defer sess.Close()
			}
			var outBuf bytes.Buffer
			runCode := runtime.RunHeadless(ctx, l, p, runtime.FormatText, &outBuf)
			for _, ln := range strings.Split(strings.TrimRight(outBuf.String(), "\n"), "\n") {
				if strings.TrimSpace(ln) != "" {
					emit(ln)
				}
			}
			if runCode != outcome.ExitDone {
				return fmt.Errorf("turn finished with exit code %d", runCode)
			}
			return nil
		}
	}

	var err error
	sup, err = daemon.NewSupervisor(daemon.SupervisorOptions{
		Root:          bgRoot,
		ID:            bgID,
		WorkDir:       cwd,
		SocketPath:    sockPath,
		InitialPrompt: promptText,
		KeepIdle:      keepIdle,
		Redactor:      red,
		RunTurn:       turnFn,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty __bg-supervise:", err)
		return outcome.ExitError
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := sup.Serve(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "gty __bg-supervise:", err)
		return outcome.ExitError
	}
	return outcome.ExitDone
}

func writeBgError(errW io.Writer, prefix string, err error) int {
	var e *errs.Error
	if errors.As(err, &e) {
		fmt.Fprintf(errW, "%s: [%s] %s\n", prefix, e.Reason, e.Message)
		return outcome.ExitError
	}
	fmt.Fprintf(errW, "%s: %v\n", prefix, err)
	return outcome.ExitError
}
