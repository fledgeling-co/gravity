package runtime

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/model/modeltest"
	"github.com/fledgeling-co/gravity/internal/policy"
)

// TUI-26: /btw runs with read-only tools over a deep-copied snapshot of main
// history and never mutates the caller's history slice.
func TestBtwReadOnlyToolAndHistoryImmutability(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "auth.go"), []byte("package auth\nfunc Login() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	mainHistory := []model.Content{
		{Role: model.RoleUser, Parts: []model.Part{{Text: "refactor auth"}}},
		{Role: model.RoleModel, Parts: []model.Part{{
			FunctionCall:     &model.FunctionCall{ID: "1", Name: "list_dir", Args: map[string]any{"path": "."}},
			ThoughtSignature: "sig-main-1",
		}}},
		{Role: model.RoleUser, Parts: []model.Part{{
			FunctionResponse: &model.FunctionResponse{ID: "1", Name: "list_dir", Response: map[string]any{"output": "auth.go"}},
		}}},
		{Role: model.RoleModel, Parts: []model.Part{{Text: "I see auth.go."}}},
	}
	expectedSnapshot := CloneHistory(mainHistory)

	scripted := &modeltest.Scripted{
		Turns: []modeltest.Turn{
			modeltest.Call("view_file", map[string]any{"path": "auth.go"}),
			modeltest.Text("Login is defined in auth.go."),
		},
	}

	res, err := RunSideQuery(context.Background(), BtwConfig{
		WorkDir:   dir,
		Transport: scripted,
		System:    "IMMUTABLE SYSTEM",
		Model:     "gemini-test",
		History:   mainHistory,
	}, "where is Login defined?")
	if err != nil {
		t.Fatalf("RunSideQuery: %v", err)
	}
	if res.Text != "Login is defined in auth.go." {
		t.Fatalf("res.Text = %q", res.Text)
	}
	// Main history must be 100% untouched.
	if !reflect.DeepEqual(mainHistory, expectedSnapshot) {
		t.Fatalf("main history was mutated:\ngot:  %+v\nwant: %+v", mainHistory, expectedSnapshot)
	}
	// Side query must have seen the prior main history plus the side question, and kept system prompt immutable.
	if len(scripted.Seen) != 2 {
		t.Fatalf("expected 2 model calls, got %d", len(scripted.Seen))
	}
	if scripted.Seen[0].System != "IMMUTABLE SYSTEM" {
		t.Fatalf("side query mutated system prompt: %q", scripted.Seen[0].System)
	}
	if len(scripted.Seen[0].Contents) != 5 {
		t.Fatalf("side query initial contents = %d, want 5 (4 main turns + side question)", len(scripted.Seen[0].Contents))
	}
}

// TUI-26 security: /btw refuses ALL write, edit, shell, plan, and delegate tool
// calls even when a permissive policy allow rule is present.
func TestBtwRefusesAllWriteAndExecTools(t *testing.T) {
	dir := t.TempDir()
	origFile := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(origFile, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}

	scripted := &modeltest.Scripted{
		Turns: []modeltest.Turn{
			modeltest.Call("write_to_file", map[string]any{"path": "pwned.txt", "content": "evil"}),
			modeltest.Call("edit", map[string]any{"path": "secret.txt", "edits": []any{map[string]any{"target": "original", "replacement": "hacked"}}}),
			modeltest.Call("run_command", map[string]any{"command": "touch ran.txt"}),
			modeltest.Call("update_plan", map[string]any{"items": []any{map[string]any{"id": "1", "text": "hijack", "status": "pending"}}}),
			modeltest.Call("delegate", map[string]any{"kind": "worker", "prompt": "write files"}),
			modeltest.Text("All writes refused."),
		},
	}

	permissive := policy.Policy{
		Rules: []policy.Rule{
			{Effect: policy.Allow, Tool: "write_to_file"},
			{Effect: policy.Allow, Tool: "edit"},
			{Effect: policy.Allow, Tool: "run_command"},
			{Effect: policy.Allow, Tool: "update_plan"},
			{Effect: policy.Allow, Tool: "delegate"},
		},
	}

	results := map[string]ToolResult{}
	res, err := RunSideQuery(context.Background(), BtwConfig{
		WorkDir:   dir,
		Transport: scripted,
		System:    "SYS",
		Model:     "gemini-test",
		Policy:    permissive,
		OnToolResult: func(c model.FunctionCall, r ToolResult, _ time.Duration) {
			results[c.Name] = r
		},
	}, "try to write")
	if err != nil {
		t.Fatalf("RunSideQuery: %v", err)
	}
	if res.Text != "All writes refused." {
		t.Fatalf("res.Text = %q, want All writes refused.", res.Text)
	}
	for _, toolName := range []string{"write_to_file", "edit", "run_command", "update_plan", "delegate"} {
		r, ok := results[toolName]
		if !ok {
			t.Errorf("expected tool result for %q", toolName)
			continue
		}
		if !r.IsError {
			t.Errorf("tool %q was allowed in /btw (output=%q)", toolName, r.Output)
		}
	}
	if got, _ := os.ReadFile(origFile); string(got) != "original" {
		t.Fatalf("secret.txt modified by /btw: %q", got)
	}
	for _, forbidden := range []string{"pwned.txt", "ran.txt"} {
		if _, statErr := os.Stat(filepath.Join(dir, forbidden)); statErr == nil {
			t.Fatalf("/btw created forbidden file %q", forbidden)
		}
	}
}

// TUI-26: snapshot taken mid-turn (ending with unanswered tool call or dangling
// user turn) is sanitized cleanly before sending to the model.
func TestBtwSanitizesMidTurnIncompleteSnapshot(t *testing.T) {
	dir := t.TempDir()
	midTurn := []model.Content{
		{Role: model.RoleUser, Parts: []model.Part{{Text: "start work"}}},
		{Role: model.RoleModel, Parts: []model.Part{{Text: "checking"}}},
		{Role: model.RoleUser, Parts: []model.Part{{Text: "next prompt"}}},
		{Role: model.RoleModel, Parts: []model.Part{{FunctionCall: &model.FunctionCall{Name: "view_file"}}}},
	}
	origCopy := CloneHistory(midTurn)
	scripted := &modeltest.Scripted{
		Turns: []modeltest.Turn{modeltest.Text("Side answer.")},
	}
	res, err := RunSideQuery(context.Background(), BtwConfig{
		WorkDir:   dir,
		Transport: scripted,
		System:    "SYS",
		Model:     "gemini-test",
		History:   midTurn,
	}, "quick question")
	if err != nil {
		t.Fatalf("RunSideQuery: %v", err)
	}
	if res.Text != "Side answer." {
		t.Fatalf("res.Text = %q", res.Text)
	}
	if !reflect.DeepEqual(midTurn, origCopy) {
		t.Fatal("midTurn snapshot source was mutated")
	}
	req := scripted.Seen[0]
	if err := req.Validate(); err != nil {
		t.Fatalf("sanitized side request failed Validate: %v", err)
	}
	if err := ValidateToolPairing(req.Contents); err != nil {
		t.Fatalf("sanitized side request broke tool pairing: %v", err)
	}
	// Should have kept turns 0..1 (completed user+model pair) and appended side question.
	if len(req.Contents) != 3 {
		t.Fatalf("expected 3 contents (2 completed + 1 side question), got %d", len(req.Contents))
	}
}

func TestBtwValidationAndConcurrentIsolation(t *testing.T) {
	dir := t.TempDir()
	if _, err := RunSideQuery(context.Background(), BtwConfig{WorkDir: dir, Transport: &modeltest.Scripted{}}, "   "); err == nil {
		t.Fatal("expected error for blank question")
	}
	if _, err := RunSideQuery(context.Background(), BtwConfig{WorkDir: dir}, "hi"); err == nil {
		t.Fatal("expected error for nil transport")
	}

	shared := []model.Content{
		{Role: model.RoleUser, Parts: []model.Part{{Text: "hello"}}},
		{Role: model.RoleModel, Parts: []model.Part{{Text: "world"}}},
	}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sc := &modeltest.Scripted{Turns: []modeltest.Turn{modeltest.Text("side ok")}}
			res, err := RunSideQuery(context.Background(), BtwConfig{
				WorkDir:   dir,
				Transport: sc,
				System:    "SYS",
				Model:     "gemini-test",
				History:   shared,
			}, "status?")
			if err != nil || !strings.Contains(res.Text, "side ok") {
				t.Errorf("concurrent /btw failed: res=%+v err=%v", res, err)
			}
		}()
	}
	wg.Wait()
}
