// Package daemon implements Gravity's strictly opt-in per-session `--bg`
// detached session supervisor and Unix domain socket control protocol
// (PRD v2 TUI-31, PERF-3).
//
// Zero background processes or goroutines are ever started automatically at
// idle: a supervisor process is spawned ONLY when the caller explicitly invokes
// StartDetached (i.e. `--bg`). Listing, inspecting, and reading logs never
// launch a daemon.
//
// Each detached session lives in a user-only (0700) state directory under
// $XDG_STATE_HOME/gravity/bg/<id>/ holding 0600 meta.json, a 0600 secret-
// redacted output.log, and a 0600 Unix domain control socket.
package daemon

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/session"
)

// Lifecycle statuses recorded in meta.json.
const (
	StatusStarting      = "starting"
	StatusRunning       = "running"
	StatusIdle          = "idle"
	StatusNeedsApproval = "needs_approval"
	StatusCompleted     = "completed"
	StatusFailed        = "failed"
	StatusStopped       = "stopped"
)

const (
	metaFileName           = "meta.json"
	logFileName            = "output.log"
	sockFileName           = "c.sock"
	lockFileName           = "lock"
	maxSockPathLen         = 96 // stay safely below macOS sockaddr_un.sun_path (104 bytes)
	rpcTimeout             = 5 * time.Second
	maxRPCBytes            = 1 << 20 // 1 MiB max RPC line
	maxLastLineReadBytes   = 64 * 1024
	maxInitialLogReadBytes = 8 << 20   // 8 MiB initial log read ceiling
	maxRPCLogBytes         = 512 << 10 // stay safely below maxRPCBytes after JSON encoding
	metaFlushInterval      = time.Second
)

// Meta is the durable 0600 state record for one opt-in detached session.
type Meta struct {
	ID            string    `json:"id"`
	Title         string    `json:"title,omitempty"`
	WorkDir       string    `json:"workdir,omitempty"`
	Branch        string    `json:"branch,omitempty"`
	Prompt        string    `json:"prompt,omitempty"`
	Status        string    `json:"status"`
	PID           int       `json:"pid"`
	PGID          int       `json:"pgid"`
	SocketPath    string    `json:"socket_path,omitempty"`
	SessionID     string    `json:"session_id,omitempty"`
	StartedAt     time.Time `json:"started_at"`
	UpdatedAt     time.Time `json:"updated_at"`
	QueuedCount   int       `json:"queued_count,omitempty"`
	LastLine      string    `json:"last_line,omitempty"`
	Error         string    `json:"error,omitempty"`
	NeedsApproval bool      `json:"needs_approval,omitempty"`
	Settled       bool      `json:"settled,omitempty"`
	SnoozedUntil  time.Time `json:"snoozed_until,omitzero"`
}

// StartOptions configures StartDetached.
type StartOptions struct {
	ID           string // auto-generated when empty
	Title        string
	WorkDir      string
	Branch       string
	Prompt       string
	SessionID    string
	Binary       string        // defaults to os.Executable()
	Args         []string      // argv passed to Binary (required to start supervisor subprocess)
	Env          []string      // optional extra KEY=VAL pairs appended to os.Environ()
	ReadyTimeout time.Duration // defaults to 5s
	Redactor     *redact.Redactor
}

// LogOptions configures Logs.
type LogOptions struct {
	Tail     int  // <= 0 returns all lines
	Follow   bool // keep streaming new lines until ctx is canceled or session terminates
	Redactor *redact.Redactor
}

// DefaultRoot returns $XDG_STATE_HOME/gravity/bg or ~/.local/state/gravity/bg (CLI-8).
func DefaultRoot() string {
	if x := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); x != "" {
		return filepath.Join(x, "gravity", "bg")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "gravity", "bg")
}

// ValidateID rejects empty, dot-prefixed, path-traversal, or control-character
// background session IDs so state directories can never escape root.
func ValidateID(id string) error {
	if id == "" || len(id) > 96 {
		return fmt.Errorf("invalid background session id %q", id)
	}
	if id == "." || id == ".." || strings.HasPrefix(id, ".") {
		return fmt.Errorf("invalid background session id %q", id)
	}
	if strings.ContainsAny(id, `/\`) || filepath.Base(id) != id {
		return fmt.Errorf("invalid background session id %q", id)
	}
	for _, r := range id {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			return fmt.Errorf("invalid background session id %q", id)
		}
	}
	return nil
}

// GenerateID creates a timestamped unique background session ID.
func GenerateID() string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("bg-%s-%s", time.Now().UTC().Format("20060102T150405"), hex.EncodeToString(b[:]))
}

// StartDetached spawns an explicit opt-in detached supervisor process in its
// own process group (`Setpgid: true`), waits until its 0600 Unix control socket
// responds to ping, and returns the live session metadata (TUI-31).
func StartDetached(ctx context.Context, root string, opts StartOptions) (Meta, error) {
	if strings.TrimSpace(root) == "" {
		root = DefaultRoot()
	}
	id := strings.TrimSpace(opts.ID)
	if id == "" {
		id = GenerateID()
	}
	if err := ValidateID(id); err != nil {
		return Meta{}, err
	}
	bin := strings.TrimSpace(opts.Binary)
	if bin == "" {
		exe, err := os.Executable()
		if err != nil {
			return Meta{}, fmt.Errorf("resolve executable for --bg: %w", err)
		}
		bin = exe
	}
	if len(opts.Args) == 0 {
		return Meta{}, fmt.Errorf("StartDetached requires supervisor arguments")
	}

	sdir, err := ensureSessionDir(root, id)
	if err != nil {
		return Meta{}, err
	}
	sockPath, err := resolveSocketPath(sdir, id)
	if err != nil {
		return Meta{}, err
	}
	// Refuse overwriting an already-live session with the same ID.
	if existing, rerr := readMeta(sdir); rerr == nil && isActiveStatus(existing.Status) && supervisorOwnedAlive(sdir, existing) {
		return Meta{}, fmt.Errorf("background session %q is already running (pid %d)", id, existing.PID)
	}
	_ = os.Remove(sockPath)

	wd := strings.TrimSpace(opts.WorkDir)
	if wd == "" {
		wd, _ = os.Getwd()
	}
	branch := strings.TrimSpace(opts.Branch)
	if branch == "" && wd != "" {
		branch = session.DetectGitBranch(wd)
	}
	title := strings.TrimSpace(opts.Title)
	if title == "" && opts.Prompt != "" {
		title = session.AutoTitle(scrubWith(opts.Redactor, opts.Prompt))
	}
	now := time.Now().UTC()
	initMeta := Meta{
		ID:         id,
		Title:      session.SanitizeWindowTitle(scrubWith(opts.Redactor, title)),
		WorkDir:    wd,
		Branch:     session.SanitizeWindowTitle(scrubWith(opts.Redactor, branch)),
		Prompt:     scrubWith(opts.Redactor, opts.Prompt),
		Status:     StatusStarting,
		SocketPath: sockPath,
		SessionID:  strings.TrimSpace(opts.SessionID),
		StartedAt:  now,
		UpdatedAt:  now,
	}
	if err := writeMetaAtomic(sdir, initMeta); err != nil {
		return Meta{}, err
	}
	// Ensure 0600 output.log exists before launching the child.
	logPath := filepath.Join(sdir, logFileName)
	lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return Meta{}, err
	}
	_ = lf.Close()

	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return Meta{}, err
	}
	defer devNull.Close()

	cmd := exec.Command(bin, opts.Args...)
	cmd.Dir = wd
	cmd.Stdin = devNull
	cmd.Stdout = devNull
	cmd.Stderr = devNull
	cmd.Env = append(os.Environ(), opts.Env...)
	cmd.Env = append(cmd.Env,
		"GRAVITY_BG_ROOT="+root,
		"GRAVITY_BG_ID="+id,
		"GRAVITY_BG_SOCK="+sockPath,
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	if err := cmd.Start(); err != nil {
		initMeta.Status = StatusFailed
		initMeta.Error = err.Error()
		initMeta.UpdatedAt = time.Now().UTC()
		_ = writeMetaAtomic(sdir, initMeta)
		return Meta{}, errs.New(errs.ReasonDaemonUnavailable,
			"failed to spawn detached session supervisor: "+err.Error(),
			map[string]string{"session": id})
	}
	pid := cmd.Process.Pid
	pgid := pid
	if p, gerr := syscall.Getpgid(pid); gerr == nil && p > 0 {
		pgid = p
	}

	// Reap the child asynchronously if it crashes early while we wait for socket
	// readiness, so we immediately detect startup crashes without leaving zombies.
	exited := make(chan error, 1)
	go func() {
		exited <- cmd.Wait()
	}()

	timeout := opts.ReadyTimeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()

	for {
		if resp, perr := sendRPC(ctx, sockPath, rpcRequest{Op: "ping"}); perr == nil && resp.OK {
			live := resp.Meta
			if live.PID == 0 {
				live.PID = pid
			}
			if live.PGID == 0 {
				live.PGID = pgid
			}
			// Detach cleanly; child continues independently in its own process group.
			return live, nil
		}
		select {
		case <-ctx.Done():
			killProcessGroup(pgid, pid)
			return Meta{}, ctx.Err()
		case waitErr := <-exited:
			// Supervisor exited before binding its socket.
			m, rerr := readMeta(sdir)
			if rerr == nil && (m.Status == StatusCompleted || m.Status == StatusFailed) {
				return m, nil
			}
			msg := "detached supervisor exited before becoming ready"
			if waitErr != nil {
				msg += ": " + waitErr.Error()
			}
			initMeta.Status = StatusFailed
			initMeta.Error = msg
			initMeta.PID = pid
			initMeta.PGID = pgid
			initMeta.UpdatedAt = time.Now().UTC()
			_ = writeMetaAtomic(sdir, initMeta)
			return Meta{}, errs.New(errs.ReasonDaemonUnavailable, msg, map[string]string{"session": id})
		case <-ticker.C:
			if time.Now().After(deadline) {
				killProcessGroup(pgid, pid)
				initMeta.Status = StatusFailed
				initMeta.Error = "timed out waiting for detached supervisor socket"
				initMeta.UpdatedAt = time.Now().UTC()
				_ = writeMetaAtomic(sdir, initMeta)
				return Meta{}, errs.New(errs.ReasonDaemonUnavailable,
					"timed out waiting for detached session supervisor socket",
					map[string]string{"session": id})
			}
		}
	}
}

// List returns all known detached background sessions under root sorted newest
// first, reconciling stale PIDs (removing dead sockets and updating status to
// stopped when a supervisor process is no longer alive). List NEVER spawns any
// process (PERF-3).
func List(root string) ([]Meta, error) {
	if strings.TrimSpace(root) == "" {
		root = DefaultRoot()
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Meta
	for _, e := range entries {
		if !e.IsDir() || ValidateID(e.Name()) != nil {
			continue
		}
		sdir := filepath.Join(root, e.Name())
		m, rerr := readMeta(sdir)
		if rerr != nil {
			continue
		}
		if m.ID == "" {
			m.ID = e.Name()
		}
		m = reconcileStalePID(sdir, m)
		if m.LastLine == "" {
			if last := readLastLogLine(filepath.Join(sdir, logFileName)); last != "" {
				m.LastLine = session.SanitizeWindowTitle(redact.Redact(last))
			}
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		return out[i].ID > out[j].ID
	})
	return out, nil
}

// Inspect returns reconciled metadata for one background session ID.
func Inspect(root, id string) (Meta, error) {
	if strings.TrimSpace(root) == "" {
		root = DefaultRoot()
	}
	if err := ValidateID(id); err != nil {
		return Meta{}, err
	}
	sdir := filepath.Join(root, id)
	m, err := readMeta(sdir)
	if err != nil {
		if os.IsNotExist(err) {
			return Meta{}, errs.New(errs.ReasonDaemonUnavailable,
				fmt.Sprintf("background session %q not found", id),
				map[string]string{"session": id})
		}
		return Meta{}, err
	}
	if m.ID == "" {
		m.ID = id
	}
	return reconcileStalePID(sdir, m), nil
}

// Resolve resolves an exact ID, unique ID prefix, or case-insensitive title
// against background sessions under root.
func Resolve(root, idOrTitle string) (Meta, error) {
	needle := strings.TrimSpace(idOrTitle)
	if needle == "" {
		return Meta{}, fmt.Errorf("background session identifier is empty")
	}
	list, err := List(root)
	if err != nil {
		return Meta{}, err
	}
	for _, m := range list {
		if m.ID == needle {
			return m, nil
		}
	}
	var prefix []Meta
	for _, m := range list {
		if strings.HasPrefix(m.ID, needle) {
			prefix = append(prefix, m)
		}
	}
	if len(prefix) == 1 {
		return prefix[0], nil
	}
	if len(prefix) > 1 {
		return Meta{}, fmt.Errorf("ambiguous background session prefix %q", needle)
	}
	for _, m := range list {
		if m.Title != "" && strings.EqualFold(m.Title, needle) {
			return m, nil
		}
	}
	lower := strings.ToLower(needle)
	var sub []Meta
	for _, m := range list {
		if m.Title != "" && strings.Contains(strings.ToLower(m.Title), lower) {
			sub = append(sub, m)
		}
	}
	if len(sub) == 1 {
		return sub[0], nil
	}
	if len(sub) > 1 {
		return Meta{}, fmt.Errorf("ambiguous background session title %q", needle)
	}
	return Meta{}, errs.New(errs.ReasonDaemonUnavailable,
		fmt.Sprintf("no background session matching %q", needle),
		map[string]string{"session": needle})
}

// Ping verifies that session id's Unix domain control socket is live and
// returns its current Meta, or AIP-193 DAEMON_UNAVAILABLE when unreachable.
func Ping(ctx context.Context, root, id string) (Meta, error) {
	m, err := Inspect(root, id)
	if err != nil {
		return Meta{}, err
	}
	if m.SocketPath == "" {
		return Meta{}, errs.New(errs.ReasonDaemonUnavailable,
			fmt.Sprintf("background session %q has no active control socket", id),
			map[string]string{"session": id})
	}
	resp, err := sendRPC(ctx, m.SocketPath, rpcRequest{Op: "ping"})
	if err != nil {
		return Meta{}, errs.New(errs.ReasonDaemonUnavailable,
			fmt.Sprintf("background session %q socket is unreachable: %v", id, err),
			map[string]string{"session": id})
	}
	if !resp.OK {
		return Meta{}, errs.New(errs.ReasonDaemonUnavailable,
			fmt.Sprintf("background session %q rejected ping: %s", id, resp.Error),
			map[string]string{"session": id})
	}
	return resp.Meta, nil
}

// Queue enqueues prompt into a running detached background session over its
// Unix domain socket, returning AIP-193 DAEMON_UNAVAILABLE if unreachable (TUI-31).
func Queue(ctx context.Context, root, id, prompt string) (Meta, error) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		return Meta{}, fmt.Errorf("queued prompt cannot be empty")
	}
	m, err := Inspect(root, id)
	if err != nil {
		return Meta{}, err
	}
	if m.SocketPath == "" {
		return Meta{}, errs.New(errs.ReasonDaemonUnavailable,
			fmt.Sprintf("background session %q is not running (status: %s)", id, m.Status),
			map[string]string{"session": id})
	}
	resp, err := sendRPC(ctx, m.SocketPath, rpcRequest{Op: "queue", Prompt: prompt})
	if err != nil {
		return Meta{}, errs.New(errs.ReasonDaemonUnavailable,
			fmt.Sprintf("cannot reach background session %q: %v", id, err),
			map[string]string{"session": id})
	}
	if !resp.OK {
		return Meta{}, fmt.Errorf("queue into %q failed: %s", id, resp.Error)
	}
	return resp.Meta, nil
}

// Stop terminates a detached background session cleanly via socket RPC first,
// escalating to process-group SIGTERM and then SIGKILL if the process does not
// exit promptly, and marks meta.json as stopped (TUI-31).
func Stop(ctx context.Context, root, id string) error {
	if strings.TrimSpace(root) == "" {
		root = DefaultRoot()
	}
	m, err := Inspect(root, id)
	if err != nil {
		return err
	}
	sdir := filepath.Join(root, m.ID)

	// Already terminal: never signal a potentially recycled PID.
	if !isActiveStatus(m.Status) {
		cleanupSocketFile(sdir, m.SocketPath)
		if m.SocketPath != "" {
			m.SocketPath = ""
			m.UpdatedAt = time.Now().UTC()
			return writeMetaAtomic(sdir, m)
		}
		return nil
	}

	// Verify supervisor identity before sending any OS signal so a recycled
	// PID after an ungraceful crash can never be signaled.
	lockHeld := supervisorLockHeld(sdir)
	socketConfirmed := false

	// 1. Try graceful socket stop first.
	if m.SocketPath != "" {
		stopCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		if resp, rerr := sendRPC(stopCtx, m.SocketPath, rpcRequest{Op: "stop"}); rerr == nil && resp.OK && (resp.Meta.ID == "" || resp.Meta.ID == m.ID) {
			socketConfirmed = true
		}
		cancel()
	}

	// 2. Only escalate to OS signals if this session's kernel flock or control
	// socket proved the PID belongs to our supervisor (eliminating PID-reuse
	// kills). For an in-process supervisor (m.PID == os.Getpid()), wait briefly
	// for its shutdown handler to finish flushing meta.json and releasing lock.
	if m.PID > 0 && m.PID != os.Getpid() {
		if lockHeld || socketConfirmed {
			if !waitProcessExit(ctx, m.PID, 1500*time.Millisecond) {
				pgid := m.PGID
				if pgid <= 0 {
					pgid = m.PID
				}
				signalProcessGroup(pgid, m.PID, syscall.SIGTERM)
				if !waitProcessExit(ctx, m.PID, 1500*time.Millisecond) {
					signalProcessGroup(pgid, m.PID, syscall.SIGKILL)
					_ = waitProcessExit(ctx, m.PID, 1000*time.Millisecond)
				}
			}
		}
	} else if m.PID == os.Getpid() {
		waitInProcessShutdown(ctx, sdir, m.SocketPath, 1500*time.Millisecond)
	}

	cleanupSocketFile(sdir, m.SocketPath)
	// Refresh metadata from disk so we don't clobber final output stats.
	if latest, rerr := readMeta(sdir); rerr == nil {
		m = latest
	}
	m.Status = StatusStopped
	m.SocketPath = ""
	m.UpdatedAt = time.Now().UTC()
	return writeMetaAtomic(sdir, m)
}

// Logs writes the redacted output log of background session id to out,
// optionally bounded to the last opts.Tail lines and optionally following new
// output until ctx is canceled or the session terminates (TUI-31).
func Logs(ctx context.Context, root, id string, opts LogOptions, out io.Writer) error {
	if strings.TrimSpace(root) == "" {
		root = DefaultRoot()
	}
	m, err := Inspect(root, id)
	if err != nil {
		return err
	}
	logPath := filepath.Join(root, m.ID, logFileName)
	if err := rejectSymlink(logPath); err != nil {
		return err
	}
	data, offset, err := readTailBounded(logPath, maxInitialLogReadBytes)
	if err != nil {
		if os.IsNotExist(err) {
			if !opts.Follow {
				return nil
			}
			data = nil
			offset = 0
		} else {
			return err
		}
	}

	initial := selectTailLines(string(data), opts.Tail)
	if initial != "" {
		if _, err := io.WriteString(out, scrubWith(opts.Redactor, initial)); err != nil {
			return err
		}
	}
	if !opts.Follow {
		return nil
	}

	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			chunk, newOff, rerr := readFromOffset(logPath, offset)
			if rerr == nil && len(chunk) > 0 {
				offset = newOff
				if _, werr := io.WriteString(out, scrubWith(opts.Redactor, string(chunk))); werr != nil {
					return werr
				}
				continue
			}
			// Stop following once the session reaches a terminal state and no new bytes arrived.
			cur, ierr := Inspect(root, m.ID)
			if ierr != nil || !isActiveStatus(cur.Status) {
				// One final drain after terminal state before returning.
				if finalChunk, _, ferr := readFromOffset(logPath, offset); ferr == nil && len(finalChunk) > 0 {
					_, _ = io.WriteString(out, scrubWith(opts.Redactor, string(finalChunk)))
				}
				return nil
			}
		}
	}
}

// Attach connects to a live detached session: verifies socket reachability
// (returning DAEMON_UNAVAILABLE if unreachable), streams live redacted log
// output to out, and forwards each newline-delimited prompt read from in (when
// non-nil) to Queue until ctx is canceled, in reaches EOF after session end, or
// the session terminates (TUI-31).
func Attach(ctx context.Context, root, id string, in io.Reader, out io.Writer) error {
	m, err := Ping(ctx, root, id)
	if err != nil {
		return err
	}
	attachCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Forward stdin prompt lines to the background session's queue while attached.
	inDone := make(chan struct{})
	if in != nil {
		go func() {
			defer close(inDone)
			sc := bufio.NewScanner(in)
			sc.Buffer(make([]byte, 0, 16*1024), 512*1024)
			for sc.Scan() {
				if attachCtx.Err() != nil {
					return
				}
				line := strings.TrimSpace(sc.Text())
				if line == "" {
					continue
				}
				if line == "/detach" || line == "/quit" {
					cancel()
					return
				}
				if _, qerr := Queue(attachCtx, root, m.ID, line); qerr != nil {
					return
				}
			}
		}()
	} else {
		close(inDone)
	}

	logErr := Logs(attachCtx, root, m.ID, LogOptions{Tail: 50, Follow: true}, out)
	cancel()
	if in == nil {
		<-inDone
	}
	return logErr
}

// SetSettled updates the settled flag on a detached session. When the session
// has an active supervisor socket, the update is routed via Unix socket RPC so
// the running supervisor updates its in-memory state and persists atomically
// without racing or clobbering meta.json.
func SetSettled(root, id string, settled bool) error {
	if strings.TrimSpace(root) == "" {
		root = DefaultRoot()
	}
	if err := ValidateID(id); err != nil {
		return err
	}
	if m, err := Inspect(root, id); err == nil && isActiveStatus(m.Status) && m.SocketPath != "" {
		ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
		resp, rerr := sendRPC(ctx, m.SocketPath, rpcRequest{Op: "set_settled", Settled: settled})
		cancel()
		if rerr == nil && resp.OK {
			return nil
		}
	}
	return updateMetaFile(root, id, func(m *Meta) {
		m.Settled = settled
	})
}

// SetSnoozed updates the snooze deadline on a detached session. When the
// session has an active supervisor socket, the update is routed via Unix socket
// RPC so the running supervisor keeps its in-memory state in sync with disk.
func SetSnoozed(root, id string, until time.Time) error {
	if strings.TrimSpace(root) == "" {
		root = DefaultRoot()
	}
	if err := ValidateID(id); err != nil {
		return err
	}
	norm := time.Time{}
	if !until.IsZero() {
		norm = until.UTC()
	}
	if m, err := Inspect(root, id); err == nil && isActiveStatus(m.Status) && m.SocketPath != "" {
		ctx, cancel := context.WithTimeout(context.Background(), rpcTimeout)
		resp, rerr := sendRPC(ctx, m.SocketPath, rpcRequest{Op: "set_snoozed", SnoozedUntil: norm})
		cancel()
		if rerr == nil && resp.OK {
			return nil
		}
	}
	return updateMetaFile(root, id, func(m *Meta) {
		m.SnoozedUntil = norm
	})
}

func updateMetaFile(root, id string, fn func(*Meta)) error {
	if strings.TrimSpace(root) == "" {
		root = DefaultRoot()
	}
	if err := ValidateID(id); err != nil {
		return err
	}
	sdir := filepath.Join(root, id)
	m, err := readMeta(sdir)
	if err != nil {
		return err
	}
	fn(&m)
	m.UpdatedAt = time.Now().UTC()
	return writeMetaAtomic(sdir, m)
}

func isActiveStatus(status string) bool {
	switch status {
	case StatusStarting, StatusRunning, StatusIdle, StatusNeedsApproval:
		return true
	default:
		return false
	}
}

func reconcileStalePID(sdir string, m Meta) Meta {
	if !isActiveStatus(m.Status) {
		return m
	}
	if supervisorOwnedAlive(sdir, m) {
		return m
	}
	cleanupSocketFile(sdir, m.SocketPath)
	m.Status = StatusStopped
	m.SocketPath = ""
	m.UpdatedAt = time.Now().UTC()
	_ = writeMetaAtomic(sdir, m)
	return m
}

// supervisorOwnedAlive reports whether the recorded supervisor for sdir is
// genuinely alive and owned by this session, using the per-session kernel flock
// (immune to OS PID reuse) or socket ping verification rather than raw kill(0).
func supervisorOwnedAlive(sdir string, m Meta) bool {
	if m.PID <= 0 || !processAlive(m.PID) {
		return false
	}
	lockPath := filepath.Join(sdir, lockFileName)
	if _, err := os.Lstat(lockPath); err == nil {
		return supervisorLockHeld(sdir)
	}
	// No lock file on disk yet (e.g. during StartDetached's brief startup window
	// before Serve acquires the flock, or a legacy meta.json without a lockfile).
	if m.Status == StatusStarting && time.Since(m.UpdatedAt) < 10*time.Second {
		return true
	}
	if m.SocketPath == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	resp, err := sendRPC(ctx, m.SocketPath, rpcRequest{Op: "ping"})
	return err == nil && resp.OK && (resp.Meta.ID == "" || resp.Meta.ID == m.ID)
}

func supervisorLockHeld(sdir string) bool {
	lockPath := filepath.Join(sdir, lockFileName)
	if err := rejectSymlink(lockPath); err != nil {
		return false
	}
	f, err := os.OpenFile(lockPath, os.O_RDWR, 0o600)
	if err != nil {
		return false
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN)
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	return false
}

// processAlive checks whether pid exists and is owned by the current user.
// EPERM (another user's process) is treated as not-owned (false) to avoid
// stalling or mistaking another user's recycled PID for our supervisor.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	return syscall.Kill(pid, 0) == nil
}

func waitProcessExit(ctx context.Context, pid int, d time.Duration) bool {
	if !processAlive(pid) {
		return true
	}
	deadline := time.Now().Add(d)
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		if !processAlive(pid) {
			return true
		}
		if time.Now().After(deadline) {
			return !processAlive(pid)
		}
		select {
		case <-ctx.Done():
			return !processAlive(pid)
		case <-ticker.C:
		}
	}
}

func waitInProcessShutdown(ctx context.Context, sdir, sockPath string, d time.Duration) {
	done := func() bool {
		if supervisorLockHeld(sdir) {
			return false
		}
		if sockPath != "" {
			if _, err := os.Stat(sockPath); !os.IsNotExist(err) {
				return false
			}
		}
		return true
	}
	if done() {
		return
	}
	deadline := time.Now().Add(d)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if done() || time.Now().After(deadline) {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func signalProcessGroup(pgid, pid int, sig syscall.Signal) {
	myPID := os.Getpid()
	myPGID := syscall.Getpgrp()
	if pgid > 0 && pgid != myPID && pgid != myPGID {
		_ = syscall.Kill(-pgid, sig)
		return
	}
	if pid > 0 && pid != myPID {
		_ = syscall.Kill(pid, sig)
	}
}

func killProcessGroup(pgid, pid int) {
	signalProcessGroup(pgid, pid, syscall.SIGKILL)
}

func rejectSymlink(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("refusing symlink at %q", path)
	}
	return nil
}

func ensureSessionDir(root, id string) (string, error) {
	if err := rejectSymlink(root); err != nil {
		return "", err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	if err := os.Chmod(root, 0o700); err != nil {
		return "", err
	}
	sdir := filepath.Join(root, id)
	if err := rejectSymlink(sdir); err != nil {
		return "", err
	}
	if err := os.MkdirAll(sdir, 0o700); err != nil {
		return "", err
	}
	if err := os.Chmod(sdir, 0o700); err != nil {
		return "", err
	}
	if err := rejectSymlink(filepath.Join(sdir, metaFileName)); err != nil {
		return "", err
	}
	if err := rejectSymlink(filepath.Join(sdir, logFileName)); err != nil {
		return "", err
	}
	return sdir, nil
}

func shortSocketRoot() string {
	base := os.TempDir()
	cand := filepath.Join(base, fmt.Sprintf("gty-bg-%d", os.Getuid()))
	if len(cand)+20 > maxSockPathLen {
		cand = filepath.Join("/tmp", fmt.Sprintf("gty-bg-%d", os.Getuid()))
	}
	return cand
}

// resolveSocketPath chooses <sdir>/c.sock when it fits safely inside POSIX
// sockaddr_un.sun_path (<= 96 bytes), otherwise uses a user-owned 0700
// directory under /tmp keyed by a hash of <sdir> so macOS 104-byte socket path
// limits never fail on deeply nested XDG_STATE_HOME paths.
func resolveSocketPath(sdir, id string) (string, error) {
	direct := filepath.Join(sdir, sockFileName)
	if len(direct) <= maxSockPathLen {
		return direct, nil
	}
	shortRoot := shortSocketRoot()
	if fi, err := os.Lstat(shortRoot); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return "", fmt.Errorf("unsafe socket directory %q", shortRoot)
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
			return "", fmt.Errorf("socket directory %q is not owned by current user", shortRoot)
		}
	} else {
		if err := os.MkdirAll(shortRoot, 0o700); err != nil {
			return "", err
		}
	}
	if err := os.Chmod(shortRoot, 0o700); err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(sdir + "\x00" + id))
	return filepath.Join(shortRoot, hex.EncodeToString(sum[:8])+".s"), nil
}

// validateSocketPath verifies that sockPath resides directly inside either the
// session's 0700 state directory (sdir) or the user-owned 0700 shortSocketRoot,
// contains no NUL/control characters, and is not a symlink (preventing
// GRAVITY_BG_SOCK from unlinking or binding arbitrary paths).
func validateSocketPath(sdir, sockPath string) (string, error) {
	p := strings.TrimSpace(sockPath)
	if p == "" || strings.ContainsRune(p, '\x00') {
		return "", fmt.Errorf("invalid socket path %q", sockPath)
	}
	for _, r := range p {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			return "", fmt.Errorf("socket path %q contains control characters", sockPath)
		}
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("resolve socket path: %w", err)
	}
	base := filepath.Base(abs)
	if base == "" || base == "." || base == ".." {
		return "", fmt.Errorf("invalid socket filename %q", sockPath)
	}
	parent := filepath.Dir(abs)
	if err := rejectSymlink(parent); err != nil {
		return "", fmt.Errorf("unsafe socket parent directory: %w", err)
	}
	if err := rejectSymlink(abs); err != nil {
		return "", fmt.Errorf("unsafe socket path: %w", err)
	}

	canonDir := func(d string) string {
		clean := filepath.Clean(d)
		if r, err := filepath.EvalSymlinks(clean); err == nil {
			return filepath.Clean(r)
		}
		return clean
	}

	parentCanon := canonDir(parent)
	sdirCanon := canonDir(sdir)
	shortRoot := shortSocketRoot()
	shortCanon := canonDir(shortRoot)

	if parentCanon == sdirCanon || filepath.Clean(parent) == filepath.Clean(sdir) {
		return abs, nil
	}
	if parentCanon == shortCanon || filepath.Clean(parent) == filepath.Clean(shortRoot) {
		if fi, err := os.Lstat(shortRoot); err == nil {
			if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
				return "", fmt.Errorf("unsafe socket directory %q", shortRoot)
			}
			if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
				return "", fmt.Errorf("socket directory %q is not owned by current user", shortRoot)
			}
			if err := os.Chmod(shortRoot, 0o700); err != nil {
				return "", err
			}
		} else if os.IsNotExist(err) {
			if err := os.MkdirAll(shortRoot, 0o700); err != nil {
				return "", err
			}
			if err := os.Chmod(shortRoot, 0o700); err != nil {
				return "", err
			}
		} else {
			return "", err
		}
		return abs, nil
	}
	return "", fmt.Errorf("socket path %q must reside under %q or %q", sockPath, sdir, shortRoot)
}

func cleanupSocketFile(sdir, sockPath string) {
	if sockPath == "" {
		return
	}
	// Only remove validated non-symlink sockets inside the session dir or our
	// user-owned short socket dir.
	if validated, err := validateSocketPath(sdir, sockPath); err == nil {
		_ = os.Remove(validated)
	}
}

func readMeta(sdir string) (Meta, error) {
	var m Meta
	if err := rejectSymlink(sdir); err != nil {
		return m, err
	}
	metaPath := filepath.Join(sdir, metaFileName)
	if err := rejectSymlink(metaPath); err != nil {
		return m, err
	}
	b, err := os.ReadFile(metaPath)
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal(b, &m)
}

func writeMetaAtomic(sdir string, m Meta) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(sdir, metaFileName)
	tmp, err := os.CreateTemp(sdir, ".meta-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		cleanup()
		return err
	}
	return nil
}

var defaultRedactor = redact.New()

func scrubWith(r *redact.Redactor, s string) string {
	if s == "" {
		return ""
	}
	if r != nil {
		s = r.Redact(s)
	}
	return defaultRedactor.Redact(s)
}

func selectTailLines(s string, tail int) string {
	if s == "" || tail <= 0 {
		return s
	}
	hadTrailingNL := strings.HasSuffix(s, "\n")
	trimmed := strings.TrimSuffix(s, "\n")
	lines := strings.Split(trimmed, "\n")
	if len(lines) > tail {
		lines = lines[len(lines)-tail:]
	}
	out := strings.Join(lines, "\n")
	if hadTrailingNL {
		out += "\n"
	}
	return out
}

func readLastLogLine(logPath string) string {
	data, _, err := readTailBounded(logPath, maxLastLineReadBytes)
	if err != nil || len(data) == 0 {
		return ""
	}
	trimmed := bytes.TrimRight(data, "\r\n")
	if len(trimmed) == 0 {
		return ""
	}
	if idx := bytes.LastIndexByte(trimmed, '\n'); idx >= 0 {
		return string(trimmed[idx+1:])
	}
	return string(trimmed)
}

// readTailBounded reads at most the last maxBytes of a regular non-symlink file
// and returns those bytes along with the file's total size at read time. When
// the file is larger than maxBytes, any leading partial line is trimmed so
// callers always receive clean newline-aligned lines.
func readTailBounded(path string, maxBytes int64) ([]byte, int64, error) {
	if err := rejectSymlink(path); err != nil {
		return nil, 0, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	if !fi.Mode().IsRegular() {
		return nil, 0, fmt.Errorf("%q is not a regular file", path)
	}
	size := fi.Size()
	if size == 0 {
		return nil, 0, nil
	}
	start := int64(0)
	if size > maxBytes {
		start = size - maxBytes
		if _, err := f.Seek(start, io.SeekStart); err != nil {
			return nil, 0, err
		}
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes))
	if err != nil {
		return nil, 0, err
	}
	if start > 0 {
		if idx := bytes.IndexByte(data, '\n'); idx >= 0 && idx+1 < len(data) {
			data = data[idx+1:]
		}
	}
	return data, size, nil
}

func readFromOffset(path string, offset int64) ([]byte, int64, error) {
	if err := rejectSymlink(path); err != nil {
		return nil, offset, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, offset, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, offset, err
	}
	if !fi.Mode().IsRegular() {
		return nil, offset, fmt.Errorf("%q is not a regular file", path)
	}
	if fi.Size() <= offset {
		return nil, offset, nil
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, offset, err
	}
	chunk, err := io.ReadAll(io.LimitReader(f, 4<<20))
	if err != nil {
		return nil, offset, err
	}
	return chunk, offset + int64(len(chunk)), nil
}

// --- Unix Domain Socket RPC Protocol ----------------------------------------

type rpcRequest struct {
	Op           string    `json:"op"`
	Prompt       string    `json:"prompt,omitempty"`
	Tail         int       `json:"tail,omitempty"`
	Settled      bool      `json:"settled,omitempty"`
	SnoozedUntil time.Time `json:"snoozed_until,omitzero"`
}

type rpcResponse struct {
	OK     bool     `json:"ok"`
	Error  string   `json:"error,omitempty"`
	Meta   Meta     `json:"meta,omitempty"`
	Lines  []string `json:"lines,omitempty"`
	Queued int      `json:"queued,omitempty"`
}

func sendRPC(ctx context.Context, sockPath string, req rpcRequest) (rpcResponse, error) {
	var resp rpcResponse
	d := net.Dialer{Timeout: rpcTimeout}
	conn, err := d.DialContext(ctx, "unix", sockPath)
	if err != nil {
		return resp, err
	}
	defer conn.Close()

	deadline := time.Now().Add(rpcTimeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)

	raw, err := json.Marshal(req)
	if err != nil {
		return resp, err
	}
	if _, err := conn.Write(append(raw, '\n')); err != nil {
		return resp, err
	}

	sc := bufio.NewScanner(io.LimitReader(conn, maxRPCBytes))
	sc.Buffer(make([]byte, 0, 16*1024), maxRPCBytes)
	if !sc.Scan() {
		if serr := sc.Err(); serr != nil {
			return resp, serr
		}
		return resp, io.EOF
	}
	if err := json.Unmarshal(sc.Bytes(), &resp); err != nil {
		return resp, err
	}
	return resp, nil
}
