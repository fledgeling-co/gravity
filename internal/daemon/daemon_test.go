package daemon_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/fledgeling-co/gravity/internal/daemon"
	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/redact"
)

// TestHelperBgSupervisor is NOT a standalone test — it is re-executed by
// subprocess tests via StartDetached when GRAVITY_TEST_BG_HELPER=1.
func TestHelperBgSupervisor(t *testing.T) {
	if os.Getenv("GRAVITY_TEST_BG_HELPER") != "1" {
		return
	}
	mode := os.Getenv("GRAVITY_TEST_BG_MODE")
	switch mode {
	case "crash":
		os.Exit(2)
	case "stubborn":
		// Ignore SIGTERM and spawn a grandchild sleep process in the same
		// process group to prove Stop escalates to -pgid SIGKILL.
		signal.Ignore(syscall.SIGTERM)
		child := exec.Command("sleep", "60")
		if err := child.Start(); err == nil {
			if pf := os.Getenv("GRAVITY_TEST_GRANDCHILD_PID_FILE"); pf != "" {
				_ = os.WriteFile(pf, []byte(strconv.Itoa(child.Process.Pid)), 0o600)
			}
		}
		sup, err := daemon.NewSupervisor(daemon.SupervisorOptions{
			Root:          os.Getenv("GRAVITY_BG_ROOT"),
			ID:            os.Getenv("GRAVITY_BG_ID"),
			SocketPath:    os.Getenv("GRAVITY_BG_SOCK"),
			KeepIdle:      true,
			InitialPrompt: "hold",
			RunTurn: func(ctx context.Context, prompt string, emit func(string)) error {
				emit("stubborn holding")
				// Deliberately ignore ctx cancel so Stop must escalate to SIGKILL.
				select {}
			},
		})
		if err != nil {
			os.Exit(3)
		}
		_ = sup.Serve(context.Background())
		os.Exit(0)
	default:
		sup, err := daemon.NewSupervisor(daemon.SupervisorOptions{
			Root:          os.Getenv("GRAVITY_BG_ROOT"),
			ID:            os.Getenv("GRAVITY_BG_ID"),
			SocketPath:    os.Getenv("GRAVITY_BG_SOCK"),
			KeepIdle:      true,
			InitialPrompt: os.Getenv("GRAVITY_TEST_INITIAL_PROMPT"),
			RunTurn: func(ctx context.Context, prompt string, emit func(string)) error {
				emit("echo: " + prompt)
				emit("secret check: AIzaSyTestSecretKey123456789012345678901")
				return nil
			},
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(4)
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err := sup.Serve(ctx); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(5)
		}
		os.Exit(0)
	}
}

func TestZeroBackgroundProcsAtIdle_PERF3(t *testing.T) {
	root := filepath.Join(t.TempDir(), "bg-never-created")
	before := runtime.NumGoroutine()

	list, err := daemon.List(root)
	if err != nil {
		t.Fatalf("List missing root: %v", err)
	}
	if len(list) != 0 {
		t.Fatalf("expected 0 sessions, got %d", len(list))
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("List must not create state root at idle; stat err=%v", err)
	}

	_, err = daemon.Inspect(root, "bg-nonexistent")
	assertReason(t, err, errs.ReasonDaemonUnavailable)

	_, err = daemon.Ping(context.Background(), root, "bg-nonexistent")
	assertReason(t, err, errs.ReasonDaemonUnavailable)

	_, err = daemon.Resolve(root, "bg-nonexistent")
	assertReason(t, err, errs.ReasonDaemonUnavailable)

	after := runtime.NumGoroutine()
	if after > before+1 {
		t.Fatalf("idle daemon operations spawned goroutines: before=%d after=%d", before, after)
	}
}

func TestValidateIDRejectsTraversalAndControls(t *testing.T) {
	bad := []string{
		"",
		".",
		"..",
		"../escape",
		"a/b",
		`a\b`,
		".hidden",
		"bad\x1b[31m",
		"bad\x00null",
		strings.Repeat("a", 97),
	}
	for _, id := range bad {
		if err := daemon.ValidateID(id); err == nil {
			t.Errorf("ValidateID(%q) unexpectedly succeeded", id)
		}
	}
	if err := daemon.ValidateID("bg-20261129T010203-deadbeef"); err != nil {
		t.Errorf("ValidateID valid id failed: %v", err)
	}
}

func TestSupervisorInProcessLifecyclePermissionsRedactionAndAttach(t *testing.T) {
	// Use a short /tmp dir so the Unix socket lives directly at <root>/<id>/c.sock
	// and we can verify its exact 0600 permissions inside the 0700 session dir.
	root, err := os.MkdirTemp("/tmp", "gbg-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })

	red := redact.New()
	red.AddLiteral("TOP_SECRET_LITERAL_999")

	var mu sync.Mutex
	var seenPrompts []string
	turnDone := make(chan string, 8)

	sup, err := daemon.NewSupervisor(daemon.SupervisorOptions{
		Root:          root,
		ID:            "bg-inproc-1",
		Title:         "Fix \x1b[31mauth\x1b[0m bug",
		WorkDir:       t.TempDir(),
		Branch:        "feat/auth",
		InitialPrompt: "initial check TOP_SECRET_LITERAL_999",
		KeepIdle:      true,
		Redactor:      red,
		RunTurn: func(ctx context.Context, prompt string, emit func(string)) error {
			mu.Lock()
			seenPrompts = append(seenPrompts, prompt)
			mu.Unlock()
			emit("line1: running " + prompt)
			emit("line2: leaked key AIzaSyTestSecretKey123456789012345678901 and TOP_SECRET_LITERAL_999")
			turnDone <- prompt
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewSupervisor: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- sup.Serve(ctx)
	}()

	// Wait for socket readiness.
	waitPing(t, root, "bg-inproc-1")

	// Verify 0700 dir and 0600 meta.json, output.log, and Unix socket permissions.
	sdir := filepath.Join(root, "bg-inproc-1")
	checkMode(t, sdir, 0o700)
	checkMode(t, filepath.Join(sdir, "meta.json"), 0o600)
	checkMode(t, filepath.Join(sdir, "output.log"), 0o600)
	checkMode(t, sup.SocketPath(), 0o600)
	if filepath.Dir(sup.SocketPath()) != sdir {
		t.Fatalf("expected direct socket inside %s, got %s", sdir, sup.SocketPath())
	}

	// Wait for initial turn to finish.
	select {
	case <-turnDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for initial turn")
	}

	// Verify List & Resolve (exact, prefix, title) + sanitized/redacted metadata.
	listed, err := daemon.List(root)
	if err != nil || len(listed) != 1 {
		t.Fatalf("List: len=%d err=%v", len(listed), err)
	}
	if strings.Contains(listed[0].Title, "\x1b") {
		t.Fatalf("title not sanitized: %q", listed[0].Title)
	}
	if strings.Contains(listed[0].Prompt, "TOP_SECRET_LITERAL_999") {
		t.Fatalf("prompt in meta not redacted: %q", listed[0].Prompt)
	}
	if m, err := daemon.Resolve(root, "bg-inproc"); err != nil || m.ID != "bg-inproc-1" {
		t.Fatalf("Resolve prefix: m=%+v err=%v", m, err)
	}
	if m, err := daemon.Resolve(root, "fix auth bug"); err != nil || m.ID != "bg-inproc-1" {
		t.Fatalf("Resolve title: m=%+v err=%v", m, err)
	}

	// Queue a follow-up prompt over the Unix socket.
	if _, err := daemon.Queue(context.Background(), root, "bg-inproc-1", "second turn"); err != nil {
		t.Fatalf("Queue: %v", err)
	}
	select {
	case got := <-turnDone:
		if got != "second turn" {
			t.Fatalf("expected second turn, got %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for queued turn")
	}

	// Verify Logs --tail and secret redaction.
	var logBuf bytes.Buffer
	if err := daemon.Logs(context.Background(), root, "bg-inproc-1", daemon.LogOptions{Tail: 4, Redactor: red}, &logBuf); err != nil {
		t.Fatalf("Logs: %v", err)
	}
	logOut := logBuf.String()
	if !strings.Contains(logOut, "running second turn") {
		t.Fatalf("expected queued turn output in logs, got:\n%s", logOut)
	}
	if strings.Contains(logOut, "AIzaSyTestSecretKey") || strings.Contains(logOut, "TOP_SECRET_LITERAL_999") {
		t.Fatalf("secret leaked in logs:\n%s", logOut)
	}
	// Verify raw output.log on disk also has zero secrets.
	rawDisk, err := os.ReadFile(filepath.Join(sdir, "output.log"))
	if err != nil {
		t.Fatalf("ReadFile output.log: %v", err)
	}
	if strings.Contains(string(rawDisk), "AIzaSyTestSecretKey") || strings.Contains(string(rawDisk), "TOP_SECRET_LITERAL_999") {
		t.Fatalf("secret persisted to output.log on disk:\n%s", string(rawDisk))
	}

	// Verify Attach streams output, forwards a prompt, and exits on /detach.
	pr, pw := ioPipe()
	var attachOut bytes.Buffer
	attachDone := make(chan error, 1)
	go func() {
		attachDone <- daemon.Attach(context.Background(), root, "bg-inproc-1", pr, &attachOut)
	}()
	_, _ = pw.Write([]byte("from attach\n"))
	select {
	case got := <-turnDone:
		if got != "from attach" {
			t.Fatalf("expected 'from attach', got %q", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for attached prompt")
	}
	// Give follow ticker a brief beat to drain the new line, then detach.
	time.Sleep(80 * time.Millisecond)
	_, _ = pw.Write([]byte("/detach\n"))
	_ = pw.Close()
	select {
	case err := <-attachDone:
		if err != nil {
			t.Fatalf("Attach returned error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Attach did not exit on /detach")
	}
	if !strings.Contains(attachOut.String(), "running from attach") {
		t.Fatalf("Attach output missed live line:\n%s", attachOut.String())
	}

	// Verify SetSettled, SetSnoozed, and SetSessionID survive subsequent live
	// Supervisor writes (WriteLog, Queue) AND graceful Stop/shutdown!
	sup.SetSessionID("sess-linked-99")
	snoozeUntil := time.Now().UTC().Add(2 * time.Hour).Truncate(time.Second)
	if err := daemon.SetSettled(root, "bg-inproc-1", true); err != nil {
		t.Fatalf("SetSettled: %v", err)
	}
	if err := daemon.SetSnoozed(root, "bg-inproc-1", snoozeUntil); err != nil {
		t.Fatalf("SetSnoozed: %v", err)
	}
	// Trigger live supervisor metadata writes after settle/snooze.
	sup.WriteLog("post-settle log line")
	if _, err := daemon.Queue(context.Background(), root, "bg-inproc-1", "post-settle turn"); err != nil {
		t.Fatalf("Queue after settle/snooze: %v", err)
	}
	select {
	case <-turnDone:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for post-settle turn")
	}
	inspected, err := daemon.Inspect(root, "bg-inproc-1")
	if err != nil {
		t.Fatalf("Inspect: %v", err)
	}
	if !inspected.Settled || !inspected.SnoozedUntil.Equal(snoozeUntil) || inspected.SessionID != "sess-linked-99" {
		t.Fatalf("settle/snooze clobbered while live: settled=%v snoozed=%v session=%q",
			inspected.Settled, inspected.SnoozedUntil, inspected.SessionID)
	}

	// Stop cleanly via daemon.Stop and verify settle/snooze STILL persisted through shutdown.
	if err := daemon.Stop(context.Background(), root, "bg-inproc-1"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	select {
	case err := <-serveErr:
		if err != nil {
			t.Fatalf("Serve returned error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Serve did not return after Stop")
	}
	afterStop, err := daemon.Inspect(root, "bg-inproc-1")
	if err != nil {
		t.Fatalf("Inspect after Stop: %v", err)
	}
	if !afterStop.Settled || !afterStop.SnoozedUntil.Equal(snoozeUntil) {
		t.Fatalf("settle/snooze lost during Stop/shutdown: settled=%v snoozed=%v (want true / %v)",
			afterStop.Settled, afterStop.SnoozedUntil, snoozeUntil)
	}

	// Socket must be unlinked and subsequent Ping/Queue must return DAEMON_UNAVAILABLE.
	if _, err := os.Stat(sup.SocketPath()); !os.IsNotExist(err) {
		t.Fatalf("socket still exists after Stop: %v", err)
	}
	_, err = daemon.Ping(context.Background(), root, "bg-inproc-1")
	assertReason(t, err, errs.ReasonDaemonUnavailable)
	_, err = daemon.Queue(context.Background(), root, "bg-inproc-1", "after stop")
	assertReason(t, err, errs.ReasonDaemonUnavailable)
}

func TestRealDetachedSubprocessLifecycleAndStalePIDCleanup(t *testing.T) {
	root := t.TempDir()
	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	// 1. Spawn a real detached subprocess via StartDetached.
	meta, err := daemon.StartDetached(context.Background(), root, daemon.StartOptions{
		ID:      "bg-sub-1",
		Title:   "Detached Build",
		WorkDir: t.TempDir(),
		Prompt:  "build everything",
		Binary:  bin,
		Args:    []string{"-test.run=^TestHelperBgSupervisor$"},
		Env: []string{
			"GRAVITY_TEST_BG_HELPER=1",
			"GRAVITY_TEST_BG_MODE=normal",
			"GRAVITY_TEST_INITIAL_PROMPT=hello detached",
		},
		ReadyTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("StartDetached: %v", err)
	}
	t.Cleanup(func() { _ = daemon.Stop(context.Background(), root, "bg-sub-1") })

	if meta.PID == 0 || meta.PID == os.Getpid() {
		t.Fatalf("expected external child PID, got %d (self=%d)", meta.PID, os.Getpid())
	}
	if meta.PGID != meta.PID {
		t.Fatalf("expected detached child in own process group: pid=%d pgid=%d", meta.PID, meta.PGID)
	}

	// Queue a turn and follow logs briefly until output arrives.
	if _, err := daemon.Queue(context.Background(), root, "bg-sub-1", "run tests"); err != nil {
		t.Fatalf("Queue: %v", err)
	}
	waitLogContains(t, root, "bg-sub-1", "echo: run tests")

	// Verify secret emitted by child supervisor was scrubbed.
	var buf bytes.Buffer
	if err := daemon.Logs(context.Background(), root, "bg-sub-1", daemon.LogOptions{}, &buf); err != nil {
		t.Fatalf("Logs: %v", err)
	}
	if strings.Contains(buf.String(), "AIzaSyTestSecretKey") {
		t.Fatalf("secret leaked from detached child:\n%s", buf.String())
	}

	// Stop cleanly and assert OS process exited.
	if err := daemon.Stop(context.Background(), root, "bg-sub-1"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := syscall.Kill(meta.PID, 0); err == nil {
		t.Fatalf("detached child PID %d still alive after Stop", meta.PID)
	}

	// 2. Stale-PID cleanup: spawn another detached child, SIGKILL it abruptly,
	// and verify daemon.List removes the dead socket and marks it stopped.
	meta2, err := daemon.StartDetached(context.Background(), root, daemon.StartOptions{
		ID:      "bg-stale-1",
		Title:   "Crash Test",
		WorkDir: t.TempDir(),
		Binary:  bin,
		Args:    []string{"-test.run=^TestHelperBgSupervisor$"},
		Env: []string{
			"GRAVITY_TEST_BG_HELPER=1",
			"GRAVITY_TEST_BG_MODE=normal",
		},
		ReadyTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("StartDetached #2: %v", err)
	}
	sock2 := meta2.SocketPath
	if err := syscall.Kill(-meta2.PGID, syscall.SIGKILL); err != nil {
		t.Fatalf("SIGKILL child: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if syscall.Kill(meta2.PID, 0) != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	all, err := daemon.List(root)
	if err != nil {
		t.Fatalf("List after crash: %v", err)
	}
	var found *daemon.Meta
	for i := range all {
		if all[i].ID == "bg-stale-1" {
			found = &all[i]
			break
		}
	}
	if found == nil {
		t.Fatal("bg-stale-1 missing from List")
	}
	if found.Status != daemon.StatusStopped {
		t.Fatalf("expected stale PID status=stopped, got %q", found.Status)
	}
	if sock2 != "" {
		if _, err := os.Stat(sock2); !os.IsNotExist(err) {
			t.Fatalf("stale socket %s was not cleaned up by List", sock2)
		}
	}
}

func TestStopEscalatesProcessGroupKill(t *testing.T) {
	root := t.TempDir()
	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")

	meta, err := daemon.StartDetached(context.Background(), root, daemon.StartOptions{
		ID:      "bg-stubborn-1",
		Title:   "Stubborn Process Group",
		WorkDir: t.TempDir(),
		Binary:  bin,
		Args:    []string{"-test.run=^TestHelperBgSupervisor$"},
		Env: []string{
			"GRAVITY_TEST_BG_HELPER=1",
			"GRAVITY_TEST_BG_MODE=stubborn",
			"GRAVITY_TEST_GRANDCHILD_PID_FILE=" + pidFile,
		},
		ReadyTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("StartDetached stubborn: %v", err)
	}
	t.Cleanup(func() {
		_ = syscall.Kill(-meta.PGID, syscall.SIGKILL)
	})

	// Wait for grandchild PID file to appear.
	var grandchildPID int
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if b, rerr := os.ReadFile(pidFile); rerr == nil {
			if p, perr := strconv.Atoi(strings.TrimSpace(string(b))); perr == nil && p > 0 {
				grandchildPID = p
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if grandchildPID == 0 {
		t.Fatal("grandchild process never wrote its PID")
	}

	if err := daemon.Stop(context.Background(), root, "bg-stubborn-1"); err != nil {
		t.Fatalf("Stop stubborn: %v", err)
	}
	if syscall.Kill(meta.PID, 0) == nil {
		t.Fatalf("stubborn supervisor PID %d still alive after Stop", meta.PID)
	}
	// Grandchild in same PGID must also be terminated by -pgid SIGKILL.
	dead := false
	for i := 0; i < 40; i++ {
		if syscall.Kill(grandchildPID, 0) != nil {
			dead = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !dead {
		_ = syscall.Kill(grandchildPID, syscall.SIGKILL)
		t.Fatalf("grandchild PID %d survived process-group Stop", grandchildPID)
	}
}

func TestStartDetachedEarlyCrashReturnsDaemonUnavailable(t *testing.T) {
	root := t.TempDir()
	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	_, err = daemon.StartDetached(context.Background(), root, daemon.StartOptions{
		ID:      "bg-crash-1",
		WorkDir: t.TempDir(),
		Binary:  bin,
		Args:    []string{"-test.run=^TestHelperBgSupervisor$"},
		Env: []string{
			"GRAVITY_TEST_BG_HELPER=1",
			"GRAVITY_TEST_BG_MODE=crash",
		},
		ReadyTimeout: 3 * time.Second,
	})
	assertReason(t, err, errs.ReasonDaemonUnavailable)
}

func TestLongSocketPathFallback(t *testing.T) {
	deep := filepath.Join(t.TempDir(),
		strings.Repeat("nested-dir-", 4),
		strings.Repeat("deep-state-", 4),
		"bg")
	sup, err := daemon.NewSupervisor(daemon.SupervisorOptions{
		Root:     deep,
		ID:       "bg-long-path-1",
		WorkDir:  t.TempDir(),
		KeepIdle: true,
		RunTurn: func(ctx context.Context, prompt string, emit func(string)) error {
			emit("ok: " + prompt)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewSupervisor deep path: %v", err)
	}
	if len(sup.SocketPath()) > 96 {
		t.Fatalf("fallback socket path too long (%d bytes): %s", len(sup.SocketPath()), sup.SocketPath())
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- sup.Serve(ctx) }()

	waitPing(t, deep, "bg-long-path-1")
	checkMode(t, sup.SocketPath(), 0o600)

	if err := daemon.Stop(context.Background(), deep, "bg-long-path-1"); err != nil {
		t.Fatalf("Stop deep path: %v", err)
	}
	<-done
	if _, err := os.Stat(sup.SocketPath()); !os.IsNotExist(err) {
		t.Fatalf("fallback socket was not removed on Stop: %v", err)
	}
}

func TestSymlinkSessionDirRefusedFailClosed(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(root, "bg-symlink")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatalf("Symlink: %v", err)
	}
	if _, err := daemon.Inspect(root, "bg-symlink"); err == nil {
		t.Fatal("Inspect followed symlink session dir")
	}
	if _, err := daemon.NewSupervisor(daemon.SupervisorOptions{
		Root: root,
		ID:   "bg-symlink",
		RunTurn: func(ctx context.Context, prompt string, emit func(string)) error {
			return nil
		},
	}); err == nil {
		t.Fatal("NewSupervisor followed symlink session dir")
	}
}

// --- helpers ----------------------------------------------------------------

func assertReason(t *testing.T, err error, want errs.Reason) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected AIP-193 %s error, got nil", want)
	}
	var e *errs.Error
	if !errors.As(err, &e) {
		t.Fatalf("expected *errs.Error (%s), got %T: %v", want, err, err)
	}
	if e.Reason != want {
		t.Fatalf("expected reason %s, got %s (%s)", want, e.Reason, e.Message)
	}
}

func checkMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat(%s): %v", path, err)
	}
	got := fi.Mode().Perm()
	if got != want {
		t.Fatalf("%s perm = %#o, want %#o", path, got, want)
	}
}

func waitPing(t *testing.T, root, id string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := daemon.Ping(context.Background(), root, id); err == nil {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s ping", id)
}

func waitLogContains(t *testing.T, root, id, substr string) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		var buf bytes.Buffer
		if err := daemon.Logs(context.Background(), root, id, daemon.LogOptions{}, &buf); err == nil {
			if strings.Contains(buf.String(), substr) {
				return
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q in %s logs", substr, id)
}

func ioPipe() (*os.File, *os.File) {
	r, w, err := os.Pipe()
	if err != nil {
		panic(err)
	}
	return r, w
}
