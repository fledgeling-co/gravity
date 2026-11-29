package schedule

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/redact"
)

func TestParseSpecDuration(t *testing.T) {
	valid := []struct {
		raw  string
		want time.Duration
	}{
		{"10s", 10 * time.Second},
		{"30s", 30 * time.Second},
		{"5m", 5 * time.Minute},
		{"1h", time.Hour},
		{"1m30s", 90 * time.Second},
	}
	for _, tc := range valid {
		sp, err := ParseSpec(tc.raw)
		if err != nil {
			t.Fatalf("ParseSpec(%q): %v", tc.raw, err)
		}
		if sp.IsCron || sp.Interval != tc.want {
			t.Fatalf("ParseSpec(%q) = %+v, want duration %v", tc.raw, sp, tc.want)
		}
		base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
		next, err := sp.Next(base)
		if err != nil || !next.Equal(base.Add(tc.want)) {
			t.Fatalf("Next(%q) = (%v, %v)", tc.raw, next, err)
		}
	}

	invalid := []string{"", "0s", "-10s", "1s", "9s", "9999ms", "abc", "* * * *", "* * * * * *"}
	for _, raw := range invalid {
		if _, err := ParseSpec(raw); err == nil {
			t.Errorf("ParseSpec(%q) succeeded, expected error", raw)
		}
	}
}

func TestParseSpecCron(t *testing.T) {
	base := time.Date(2026, 3, 15, 10, 7, 30, 0, time.UTC) // Sunday

	cases := []struct {
		expr string
		from time.Time
		want time.Time
	}{
		{
			expr: "*/5 * * * *",
			from: base,
			want: time.Date(2026, 3, 15, 10, 10, 0, 0, time.UTC),
		},
		{
			expr: "0 9 * * 1-5",
			from: base, // Sunday -> Monday 09:00
			want: time.Date(2026, 3, 16, 9, 0, 0, 0, time.UTC),
		},
		{
			expr: "15,45 10-12/2 * * *",
			from: time.Date(2026, 3, 15, 10, 45, 0, 0, time.UTC),
			want: time.Date(2026, 3, 15, 12, 15, 0, 0, time.UTC),
		},
		{
			expr: "0 0 * * 7", // 7 == Sunday
			from: time.Date(2026, 3, 16, 0, 0, 0, 0, time.UTC),
			want: time.Date(2026, 3, 22, 0, 0, 0, 0, time.UTC),
		},
		{
			expr: "0 0 * * 5-7",                                 // Fri..Sun
			from: time.Date(2026, 3, 14, 12, 0, 0, 0, time.UTC), // Saturday -> Sunday
			want: time.Date(2026, 3, 15, 0, 0, 0, 0, time.UTC),
		},
		{
			expr: "0 0 29 2 *", // Leap year Feb 29
			from: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			want: time.Date(2028, 2, 29, 0, 0, 0, 0, time.UTC),
		},
		{
			expr: "0 0 29 2 *", // Century non-leap gap: 2096 -> 2104 (2100 is not a leap year)
			from: time.Date(2096, 3, 1, 0, 0, 0, 0, time.UTC),
			want: time.Date(2104, 2, 29, 0, 0, 0, 0, time.UTC),
		},
		{
			expr: "0 0 20 * 1",                                 // Vixie OR semantics: either 20th of month OR Monday
			from: time.Date(2026, 3, 15, 0, 0, 0, 0, time.UTC), // Sun 15 -> Mon 16 matches DOW
			want: time.Date(2026, 3, 16, 0, 0, 0, 0, time.UTC),
		},
	}

	for _, tc := range cases {
		sp, err := ParseSpec(tc.expr)
		if err != nil {
			t.Fatalf("ParseSpec(%q): %v", tc.expr, err)
		}
		if !sp.IsCron {
			t.Fatalf("ParseSpec(%q): expected IsCron=true", tc.expr)
		}
		got, err := sp.Next(tc.from)
		if err != nil {
			t.Fatalf("Next(%q): %v", tc.expr, err)
		}
		if !got.Equal(tc.want) {
			t.Errorf("Next(%q, %v) = %v, want %v", tc.expr, tc.from, got, tc.want)
		}
	}

	badCron := []string{
		"*/0 * * * *",
		"60 * * * *",
		"* 24 * * *",
		"* * 0 * *",
		"* * 32 * *",
		"* * * 13 *",
		"* * * * 8",
		"5-2 * * * *",
		"1,,2 * * * *",
		"0 0 31 2 *", // impossible date
		"0 0 31 4 *", // impossible date
	}
	for _, expr := range badCron {
		if _, err := ParseSpec(expr); err == nil {
			t.Errorf("ParseSpec(%q) succeeded, expected error", expr)
		}
	}
}

func TestSchedulerMaxIterationsLimitExceeded(t *testing.T) {
	sessionDir := t.TempDir()
	var runs atomic.Int32
	s, err := New(Options{
		SessionDir:    sessionDir,
		MaxIterations: 3,
		Runner: func(_ context.Context, task Task) (RunResult, error) {
			n := runs.Add(1)
			return RunResult{Output: "ok", CostUSD: 0.01 * float64(n)}, nil
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close()

	// Requesting above ceiling fails closed with SCHEDULE_LIMIT_EXCEEDED.
	_, err = s.Add(AddOptions{Spec: "30s", Prompt: "check", MaxIterations: 4})
	var ge *errs.Error
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonScheduleLimitExceeded {
		t.Fatalf("expected SCHEDULE_LIMIT_EXCEEDED on Add > ceiling, got %v", err)
	}

	task, err := s.Add(AddOptions{Spec: "30s", Prompt: "check status", MaxIterations: 2})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}

	if _, err := s.RunOnce(context.Background(), task.ID); err != nil {
		t.Fatalf("RunOnce #1: %v", err)
	}
	if _, err := s.RunOnce(context.Background(), task.ID); err != nil {
		t.Fatalf("RunOnce #2: %v", err)
	}

	got, ok := s.Get(task.ID)
	if !ok {
		t.Fatal("task missing")
	}
	if got.Status != StatusCompleted || got.Iterations != 2 || got.LastReason != string(errs.ReasonScheduleLimitExceeded) {
		t.Fatalf("unexpected task state after hitting max_iterations: %+v", got)
	}

	// 3rd RunOnce fails closed with SCHEDULE_LIMIT_EXCEEDED.
	_, err = s.RunOnce(context.Background(), task.ID)
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonScheduleLimitExceeded {
		t.Fatalf("expected SCHEDULE_LIMIT_EXCEEDED on 3rd RunOnce, got %v", err)
	}

	// Resume at limit also fails closed with SCHEDULE_LIMIT_EXCEEDED.
	_, err = s.Resume(task.ID)
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonScheduleLimitExceeded {
		t.Fatalf("expected SCHEDULE_LIMIT_EXCEEDED on Resume at cap, got %v", err)
	}
}

func TestSchedulerSpendCap(t *testing.T) {
	sessionDir := t.TempDir()
	costs := []float64{0.30, 0.25}
	idx := 0
	s, err := New(Options{
		SessionDir:         sessionDir,
		MaxIterations:      10,
		DefaultMaxSpendUSD: 1.00,
		Runner: func(_ context.Context, _ Task) (RunResult, error) {
			c := costs[idx]
			idx++
			return RunResult{Output: "ran", CostUSD: c}, nil
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close()

	// Exceeding scheduler spend ceiling fails closed.
	_, err = s.Add(AddOptions{Spec: "1m", Prompt: "too expensive", MaxSpendUSD: 2.00})
	var ge *errs.Error
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonBudgetExhausted {
		t.Fatalf("expected BUDGET_EXHAUSTED on Add > spend ceiling, got %v", err)
	}

	task, err := s.Add(AddOptions{Spec: "1m", Prompt: "bounded cost", MaxSpendUSD: 0.50})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if _, err := s.RunOnce(context.Background(), task.ID); err != nil {
		t.Fatalf("RunOnce #1: %v", err)
	}
	after1, _ := s.Get(task.ID)
	if after1.Status != StatusActive {
		t.Fatalf("expected active after $0.30/$0.50, got %+v", after1)
	}

	if _, err := s.RunOnce(context.Background(), task.ID); err != nil {
		t.Fatalf("RunOnce #2: %v", err)
	}
	after2, _ := s.Get(task.ID)
	if after2.Status != StatusStopped || after2.LastReason != string(errs.ReasonBudgetExhausted) {
		t.Fatalf("expected stopped with BUDGET_EXHAUSTED after $0.55/$0.50, got %+v", after2)
	}

	_, err = s.RunOnce(context.Background(), task.ID)
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonBudgetExhausted {
		t.Fatalf("expected BUDGET_EXHAUSTED on RunOnce after spend cap, got %v", err)
	}
}

func TestSchedulerPersistencePermissionsAndSecretRedaction(t *testing.T) {
	sessionDir := t.TempDir()
	fakePromptSecret := "AIzaSyC12345678901234567890123456789012"
	fakeOutputSecret := "sk-ant-api03-123456789012345678901234567890"
	customLit := "my-private-webhook-secret-7777"

	red := redact.New()
	red.AddLiteral(customLit)

	s, err := New(Options{
		SessionDir:    sessionDir,
		MaxIterations: 10,
		Redactor:      red,
		Runner: func(_ context.Context, _ Task) (RunResult, error) {
			return RunResult{Output: "token=" + fakeOutputSecret + " lit=" + customLit, CostUSD: 0.02}, nil
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	task, err := s.Add(AddOptions{
		Spec:   "*/5 * * * *",
		Prompt: "deploy using " + fakePromptSecret + " and " + customLit,
	})
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if _, err := s.RunOnce(context.Background(), task.ID); err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if _, err := s.Pause(task.ID); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	if _, err := s.Resume(task.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// Verify 0600 file mode and zero raw secrets on disk.
	file := filepath.Join(sessionDir, FileName)
	info, err := os.Stat(file)
	if err != nil {
		t.Fatalf("stat %s: %v", file, err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("schedules.json perm = %o, want 0600", perm)
	}
	rawBytes, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	raw := string(rawBytes)
	for _, secret := range []string{fakePromptSecret, fakeOutputSecret, customLit} {
		if strings.Contains(raw, secret) {
			t.Fatalf("raw secret %q leaked into schedules.json:\n%s", secret, raw)
		}
	}
	if !strings.Contains(raw, redact.Mask) {
		t.Fatalf("expected %q in schedules.json", redact.Mask)
	}

	// Reload into a new scheduler with tightened MaxIterations ceiling.
	s2, err := New(Options{
		SessionDir:    sessionDir,
		MaxIterations: 5,
		Redactor:      red,
	})
	if err != nil {
		t.Fatalf("reload New: %v", err)
	}
	defer s2.Close()

	reloaded, ok := s2.Get(task.ID)
	if !ok {
		t.Fatal("reloaded task missing")
	}
	if reloaded.Iterations != 1 || reloaded.MaxIterations != 5 || reloaded.Status != StatusActive {
		t.Fatalf("unexpected reloaded task: %+v", reloaded)
	}
	task2, err := s2.Add(AddOptions{Spec: "30s", Prompt: "second"})
	if err != nil {
		t.Fatalf("Add after reload: %v", err)
	}
	if task2.ID == task.ID {
		t.Fatalf("ID collision after reload: %q", task2.ID)
	}
}

func TestSchedulerBackgroundLoopAndLeakFreeClose(t *testing.T) {
	// Baseline goroutine count before creating scheduler.
	runtime.GC()
	time.Sleep(20 * time.Millisecond)
	baseG := runtime.NumGoroutine()

	var clockMu sync.Mutex
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	getNow := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	inFlightStarted := make(chan struct{}, 1)
	inFlightCanceled := make(chan struct{}, 1)
	var fastCount atomic.Int32
	iter1Done := make(chan struct{}, 1)
	doneFast := make(chan struct{}, 1)

	s, err := New(Options{
		SessionDir:    t.TempDir(),
		MaxIterations: 10,
		Clock:         getNow,
		OnEvent: func(task Task, rec RunRecord) {
			if task.Prompt == "fast-task" {
				if rec.Iteration == 1 {
					select {
					case iter1Done <- struct{}{}:
					default:
					}
				}
				if rec.Iteration >= 2 {
					select {
					case doneFast <- struct{}{}:
					default:
					}
				}
			}
		},
		Runner: func(ctx context.Context, task Task) (RunResult, error) {
			if task.Prompt == "block-until-cancel" {
				select {
				case inFlightStarted <- struct{}{}:
				default:
				}
				<-ctx.Done()
				select {
				case inFlightCanceled <- struct{}{}:
				default:
				}
				return RunResult{}, ctx.Err()
			}
			fastCount.Add(1)
			return RunResult{Output: "tick", CostUSD: 0.01}, nil
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	t1, err := s.Add(AddOptions{Spec: "10s", Prompt: "fast-task", MaxIterations: 2})
	if err != nil {
		t.Fatal(err)
	}
	// Advance clock past t1's NextRunAt and wake loop by adding t2.
	advance(20 * time.Second)
	t2, err := s.Add(AddOptions{Spec: "1h", Prompt: "block-until-cancel", MaxIterations: 5})
	if err != nil {
		t.Fatal(err)
	}

	select {
	case <-iter1Done:
	case <-time.After(3 * time.Second):
		t.Fatalf("background loop did not execute fast-task iter 1 (count=%d)", fastCount.Load())
	}

	// Advance clock past t1's 2nd NextRunAt (and t2's 1h NextRunAt) and wake loop.
	advance(2 * time.Hour)
	if _, err := s.Add(AddOptions{Spec: "2h", Prompt: "waker"}); err != nil {
		t.Fatal(err)
	}

	select {
	case <-doneFast:
	case <-time.After(3 * time.Second):
		t.Fatalf("background loop did not execute fast-task twice (count=%d)", fastCount.Load())
	}

	select {
	case <-inFlightStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("blocking task never entered in-flight runner")
	}

	// Concurrently exercise read/control paths while closing (verified under -race).
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 10; i++ {
			_ = s.List()
			_, _ = s.Get(t1.ID)
			_, _ = s.Pause(t2.ID)
		}
	}()

	if err := s.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	wg.Wait()

	select {
	case <-inFlightCanceled:
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight task was not canceled by Close()")
	}

	// Idempotent second Close().
	if err := s.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}

	// Confirm no leaked scheduler goroutines remain.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if runtime.NumGoroutine() <= baseG+1 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	if cur := runtime.NumGoroutine(); cur > baseG+2 {
		t.Fatalf("goroutine leak after Close(): baseline=%d current=%d", baseG, cur)
	}
}

func TestSchedulerReloadSanitizesTamperedCounters(t *testing.T) {
	sessionDir := t.TempDir()
	tampered := `{
  "schema_version": 1,
  "next_id": 3,
  "tasks": [
    {"id": "sched-1", "spec": "30s", "prompt": "neg iter", "status": "active", "iterations": -5, "max_iterations": 10},
    {"id": "sched-2", "spec": "30s", "prompt": "neg spend", "status": "active", "iterations": 1, "max_iterations": 10, "spend_usd": -2.5, "max_spend_usd": 1.0},
    {"id": "sched-3", "spec": "30s", "prompt": "neg cap", "status": "active", "iterations": 1, "max_iterations": 10, "spend_usd": 0.1, "max_spend_usd": -1.0}
  ]
}`
	if err := os.WriteFile(filepath.Join(sessionDir, FileName), []byte(tampered), 0o600); err != nil {
		t.Fatal(err)
	}

	s, err := New(Options{
		SessionDir:         sessionDir,
		MaxIterations:      10,
		DefaultMaxSpendUSD: 0.50,
		Runner: func(_ context.Context, _ Task) (RunResult, error) {
			t.Error("tampered task must never execute")
			return RunResult{}, nil
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s.Close()

	for _, id := range []string{"sched-1", "sched-2", "sched-3"} {
		task, ok := s.Get(id)
		if !ok {
			t.Fatalf("%s missing", id)
		}
		if task.Status != StatusFailed {
			t.Errorf("%s status = %s, want failed", id, task.Status)
		}
		if task.Iterations < 0 || task.SpendUSD < 0 || task.MaxSpendUSD < 0 {
			t.Errorf("%s still has negative values: %+v", id, task)
		}
		if _, err := s.RunOnce(context.Background(), id); err == nil {
			t.Errorf("RunOnce(%s) succeeded on tampered failed task", id)
		}
	}
}

// b5-016: Pause/Resume/Stop roll back in-memory state when persistence fails;
// New validates loaded task ID and known Status (failing closed to failed);
// store.go rejects symlinks and tightens existing directory permissions to 0700.
func TestSchedulerRollbackUnknownStatusAndStoreSymlinkGuards(t *testing.T) {
	// 1. Unknown status fails closed to StatusFailed; empty ID is ignored.
	dir1 := t.TempDir()
	raw := `{
  "schema_version": 1,
  "next_id": 2,
  "tasks": [
    {"id": "", "spec": "10s", "prompt": "empty-id", "status": "active", "max_iterations": 3},
    {"id": "sched-2", "spec": "10s", "prompt": "unknown-status", "status": "bogus_state", "max_iterations": 3}
  ]
}`
	if err := os.WriteFile(filepath.Join(dir1, FileName), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	s1, err := New(Options{
		SessionDir: dir1,
		Runner: func(_ context.Context, _ Task) (RunResult, error) {
			t.Error("unknown-status task must never run")
			return RunResult{}, nil
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer s1.Close()

	if _, ok := s1.Get(""); ok {
		t.Fatal("empty task ID should not be loaded")
	}
	t2, ok := s1.Get("sched-2")
	if !ok || t2.Status != StatusFailed {
		t.Fatalf("unknown status task = (%+v, %v), want StatusFailed", t2, ok)
	}
	if _, err := s1.RunOnce(context.Background(), "sched-2"); err == nil {
		t.Fatal("RunOnce succeeded on task loaded with unknown status")
	}

	// 2. Existing loose-mode directory (0755) is tightened to 0700 on save.
	looseDir := filepath.Join(t.TempDir(), "loose-sess")
	if err := os.MkdirAll(looseDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(looseDir, 0o755)
	s2, err := New(Options{SessionDir: looseDir})
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()

	added, err := s2.Add(AddOptions{Spec: "30s", Prompt: "check build"})
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(looseDir)
	if err != nil || fi.Mode().Perm() != 0o700 {
		t.Fatalf("session dir mode after save = %o (err=%v), want 0700", fi.Mode().Perm(), err)
	}

	// 3. Inject persistence failure via symlinked schedules.json and verify
	// Pause, Stop, and Resume all roll back in-memory state on persist error.
	storeFile := filepath.Join(looseDir, FileName)
	outside := filepath.Join(t.TempDir(), "outside.json")
	_ = os.WriteFile(outside, []byte("{}"), 0o600)

	// Force Pause failure -> must stay StatusActive with original UpdatedAt.
	origBeforePause, _ := s2.Get(added.ID)
	_ = os.Remove(storeFile)
	if err := os.Symlink(outside, storeFile); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, err := s2.Pause(added.ID); err == nil {
		t.Fatal("Pause must fail when schedules.json is a symlink")
	}
	afterFailedPause, _ := s2.Get(added.ID)
	if afterFailedPause.Status != StatusActive || !afterFailedPause.UpdatedAt.Equal(origBeforePause.UpdatedAt) {
		t.Fatalf("Pause did not roll back: got status=%s updated=%v, want active/%v",
			afterFailedPause.Status, afterFailedPause.UpdatedAt, origBeforePause.UpdatedAt)
	}

	// Force Stop failure -> must stay StatusActive with original UpdatedAt.
	if _, err := s2.Stop(added.ID); err == nil {
		t.Fatal("Stop must fail when schedules.json is a symlink")
	}
	afterFailedStop, _ := s2.Get(added.ID)
	if afterFailedStop.Status != StatusActive || !afterFailedStop.UpdatedAt.Equal(origBeforePause.UpdatedAt) {
		t.Fatalf("Stop did not roll back: got status=%s updated=%v", afterFailedStop.Status, afterFailedStop.UpdatedAt)
	}

	// Remove symlink so Pause succeeds, then plant symlink again and test Resume rollback.
	_ = os.Remove(storeFile)
	paused, err := s2.Pause(added.ID)
	if err != nil || paused.Status != StatusPaused {
		t.Fatalf("Pause after removing symlink: (%+v, %v)", paused, err)
	}
	_ = os.Remove(storeFile)
	_ = os.Symlink(outside, storeFile)
	if _, err := s2.Resume(added.ID); err == nil {
		t.Fatal("Resume must fail when schedules.json is a symlink")
	}
	afterFailedResume, _ := s2.Get(added.ID)
	if afterFailedResume.Status != StatusPaused ||
		!afterFailedResume.NextRunAt.Equal(paused.NextRunAt) ||
		!afterFailedResume.UpdatedAt.Equal(paused.UpdatedAt) {
		t.Fatalf("Resume did not roll back: got %+v, want %+v", afterFailedResume, paused)
	}

	// 4. loadPersistedStore refuses symlinked schedules.json.
	if _, err := New(Options{SessionDir: looseDir}); err == nil {
		t.Fatal("New must refuse symlinked schedules.json")
	}
}
