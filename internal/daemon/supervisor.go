package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/session"
)

// TurnFunc executes one prompt inside a supervised detached session, streaming
// output lines via emit (which automatically scrubs secrets and appends to the
// session's 0600 output.log).
type TurnFunc func(ctx context.Context, prompt string, emit func(line string)) error

// SupervisorOptions configures a per-session detached Supervisor.
type SupervisorOptions struct {
	Root          string
	ID            string
	Title         string
	WorkDir       string
	Branch        string
	SessionID     string
	SocketPath    string // optional override; defaults to resolveSocketPath
	InitialPrompt string
	KeepIdle      bool // if true, stays idle listening for queued prompts after finishing initial prompt
	Redactor      *redact.Redactor
	RunTurn       TurnFunc
}

// Supervisor runs inside an explicitly spawned `--bg` process, owns the
// session's 0600 Unix domain control socket, executes the initial and queued
// prompts sequentially, and appends redacted logs to 0600 output.log (TUI-31).
type Supervisor struct {
	opts     SupervisorOptions
	sdir     string
	sockPath string
	logPath  string

	mu            sync.Mutex
	meta          Meta
	lastMetaFlush time.Time
	metaFlushes   int
	queue         []string
	wakeCh        chan struct{}
	stopOnce      sync.Once
	cancel        context.CancelFunc
	ln            net.Listener
	logFile       *os.File
	lockFile      *os.File
	wg            sync.WaitGroup
}

// NewSupervisor initializes a Supervisor's 0700 state dir, 0600 meta.json, and
// 0600 output.log without binding the socket or spawning goroutines yet.
func NewSupervisor(opts SupervisorOptions) (*Supervisor, error) {
	if strings.TrimSpace(opts.Root) == "" {
		opts.Root = DefaultRoot()
	}
	id := strings.TrimSpace(opts.ID)
	if id == "" {
		id = GenerateID()
	}
	if err := ValidateID(id); err != nil {
		return nil, err
	}
	if opts.RunTurn == nil {
		return nil, fmt.Errorf("supervisor requires a non-nil RunTurn callback")
	}
	sdir, err := ensureSessionDir(opts.Root, id)
	if err != nil {
		return nil, err
	}
	if err := rejectSymlink(filepath.Join(sdir, lockFileName)); err != nil {
		return nil, err
	}
	if supervisorLockHeld(sdir) {
		return nil, fmt.Errorf("background session %q is already held by a live supervisor", id)
	}
	sockPath := strings.TrimSpace(opts.SocketPath)
	if sockPath == "" {
		sockPath, err = resolveSocketPath(sdir, id)
		if err != nil {
			return nil, err
		}
	}
	sockPath, err = validateSocketPath(sdir, sockPath)
	if err != nil {
		return nil, err
	}

	// Preserve existing metadata fields written by StartDetached when present.
	m, _ := readMeta(sdir)
	now := time.Now().UTC()
	m.ID = id
	if opts.Title != "" {
		m.Title = session.SanitizeWindowTitle(scrubWith(opts.Redactor, opts.Title))
	} else if m.Title == "" && opts.InitialPrompt != "" {
		m.Title = session.AutoTitle(scrubWith(opts.Redactor, opts.InitialPrompt))
	}
	if opts.WorkDir != "" {
		m.WorkDir = opts.WorkDir
	}
	if opts.Branch != "" {
		m.Branch = session.SanitizeWindowTitle(scrubWith(opts.Redactor, opts.Branch))
	} else if m.Branch == "" && m.WorkDir != "" {
		m.Branch = session.DetectGitBranch(m.WorkDir)
	}
	if opts.SessionID != "" {
		m.SessionID = opts.SessionID
	}
	if opts.InitialPrompt != "" {
		m.Prompt = scrubWith(opts.Redactor, opts.InitialPrompt)
	}
	if m.StartedAt.IsZero() {
		m.StartedAt = now
	}
	m.UpdatedAt = now
	m.PID = os.Getpid()
	if pgid, gerr := syscall.Getpgid(m.PID); gerr == nil && pgid > 0 {
		m.PGID = pgid
	} else {
		m.PGID = m.PID
	}
	m.SocketPath = sockPath
	m.Status = StatusStarting

	var initQueue []string
	if p := strings.TrimSpace(opts.InitialPrompt); p != "" {
		initQueue = append(initQueue, p)
		m.QueuedCount = len(initQueue)
	}

	logPath := filepath.Join(sdir, logFileName)
	lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	if err := lf.Chmod(0o600); err != nil {
		_ = lf.Close()
		return nil, err
	}
	if err := writeMetaAtomic(sdir, m); err != nil {
		_ = lf.Close()
		return nil, err
	}

	return &Supervisor{
		opts:     opts,
		sdir:     sdir,
		sockPath: sockPath,
		logPath:  logPath,
		meta:     m,
		queue:    initQueue,
		wakeCh:   make(chan struct{}, 1),
		logFile:  lf,
	}, nil
}

// SocketPath returns the Unix domain control socket path for this supervisor.
func (s *Supervisor) SocketPath() string { return s.sockPath }

// Meta returns a snapshot of the supervisor's current metadata.
func (s *Supervisor) Meta() Meta {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.meta
}

// SetSessionID links this detached supervisor to a persisted internal/session ID
// and persists the link to 0600 meta.json so `gty agents` merges them and can
// inspect nested subagent threads live.
func (s *Supervisor) SetSessionID(sessionID string) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.meta.SessionID = sessionID
	s.meta.UpdatedAt = time.Now().UTC()
	s.flushMetaLocked()
}

// WriteLog appends one redacted line to the session's 0600 output.log, updates
// in-memory LastLine immediately, and throttles meta.json fsyncs to at most
// once per metaFlushInterval (status transitions and shutdown always flush).
func (s *Supervisor) WriteLog(line string) {
	redacted := scrubWith(s.opts.Redactor, line)
	if !strings.HasSuffix(redacted, "\n") {
		redacted += "\n"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.logFile != nil {
		_, _ = io.WriteString(s.logFile, redacted)
	}
	last := session.SanitizeWindowTitle(strings.TrimSpace(redacted))
	if last != "" {
		now := time.Now().UTC()
		s.meta.LastLine = last
		s.meta.UpdatedAt = now
		if s.lastMetaFlush.IsZero() || now.Sub(s.lastMetaFlush) >= metaFlushInterval {
			s.flushMetaLocked()
		}
	}
}

func (s *Supervisor) flushMetaLocked() {
	if err := writeMetaAtomic(s.sdir, s.meta); err == nil {
		s.lastMetaFlush = time.Now().UTC()
		s.metaFlushes++
	}
}

func (s *Supervisor) metaFlushCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.metaFlushes
}

func (s *Supervisor) acquireLock() (*os.File, error) {
	lockPath := filepath.Join(s.sdir, lockFileName)
	if err := rejectSymlink(lockPath); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		return nil, err
	}
	var lockErr error
	for i := 0; i < 10; i++ {
		lockErr = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if lockErr == nil {
			return f, nil
		}
		if !errors.Is(lockErr, syscall.EWOULDBLOCK) && !errors.Is(lockErr, syscall.EAGAIN) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	_ = f.Close()
	return nil, fmt.Errorf("background session %q lock already held: %w", s.meta.ID, lockErr)
}

// Serve binds the 0600 Unix domain control socket, runs the prompt queue worker,
// and blocks until ctx is canceled, Stop is requested, or the initial prompt
// finishes (when KeepIdle is false). All sockets, goroutines, and file handles
// are cleaned up before Serve returns.
func (s *Supervisor) Serve(ctx context.Context) error {
	if _, err := validateSocketPath(s.sdir, s.sockPath); err != nil {
		_ = s.closeLog()
		return err
	}

	lockFile, err := s.acquireLock()
	if err != nil {
		_ = s.closeLog()
		return err
	}
	releaseLock := func() {
		_ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
		_ = lockFile.Close()
	}

	if err := os.Chmod(filepath.Dir(s.sockPath), 0o700); err != nil {
		releaseLock()
		_ = s.closeLog()
		return err
	}
	_ = os.Remove(s.sockPath)
	ln, err := net.Listen("unix", s.sockPath)
	if err != nil {
		releaseLock()
		_ = s.closeLog()
		return err
	}
	if err := os.Chmod(s.sockPath, 0o600); err != nil {
		_ = ln.Close()
		_ = os.Remove(s.sockPath)
		releaseLock()
		_ = s.closeLog()
		return err
	}

	runCtx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	s.ln = ln
	s.cancel = cancel
	s.lockFile = lockFile
	s.meta.SocketPath = s.sockPath
	if len(s.queue) > 0 {
		s.meta.Status = StatusRunning
	} else {
		s.meta.Status = StatusIdle
	}
	s.meta.UpdatedAt = time.Now().UTC()
	s.flushMetaLocked()
	s.mu.Unlock()

	defer func() {
		s.shutdown(StatusStopped, "")
	}()

	// Accept loop for control RPCs.
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		for {
			conn, aerr := ln.Accept()
			if aerr != nil {
				return
			}
			s.wg.Add(1)
			go func(c net.Conn) {
				defer s.wg.Done()
				defer c.Close()
				s.handleConn(c)
			}(conn)
		}
	}()

	// Signal initial work if queued.
	s.notifyWorker()

	// Prompt queue worker loop.
	for {
		prompt, ok := s.popNext()
		if ok {
			s.setStatus(StatusRunning, "")
			s.WriteLog(fmt.Sprintf("[turn] %s", session.SanitizeWindowTitle(prompt)))
			turnErr := s.opts.RunTurn(runCtx, prompt, s.WriteLog)
			if turnErr != nil {
				if runCtx.Err() != nil || errors.Is(turnErr, context.Canceled) {
					s.WriteLog("[stopped]")
					s.shutdown(StatusStopped, "")
					return nil
				}
				errMsg := scrubWith(s.opts.Redactor, turnErr.Error())
				s.WriteLog("[error] " + errMsg)
				if !s.opts.KeepIdle && s.queueLen() == 0 {
					s.shutdown(StatusFailed, errMsg)
					return turnErr
				}
				s.setStatus(StatusIdle, errMsg)
				continue
			}
			s.WriteLog("[done]")
			if !s.opts.KeepIdle && s.queueLen() == 0 {
				s.shutdown(StatusCompleted, "")
				return nil
			}
			s.setStatus(StatusIdle, "")
			continue
		}

		// No pending prompt: exit if not KeepIdle, otherwise wait for queued prompt or cancel.
		if !s.opts.KeepIdle {
			s.shutdown(StatusCompleted, "")
			return nil
		}
		select {
		case <-runCtx.Done():
			s.shutdown(StatusStopped, "")
			return nil
		case <-s.wakeCh:
		}
	}
}

// RequestStop triggers graceful shutdown of the running supervisor.
func (s *Supervisor) RequestStop() {
	s.mu.Lock()
	cancel := s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *Supervisor) shutdown(finalStatus, errMsg string) {
	s.stopOnce.Do(func() {
		s.mu.Lock()
		cancel := s.cancel
		ln := s.ln
		s.ln = nil
		s.mu.Unlock()

		if cancel != nil {
			cancel()
		}
		if ln != nil {
			_ = ln.Close()
		}
		s.wg.Wait()

		s.mu.Lock()
		s.meta.Status = finalStatus
		s.meta.SocketPath = ""
		if errMsg != "" {
			s.meta.Error = session.SanitizeWindowTitle(scrubWith(s.opts.Redactor, errMsg))
		}
		s.meta.QueuedCount = len(s.queue)
		s.meta.UpdatedAt = time.Now().UTC()
		s.flushMetaLocked()
		lf := s.logFile
		s.logFile = nil
		lockF := s.lockFile
		s.lockFile = nil
		s.mu.Unlock()

		cleanupSocketFile(s.sdir, s.sockPath)
		if lf != nil {
			_ = lf.Close()
		}
		if lockF != nil {
			_ = syscall.Flock(int(lockF.Fd()), syscall.LOCK_UN)
			_ = lockF.Close()
		}
	})
}

func (s *Supervisor) closeLog() error {
	s.mu.Lock()
	lf := s.logFile
	s.logFile = nil
	s.mu.Unlock()
	if lf != nil {
		return lf.Close()
	}
	return nil
}

func (s *Supervisor) handleConn(conn net.Conn) {
	_ = conn.SetDeadline(time.Now().Add(rpcTimeout))
	sc := bufio.NewScanner(io.LimitReader(conn, maxRPCBytes))
	sc.Buffer(make([]byte, 0, 16*1024), maxRPCBytes)
	if !sc.Scan() {
		return
	}
	var req rpcRequest
	if err := json.Unmarshal(sc.Bytes(), &req); err != nil {
		writeRPCResp(conn, rpcResponse{OK: false, Error: "invalid request JSON"})
		return
	}
	switch req.Op {
	case "ping", "status":
		writeRPCResp(conn, rpcResponse{OK: true, Meta: s.Meta()})
	case "queue":
		p := strings.TrimSpace(req.Prompt)
		if p == "" {
			writeRPCResp(conn, rpcResponse{OK: false, Error: "prompt is empty"})
			return
		}
		s.mu.Lock()
		s.queue = append(s.queue, p)
		s.meta.QueuedCount = len(s.queue)
		s.meta.UpdatedAt = time.Now().UTC()
		s.flushMetaLocked()
		m := s.meta
		qlen := len(s.queue)
		s.mu.Unlock()
		s.notifyWorker()
		writeRPCResp(conn, rpcResponse{OK: true, Meta: m, Queued: qlen})
	case "logs":
		data, _, err := readTailBounded(s.logPath, maxRPCLogBytes)
		if err != nil && !os.IsNotExist(err) {
			writeRPCResp(conn, rpcResponse{OK: false, Error: err.Error()})
			return
		}
		tailed := selectTailLines(scrubWith(s.opts.Redactor, string(data)), req.Tail)
		var lines []string
		if trimmed := strings.TrimSuffix(tailed, "\n"); trimmed != "" {
			lines = strings.Split(trimmed, "\n")
		}
		resp := rpcResponse{OK: true, Meta: s.Meta(), Lines: lines}
		writeBoundedLogsRPCResp(conn, resp)
	case "set_settled":
		s.mu.Lock()
		s.meta.Settled = req.Settled
		s.meta.UpdatedAt = time.Now().UTC()
		s.flushMetaLocked()
		m := s.meta
		s.mu.Unlock()
		writeRPCResp(conn, rpcResponse{OK: true, Meta: m})
	case "set_snoozed":
		s.mu.Lock()
		if req.SnoozedUntil.IsZero() {
			s.meta.SnoozedUntil = time.Time{}
		} else {
			s.meta.SnoozedUntil = req.SnoozedUntil.UTC()
		}
		s.meta.UpdatedAt = time.Now().UTC()
		s.flushMetaLocked()
		m := s.meta
		s.mu.Unlock()
		writeRPCResp(conn, rpcResponse{OK: true, Meta: m})
	case "stop":
		writeRPCResp(conn, rpcResponse{OK: true, Meta: s.Meta()})
		s.RequestStop()
	default:
		writeRPCResp(conn, rpcResponse{OK: false, Error: "unknown op " + req.Op})
	}
}

func writeRPCResp(w io.Writer, resp rpcResponse) {
	b, err := json.Marshal(resp)
	if err != nil {
		return
	}
	_, _ = w.Write(append(b, '\n'))
}

// writeBoundedLogsRPCResp ensures the serialized JSON response for RPC "logs"
// always stays safely below maxRPCBytes so clients using bufio.Scanner never
// fail with "token too long" on verbose logs.
func writeBoundedLogsRPCResp(w io.Writer, resp rpcResponse) {
	const limit = maxRPCBytes - 1024
	for {
		b, err := json.Marshal(resp)
		if err != nil {
			return
		}
		if len(b)+1 <= limit || len(resp.Lines) == 0 {
			if len(b)+1 > limit {
				// Even a single line or Meta exceeded limit: truncate lines.
				resp.Lines = nil
				b, err = json.Marshal(resp)
				if err != nil {
					return
				}
			}
			_, _ = w.Write(append(b, '\n'))
			return
		}
		if len(resp.Lines) == 1 {
			// Single very long line: truncate its tail/head to fit.
			line := resp.Lines[0]
			keep := len(line) / 2
			if keep > limit/2 {
				keep = limit / 2
			}
			if keep == 0 {
				resp.Lines = nil
			} else {
				resp.Lines[0] = line[len(line)-keep:]
			}
			continue
		}
		// Drop the oldest half of lines to converge in O(log N) marshals.
		drop := len(resp.Lines) / 2
		if drop < 1 {
			drop = 1
		}
		resp.Lines = resp.Lines[drop:]
	}
}

func (s *Supervisor) notifyWorker() {
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

func (s *Supervisor) popNext() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.queue) == 0 {
		return "", false
	}
	next := s.queue[0]
	s.queue = s.queue[1:]
	s.meta.QueuedCount = len(s.queue)
	s.meta.UpdatedAt = time.Now().UTC()
	s.flushMetaLocked()
	return next, true
}

func (s *Supervisor) queueLen() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.queue)
}

func (s *Supervisor) setStatus(status, errMsg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.meta.Status = status
	s.meta.Error = session.SanitizeWindowTitle(scrubWith(s.opts.Redactor, errMsg))
	s.meta.UpdatedAt = time.Now().UTC()
	s.flushMetaLocked()
}
