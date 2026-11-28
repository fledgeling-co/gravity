package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/codemode"
	"github.com/fledgeling-co/gravity/internal/config"
	"github.com/fledgeling-co/gravity/internal/edit"
	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/policy"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/sandbox"
	"github.com/fledgeling-co/gravity/internal/schedule"
	"github.com/fledgeling-co/gravity/internal/workspace"
)

func TestCodeModeAndScheduleConfigHelpers(t *testing.T) {
	// Default: codemode.enabled=false, schedule.max_iterations=10.
	r := config.New().WithEnv(func(string) string { return "" })
	if CodeModeEnabled(r) {
		t.Fatal("CodeModeEnabled should default to false")
	}
	if CodeModeEnabled(nil) {
		t.Fatal("CodeModeEnabled(nil) should be false")
	}
	if got := ScheduleMaxIterations(r); got != 10 {
		t.Fatalf("default ScheduleMaxIterations = %d, want 10", got)
	}
	if got := ScheduleMaxIterations(nil); got != schedule.DefaultMaxIterations {
		t.Fatalf("ScheduleMaxIterations(nil) = %d, want %d", got, schedule.DefaultMaxIterations)
	}

	// CFG-3: repo layer cannot enable codemode.enabled or raise schedule.max_iterations.
	r.SetRepo("codemode.enabled", "true")
	r.SetRepo("schedule.max_iterations", "99")
	if CodeModeEnabled(r) {
		t.Fatal("repo config must not enable codemode.enabled")
	}
	if got := ScheduleMaxIterations(r); got != 10 {
		t.Fatalf("repo config raised schedule.max_iterations to %d, want 10", got)
	}

	// User layer can opt in and raise schedule.max_iterations; repo can tighten both.
	r.SetUser("codemode.enabled", "true")
	r.SetUser("schedule.max_iterations", "25")
	if !CodeModeEnabled(r) {
		t.Fatal("user codemode.enabled=true should enable Code Mode")
	}
	if got := ScheduleMaxIterations(r); got != 25 {
		t.Fatalf("user schedule.max_iterations = %d, want 25", got)
	}

	r.SetRepo("codemode.enabled", "false")
	r.SetRepo("schedule.max_iterations", "4")
	if CodeModeEnabled(r) {
		t.Fatal("repo should be able to tighten codemode.enabled back to false")
	}
	if got := ScheduleMaxIterations(r); got != 4 {
		t.Fatalf("repo tightening schedule.max_iterations = %d, want 4", got)
	}

	// Declaration only exposed when enabled.
	if _, ok := CodeModeToolDeclaration(false); ok {
		t.Fatal("CodeModeToolDeclaration(false) should not declare tool")
	}
	decl, ok := CodeModeToolDeclaration(true)
	if !ok || decl.Name != codemode.ToolName {
		t.Fatalf("CodeModeToolDeclaration(true) = (%+v, %v)", decl, ok)
	}
}

func TestNewCodeModeRunnerWithRealExecutor(t *testing.T) {
	wsDir := t.TempDir()
	fakeSecret := "AIzaSyF12345678901234567890123456789012"
	if err := os.WriteFile(filepath.Join(wsDir, "notes.txt"), []byte("hello gravity\nkey="+fakeSecret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ws, err := workspace.New(wsDir)
	if err != nil {
		t.Fatal(err)
	}
	exec := &runtime.Executor{
		WS:          ws,
		Edit:        edit.NewEngine(ws, nil),
		Redactor:    redact.New(),
		ArtifactDir: filepath.Join(t.TempDir(), "art"),
		Home:        t.TempDir(),
	}

	runner := NewCodeModeRunner(
		wsDir,
		exec.Home,
		sandbox.Outcome{State: sandbox.StateBwrap, CommandsAllowed: true},
		exec,
		runtime.ModePlan,
		policy.Policy{},
		true,
	)

	out, isErr, _ := runner.ExecuteToolArgs(context.Background(), map[string]any{
		"mode": "pipeline",
		"steps": []map[string]any{
			{"id": "read", "tool": "view_file", "args": map[string]any{"path": "notes.txt"}},
			{"id": "find", "tool": "grep_search", "args": map[string]any{"query": "hello gravity"}},
		},
	})
	if isErr {
		t.Fatalf("ExecuteToolArgs returned error: %s", out)
	}
	if !strings.Contains(out, "hello gravity") {
		t.Fatalf("expected file contents in output, got:\n%s", out)
	}
	if strings.Contains(out, fakeSecret) {
		t.Fatalf("secret leaked in Code Mode output:\n%s", out)
	}
	if !strings.Contains(out, redact.Mask) {
		t.Fatalf("expected %q in Code Mode output:\n%s", redact.Mask, out)
	}
}

func TestHandleScheduleCommand(t *testing.T) {
	sched, err := schedule.New(schedule.Options{
		SessionDir:    t.TempDir(),
		MaxIterations: 5,
	})
	if err != nil {
		t.Fatalf("schedule.New: %v", err)
	}
	defer sched.Close()

	// Empty list.
	out, err := HandleScheduleCommand(sched, "")
	if err != nil || !strings.Contains(out, "no scheduled tasks") {
		t.Fatalf("empty list = (%q, %v)", out, err)
	}

	// Add duration schedule.
	out, err = HandleScheduleCommand(sched, "add 30s check git status")
	if err != nil || !strings.Contains(out, "sched-1") {
		t.Fatalf("add duration = (%q, %v)", out, err)
	}

	// Add quoted 5-field cron schedule with flags and prompt flags preserved.
	out, err = HandleScheduleCommand(sched, `add "*/5 * * * *" --max-iterations=3 --max-usd 0.50 run tests --verbose`)
	if err != nil || !strings.Contains(out, "sched-2") {
		t.Fatalf("add cron = (%q, %v)", out, err)
	}
	t2, ok := sched.Get("sched-2")
	if !ok {
		t.Fatal("sched-2 missing")
	}
	if t2.Spec != "*/5 * * * *" || t2.MaxIterations != 3 || t2.MaxSpendUSD != 0.50 || t2.Prompt != "run tests --verbose" {
		t.Fatalf("unexpected parsed sched-2: %+v", t2)
	}

	// List shows both schedules.
	out, err = HandleScheduleCommand(sched, "list")
	if err != nil || !strings.Contains(out, "sched-1") || !strings.Contains(out, "sched-2") {
		t.Fatalf("list = (%q, %v)", out, err)
	}

	// Pause, resume, stop lifecycle.
	if out, err = HandleScheduleCommand(sched, "pause sched-1"); err != nil || !strings.Contains(out, "paused sched-1") {
		t.Fatalf("pause = (%q, %v)", out, err)
	}
	if out, err = HandleScheduleCommand(sched, "resume sched-1"); err != nil || !strings.Contains(out, "resumed sched-1") {
		t.Fatalf("resume = (%q, %v)", out, err)
	}
	if out, err = HandleScheduleCommand(sched, "stop sched-1"); err != nil || !strings.Contains(out, "stopped sched-1") {
		t.Fatalf("stop = (%q, %v)", out, err)
	}

	// Exceeding schedule.max_iterations fails closed with SCHEDULE_LIMIT_EXCEEDED.
	_, err = HandleScheduleCommand(sched, "add 1m --max-iterations=10 too many")
	var ge *errs.Error
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonScheduleLimitExceeded {
		t.Fatalf("expected SCHEDULE_LIMIT_EXCEEDED, got %v", err)
	}

	// Error cases (including +Inf / -Inf / NaN rejection on --max-usd).
	for _, bad := range []string{
		"add",
		"add 5s too fast",
		"add --bogus 1m hi",
		"add 1m --max-usd=+Inf hi",
		"add 1m --max-usd=-Inf hi",
		"add 1m --max-usd=NaN hi",
		"add 1m --max-usd +Inf hi",
		"add 1m --max-usd NaN hi",
		"pause",
		"resume",
		"stop",
		"bogus",
	} {
		if _, err := HandleScheduleCommand(sched, bad); err == nil {
			t.Errorf("HandleScheduleCommand(%q) succeeded, expected error", bad)
		}
	}
}
