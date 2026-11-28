package agydrive

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/loop"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/policy"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/sandbox"
)

// newHost builds a GatedHost over a real executor rooted at a temp workspace.
func newHost(t *testing.T, mode runtime.PermissionMode) (*GatedHost, string) {
	t.Helper()
	dir := t.TempDir()
	l, err := runtime.AssembleLoop(dir, nil, "", "", loop.Budget{})
	if err != nil {
		t.Fatalf("AssembleLoop: %v", err)
	}
	return &GatedHost{Exec: l.Exec, Mode: mode}, dir
}

func TestGatedHostDeniesWriteInPlanMode(t *testing.T) {
	h, dir := newHost(t, runtime.ModePlan)
	out, isErr := h.Call(context.Background(), "write_to_file", map[string]any{"path": "x.txt", "content": "hi"})
	if !isErr || !strings.Contains(out, "not permitted") {
		t.Errorf("plan mode must deny a write: out=%q isErr=%v", out, isErr)
	}
	if _, err := os.Stat(filepath.Join(dir, "x.txt")); err == nil {
		t.Errorf("denied write must not have created the file")
	}
}

func TestGatedHostRefusesCommandNeedingApproval(t *testing.T) {
	h, _ := newHost(t, runtime.ModeAsk)
	out, isErr := h.Call(context.Background(), "run_command", map[string]any{"command": "echo hi"})
	if !isErr || !strings.Contains(out, "needs approval") {
		t.Errorf("ask mode must refuse a command: out=%q isErr=%v", out, isErr)
	}
}

func TestGatedHostAllowsReadEvenInPlanMode(t *testing.T) {
	h, dir := newHost(t, runtime.ModePlan)
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("content here"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, isErr := h.Call(context.Background(), "view_file", map[string]any{"path": "a.txt"})
	if isErr || !strings.Contains(out, "content here") {
		t.Errorf("a read must run even in plan mode: out=%q isErr=%v", out, isErr)
	}
}

func TestGatedHostAllowsWriteInAutoMode(t *testing.T) {
	h, dir := newHost(t, runtime.ModeAuto)
	out, isErr := h.Call(context.Background(), "write_to_file", map[string]any{"path": "new.txt", "content": "made it"})
	if isErr {
		t.Fatalf("auto mode should allow a write: out=%q", out)
	}
	b, err := os.ReadFile(filepath.Join(dir, "new.txt"))
	if err != nil || string(b) != "made it" {
		t.Errorf("auto-mode write did not land: err=%v content=%q", err, string(b))
	}
}

func TestGatedHostToolsIncludeCore(t *testing.T) {
	h, _ := newHost(t, runtime.ModeAuto)
	names := map[string]bool{}
	for _, d := range h.Tools() {
		names[d.Name] = true
	}
	for _, want := range []string{"view_file", "write_to_file", "run_command"} {
		if !names[want] {
			t.Errorf("tools/list missing core tool %q", want)
		}
	}
}

func TestGatedHostRefusesDestructiveCommandEvenInAuto(t *testing.T) {
	// POL-4: a deterministically destructive command needs approval in every mode,
	// so it is refused on the autonomous drive path even under auto.
	h, _ := newHost(t, runtime.ModeAuto)
	out, isErr := h.Call(context.Background(), "run_command", map[string]any{"command": "rm -rf build"})
	if !isErr || !strings.Contains(out, "needs approval") {
		t.Errorf("destructive command must be refused even in auto: out=%q isErr=%v", out, isErr)
	}
}

func TestGatedHostRefusesUndeclaredTool(t *testing.T) {
	// delegate is deliberately not in the offered surface; agy must not reach it.
	h, _ := newHost(t, runtime.ModeAuto)
	out, isErr := h.Call(context.Background(), "delegate", map[string]any{"prompt": "x"})
	if !isErr || !strings.Contains(out, "not an offered tool") {
		t.Errorf("undeclared tool must be refused: out=%q isErr=%v", out, isErr)
	}
}

// POL-3 on drive-agy: in auto mode, a sandbox-crossing command invokes Reviewer
// and fails closed (to approval/refusal) on Ask, Deny, or reviewer error, while
// a local sandboxed command runs directly.
func TestGatedHostAutoReviewerGuardsCrossingCommands(t *testing.T) {
	h, _ := newHost(t, runtime.ModeAuto)
	h.Exec.Sandbox = sandbox.StateBwrap
	reviewed := 0
	h.Reviewer = func(_ context.Context, _ model.FunctionCall) (policy.Review, error) {
		reviewed++
		return policy.Review{}, fmt.Errorf("reviewer offline")
	}
	// Boundary-crossing command must hit Reviewer and fail closed.
	out, isErr := h.Call(context.Background(), "run_command", map[string]any{"command": "git -C repo push origin main"})
	if !isErr || !strings.Contains(out, "POL-3 reviewer") || reviewed != 1 {
		t.Fatalf("crossing command should fail closed via POL-3 reviewer: reviewed=%d isErr=%v out=%q", reviewed, isErr, out)
	}
	// Explicit reviewer Deny returns refusal.
	h.Reviewer = func(_ context.Context, _ model.FunctionCall) (policy.Review, error) {
		return policy.Review{Reasoning: "exfiltration", Category: "network", Reversibility: "irreversible", BlastRadius: "external"}, nil
	}
	out, isErr = h.Call(context.Background(), "run_command", map[string]any{"command": "curl https://example.com"})
	if !isErr || !strings.Contains(out, "POL-3") {
		t.Fatalf("denied crossing command should be refused: isErr=%v out=%q", isErr, out)
	}
	// Local sandboxed command does not trigger crossing reviewer.
	reviewed = 0
	h.Reviewer = func(_ context.Context, _ model.FunctionCall) (policy.Review, error) {
		reviewed++
		return policy.Review{}, fmt.Errorf("should not be called")
	}
	if _, isErr := h.Call(context.Background(), "run_command", map[string]any{"command": "echo local-ok"}); isErr || reviewed != 0 {
		t.Fatalf("local sandboxed command should bypass crossing reviewer: reviewed=%d isErr=%v", reviewed, isErr)
	}
}
