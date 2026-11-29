package daemon

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// b5-013: recycled PID after ungraceful supervisor crash must NOT be signaled
// by Stop or treated as alive by List/Inspect; opts.SocketPath outside sdir or
// shortSocketRoot (or symlinked) must be refused before unlink/listen.
func TestDaemonRecycledPIDNotKilledAndSocketPathValidated(t *testing.T) {
	// 1. Spawn an unrelated process in its own process group simulating a recycled PID.
	victim := exec.Command("sleep", "30")
	victim.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := victim.Start(); err != nil {
		t.Fatalf("start unrelated process: %v", err)
	}
	t.Cleanup(func() {
		_ = syscall.Kill(-victim.Process.Pid, syscall.SIGKILL)
		_ = victim.Wait()
	})

	root := t.TempDir()
	sdir, err := ensureSessionDir(root, "bg-recycled")
	if err != nil {
		t.Fatal(err)
	}
	// Unlocked lock file (OS released flock when dead supervisor was SIGKILLed).
	if err := os.WriteFile(filepath.Join(sdir, lockFileName), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	m := Meta{
		ID:         "bg-recycled",
		Status:     StatusRunning,
		PID:        victim.Process.Pid,
		PGID:       victim.Process.Pid,
		SocketPath: filepath.Join(sdir, sockFileName),
		StartedAt:  time.Now().UTC().Add(-time.Minute),
		UpdatedAt:  time.Now().UTC().Add(-time.Minute),
	}
	if err := writeMetaAtomic(sdir, m); err != nil {
		t.Fatal(err)
	}

	// Stop must NOT signal the unrelated victim process.
	if err := Stop(context.Background(), root, "bg-recycled"); err != nil {
		t.Fatalf("Stop(recycled): %v", err)
	}
	if err := syscall.Kill(victim.Process.Pid, 0); err != nil {
		t.Fatalf("Stop killed unrelated recycled PID %d: %v", victim.Process.Pid, err)
	}
	inspected, err := Inspect(root, "bg-recycled")
	if err != nil {
		t.Fatal(err)
	}
	if inspected.Status != StatusStopped {
		t.Fatalf("expected StatusStopped for recycled PID, got %q", inspected.Status)
	}

	// 2. NewSupervisor rejects SocketPath outside sdir / shortSocketRoot and
	// does NOT unlink the outside file.
	outsideTarget := filepath.Join(t.TempDir(), "precious.txt")
	if err := os.WriteFile(outsideTarget, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = NewSupervisor(SupervisorOptions{
		Root:       root,
		ID:         "bg-bad-sock",
		SocketPath: outsideTarget,
		RunTurn:    func(ctx context.Context, prompt string, emit func(string)) error { return nil },
	})
	if err == nil {
		t.Fatal("NewSupervisor accepted SocketPath outside session/short-socket dir")
	}
	if _, serr := os.Stat(outsideTarget); serr != nil {
		t.Fatalf("outside file was disturbed: %v", serr)
	}

	// 3. Symlinked SocketPath inside sdir is also refused.
	sdirSym, err := ensureSessionDir(root, "bg-sym-sock")
	if err != nil {
		t.Fatal(err)
	}
	symSock := filepath.Join(sdirSym, sockFileName)
	if err := os.Symlink(outsideTarget, symSock); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	_, err = NewSupervisor(SupervisorOptions{
		Root:       root,
		ID:         "bg-sym-sock",
		SocketPath: symSock,
		RunTurn:    func(ctx context.Context, prompt string, emit func(string)) error { return nil },
	})
	if err == nil {
		t.Fatal("NewSupervisor accepted symlinked SocketPath")
	}
}

// b5-014: WriteLog throttles meta.json fsyncs, readLastLogLine rejects symlinks
// and uses bounded tail seek, and RPC "logs" stays below maxRPCBytes on large logs.
func TestDaemonLogBoundsThrottledMetaAndLargeLogsRPC(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "gbg-b514-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })

	sup, err := NewSupervisor(SupervisorOptions{
		Root:     root,
		ID:       "bg-large-log",
		WorkDir:  t.TempDir(),
		KeepIdle: true,
		RunTurn: func(ctx context.Context, prompt string, emit func(string)) error {
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewSupervisor: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	serveDone := make(chan error, 1)
	go func() { serveDone <- sup.Serve(ctx) }()

	// Wait until socket responds to ping.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if resp, err := sendRPC(context.Background(), sup.SocketPath(), rpcRequest{Op: "ping"}); err == nil && resp.OK {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	// 1. Write 220 lines totaling ~1.76 MiB (> maxRPCBytes = 1 MiB) in a tight
	// burst and verify meta.json fsyncs are throttled to at most ~1/metaFlushInterval
	// (accounting for wall-clock elapsed time on slower -race CI runners) while
	// in-memory Meta().LastLine updates immediately.
	burstStart := time.Now()
	flushesBefore := sup.metaFlushCount()
	payload := strings.Repeat("x", 8000)
	for i := 0; i < 220; i++ {
		sup.WriteLog(payload)
	}
	sup.WriteLog("FINAL_MARKER_LINE")
	elapsed := time.Since(burstStart)
	flushesDelta := sup.metaFlushCount() - flushesBefore
	if sup.Meta().LastLine != "FINAL_MARKER_LINE" {
		t.Fatalf("in-memory LastLine = %q, want FINAL_MARKER_LINE", sup.Meta().LastLine)
	}
	maxExpected := int(elapsed/metaFlushInterval) + 2
	if maxExpected > 49 {
		maxExpected = 49
	}
	if flushesDelta > maxExpected {
		t.Fatalf("WriteLog burst triggered %d meta.json fsyncs for 221 lines in %s (expected throttled <= %d)", flushesDelta, elapsed.Round(time.Millisecond), maxExpected)
	}

	// 2. RPC "logs" must succeed cleanly without overflowing maxRPCBytes scanner.
	resp, err := sendRPC(context.Background(), sup.SocketPath(), rpcRequest{Op: "logs"})
	if err != nil || !resp.OK {
		t.Fatalf("RPC logs on >1.5 MiB output.log failed: resp=%+v err=%v", resp, err)
	}
	if len(resp.Lines) == 0 || resp.Lines[len(resp.Lines)-1] != "FINAL_MARKER_LINE" {
		t.Fatalf("RPC logs missed final line: count=%d", len(resp.Lines))
	}

	// 3. readLastLogLine uses bounded tail seek and finds FINAL_MARKER_LINE on >1.5 MiB file.
	if got := readLastLogLine(sup.logPath); got != "FINAL_MARKER_LINE" {
		t.Fatalf("readLastLogLine = %q, want FINAL_MARKER_LINE", got)
	}

	// Stop supervisor cleanly.
	if err := Stop(context.Background(), root, "bg-large-log"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	<-serveDone

	// Final flushed meta.json must reflect FINAL_MARKER_LINE.
	finalMeta, err := Inspect(root, "bg-large-log")
	if err != nil {
		t.Fatal(err)
	}
	if finalMeta.LastLine != "FINAL_MARKER_LINE" {
		t.Fatalf("final persisted LastLine = %q, want FINAL_MARKER_LINE", finalMeta.LastLine)
	}

	// 4. readLastLogLine refuses symlinked output.log.
	secret := filepath.Join(t.TempDir(), "secret.txt")
	_ = os.WriteFile(secret, []byte("SECRET_OUTSIDE_LINE\n"), 0o600)
	symLog := filepath.Join(t.TempDir(), "output.log")
	if err := os.Symlink(secret, symLog); err == nil {
		if got := readLastLogLine(symLog); got != "" {
			t.Fatalf("readLastLogLine followed symlink: got %q", got)
		}
	}
}

// Regression test: concurrent List/Inspect polling during Supervisor.Serve
// startup must never race with acquireLock or unlink the live control socket.
func TestDaemonStartupFlockNoRaceWithConcurrentList(t *testing.T) {
	for i := 0; i < 15; i++ {
		root := t.TempDir()
		sup, err := NewSupervisor(SupervisorOptions{
			Root:     root,
			ID:       "bg-startup-race",
			KeepIdle: true,
			RunTurn:  func(ctx context.Context, prompt string, emit func(string)) error { return nil },
		})
		if err != nil {
			t.Fatalf("iter %d NewSupervisor: %v", i, err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- sup.Serve(ctx) }()

		// Hammer List + Ping immediately while Serve acquires the flock and binds.
		deadline := time.Now().Add(3 * time.Second)
		ready := false
		for time.Now().Before(deadline) {
			_, _ = List(root)
			if _, perr := Ping(context.Background(), root, "bg-startup-race"); perr == nil {
				ready = true
				break
			}
			time.Sleep(2 * time.Millisecond)
		}
		if !ready {
			cancel()
			serveErr := <-done
			t.Fatalf("iter %d: supervisor never became pingable during concurrent List (serveErr=%v)", i, serveErr)
		}
		if err := Stop(context.Background(), root, "bg-startup-race"); err != nil {
			cancel()
			<-done
			t.Fatalf("iter %d: Stop: %v", i, err)
		}
		if err := <-done; err != nil {
			t.Fatalf("iter %d: Serve returned err: %v", i, err)
		}
		cancel()
	}
}
