package runtime

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/loop"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/model/modeltest"
)

func TestPromptQueueFIFOEditCancelClear(t *testing.T) {
	q := NewPromptQueue()
	if _, err := q.Enqueue("   "); err == nil {
		t.Fatal("Enqueue accepted blank prompt")
	}
	id1, err := q.Enqueue("first task")
	if err != nil {
		t.Fatal(err)
	}
	id2, err := q.Enqueue("second task")
	if err != nil {
		t.Fatal(err)
	}
	id3, err := q.Enqueue("third task")
	if err != nil {
		t.Fatal(err)
	}
	if q.Len() != 3 {
		t.Fatalf("Len = %d, want 3", q.Len())
	}
	if err := q.Edit(id2, "second task revised"); err != nil {
		t.Fatalf("Edit: %v", err)
	}
	if err := q.Edit(id2, "   "); err == nil {
		t.Fatal("Edit accepted blank text")
	}
	if err := q.Edit(999, "missing"); err == nil {
		t.Fatal("Edit accepted unknown ID")
	}
	if !q.Cancel(id2) || q.Cancel(id2) {
		t.Fatal("Cancel should return true once then false")
	}
	if last, ok := q.CancelLast(); !ok || last.ID != id3 {
		t.Fatalf("CancelLast = (%+v, %v), want id %d", last, ok, id3)
	}
	if head, ok := q.Peek(); !ok || head.ID != id1 || head.Text != "first task" {
		t.Fatalf("Peek = (%+v, %v), want id %d", head, ok, id1)
	}
	popped, ok := q.Pop()
	if !ok || popped.ID != id1 || q.Len() != 0 {
		t.Fatalf("Pop = (%+v, %v), len=%d", popped, ok, q.Len())
	}
	if _, ok := q.Pop(); ok {
		t.Fatal("Pop on empty queue returned ok=true")
	}
	_, _ = q.Enqueue("a")
	_, _ = q.Enqueue("b")
	if removed := q.Clear(); removed != 2 || q.Len() != 0 {
		t.Fatalf("Clear removed %d, len=%d", removed, q.Len())
	}
}

func TestPromptQueueConcurrentRaceSafety(t *testing.T) {
	q := NewPromptQueue()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				id, _ := q.Enqueue("item")
				_ = q.List()
				_ = q.Edit(id, "edited")
				_, _ = q.Pop()
			}
		}()
	}
	wg.Wait()
}

func TestSteerControllerValidationAndDrain(t *testing.T) {
	s := NewSteerController()
	if err := s.Steer("redirect"); err == nil {
		t.Fatal("Steer should fail when no turn is active")
	}
	s.SetActive(true)
	if err := s.Steer("   "); err == nil {
		t.Fatal("Steer should reject blank message")
	}
	if err := s.Steer("focus on auth.go"); err != nil {
		t.Fatalf("Steer 1: %v", err)
	}
	if err := s.Steer("add unit tests"); err != nil {
		t.Fatalf("Steer 2: %v", err)
	}
	if s.Pending() != 2 {
		t.Fatalf("Pending = %d, want 2", s.Pending())
	}
	got := s.Drain()
	if len(got) != 2 || got[0] != "focus on auth.go" || got[1] != "add unit tests" {
		t.Fatalf("Drain = %v", got)
	}
	if s.Pending() != 0 || s.Drain() != nil {
		t.Fatal("Drain should empty pending buffer")
	}
}

func TestValidateToolPairingAndInjectSteering(t *testing.T) {
	paired := []model.Content{
		{Role: model.RoleUser, Parts: []model.Part{{Text: "inspect repo"}}},
		{Role: model.RoleModel, Parts: []model.Part{
			{FunctionCall: &model.FunctionCall{ID: "c1", Name: "view_file"}, ThoughtSignature: "sig-1"},
			{FunctionCall: &model.FunctionCall{ID: "c2", Name: "list_dir"}},
		}},
		{Role: model.RoleUser, Parts: []model.Part{
			{FunctionResponse: &model.FunctionResponse{ID: "c1", Name: "view_file", Response: map[string]any{"output": "ok"}}},
			{FunctionResponse: &model.FunctionResponse{ID: "c2", Name: "list_dir", Response: map[string]any{"output": "a.go"}}},
		}},
	}
	if err := ValidateToolPairing(paired); err != nil {
		t.Fatalf("valid paired history rejected: %v", err)
	}

	steered, err := InjectSteering(paired, []string{"skip tests for now"})
	if err != nil {
		t.Fatalf("InjectSteering: %v", err)
	}
	// Original slice must not be mutated.
	if len(paired[2].Parts) != 2 {
		t.Fatalf("original slice mutated: len=%d", len(paired[2].Parts))
	}
	// Steering text must sit strictly AFTER all FunctionResponse parts.
	lastParts := steered[2].Parts
	if len(lastParts) != 3 || !lastParts[0].IsResult() || !lastParts[1].IsResult() || !strings.Contains(lastParts[2].Text, "<user_steering>") {
		t.Fatalf("unexpected steered parts: %+v", lastParts)
	}
	if err := ValidateToolPairing(steered); err != nil {
		t.Fatalf("steered history broke pairing: %v", err)
	}

	// Trailing model turn must be rejected (cannot split call/response or prefill).
	trailingModel := paired[:2]
	if _, err := InjectSteering(trailingModel, []string{"hi"}); err == nil {
		t.Fatal("InjectSteering accepted unanswered model tool call")
	}
	// Interleaved text before FunctionResponse must be rejected.
	interleaved := []model.Content{
		{Role: model.RoleUser, Parts: []model.Part{{Text: "go"}}},
		{Role: model.RoleModel, Parts: []model.Part{{FunctionCall: &model.FunctionCall{Name: "view_file"}}}},
		{Role: model.RoleUser, Parts: []model.Part{
			{Text: "injected too early"},
			{FunctionResponse: &model.FunctionResponse{Name: "view_file"}},
		}},
	}
	err = ValidateToolPairing(interleaved)
	var ge *errs.Error
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonToolCallsInterleaved {
		t.Fatalf("expected TOOL_CALLS_INTERLEAVED, got %v", err)
	}
}

// TUI-25: steering submitted during tool execution injects cleanly right after
// the tool batch finishes, preserves MODEL-2 pairing and CTX-1 prefix stability
// across later steps, and persists into l.History.
func TestRunWithSteerInjectsAfterToolBatchAndPreservesPairing(t *testing.T) {
	dir := t.TempDir()
	scripted := &modeltest.Scripted{
		Turns: []modeltest.Turn{
			modeltest.Call("list_dir", map[string]any{"path": "."}),
			modeltest.Call("list_dir", map[string]any{"path": "."}),
			modeltest.Text("Steered cleanly."),
		},
	}
	l, err := AssembleLoop(dir, scripted, "IMMUTABLE SYSTEM", "gemini-test", loop.Budget{MaxTurns: 10})
	if err != nil {
		t.Fatal(err)
	}
	l.Mode = ModePlan
	steer := NewSteerController()
	steeredOnce := false
	l.OnToolStart = func(c model.FunctionCall) {
		if !steeredOnce {
			steeredOnce = true
			if err := steer.Steer("focus strictly on auth package"); err != nil {
				t.Errorf("mid-tool Steer failed: %v", err)
			}
		}
	}

	res, err := RunWithSteer(context.Background(), l, "explore the repo", steer)
	if err != nil {
		t.Fatalf("RunWithSteer: %v", err)
	}
	if res.Text != "Steered cleanly." {
		t.Fatalf("res.Text = %q, want Steered cleanly.", res.Text)
	}
	if len(scripted.Seen) != 3 {
		t.Fatalf("expected 3 model calls, got %d", len(scripted.Seen))
	}

	// System instruction must remain byte-identical across every step (CTX-1).
	for i, req := range scripted.Seen {
		if req.System != "IMMUTABLE SYSTEM" {
			t.Fatalf("step %d mutated system prompt: %q", i, req.System)
		}
		if err := ValidateToolPairing(req.Contents); err != nil {
			t.Fatalf("step %d broke MODEL-2 pairing: %v", i, err)
		}
	}

	// Step 2 (index 1) must carry the steering message right after turn 1's FunctionResponse.
	step2Last := scripted.Seen[1].Contents[len(scripted.Seen[1].Contents)-1]
	if len(step2Last.Parts) < 2 || !step2Last.Parts[0].IsResult() || !strings.Contains(step2Last.Parts[len(step2Last.Parts)-1].Text, "focus strictly on auth package") {
		t.Fatalf("step 2 missing post-tool steering: %+v", step2Last.Parts)
	}

	// Step 3 (index 2) must replay the exact same injected steering at index 2 for prefix stability.
	step3Turn2 := scripted.Seen[2].Contents[2]
	if len(step3Turn2.Parts) != len(step2Last.Parts) || !strings.Contains(step3Turn2.Parts[len(step3Turn2.Parts)-1].Text, "focus strictly on auth package") {
		t.Fatalf("step 3 did not preserve prior steered turn prefix: %+v", step3Turn2.Parts)
	}

	// Persisted l.History must include the steering message and pass pairing validation.
	if err := ValidateToolPairing(l.History); err != nil {
		t.Fatalf("final history broke pairing: %v", err)
	}
	foundInHistory := false
	for _, c := range l.History {
		for _, p := range c.Parts {
			if strings.Contains(p.Text, "focus strictly on auth package") {
				foundInHistory = true
			}
		}
	}
	if !foundInHistory {
		t.Fatal("steering message missing from persisted l.History")
	}
}

// TUI-25: steering submitted during a text-only turn triggers an immediate
// continuation step on the same loop before RunWithSteer returns.
func TestRunWithSteerContinuesAfterTextOnlyTurn(t *testing.T) {
	dir := t.TempDir()
	scripted := &modeltest.Scripted{
		Turns: []modeltest.Turn{
			modeltest.Text("initial answer"),
			modeltest.Text("updated per steering"),
		},
	}
	l, err := AssembleLoop(dir, scripted, "SYS", "gemini-test", loop.Budget{MaxTurns: 10})
	if err != nil {
		t.Fatal(err)
	}
	steer := NewSteerController()
	steered := false
	l.OnText = func(string) {
		if !steered {
			steered = true
			if err := steer.Steer("also mention error handling"); err != nil {
				t.Errorf("OnText Steer: %v", err)
			}
		}
	}

	res, err := RunWithSteer(context.Background(), l, "explain login", steer)
	if err != nil {
		t.Fatalf("RunWithSteer: %v", err)
	}
	if res.Text != "updated per steering" {
		t.Fatalf("res.Text = %q, want updated per steering", res.Text)
	}
	if len(scripted.Seen) != 2 {
		t.Fatalf("expected 2 model calls, got %d", len(scripted.Seen))
	}
	if steer.Active() {
		t.Fatal("steer controller still marked active after RunWithSteer returned")
	}
}

// Regression: a steering message queued on a turn that is then canceled or
// errors must NOT leak into the next unrelated turn on the shared controller.
func TestRunWithSteerCanceledTurnDoesNotLeakPendingSteer(t *testing.T) {
	dir := t.TempDir()
	steer := NewSteerController()

	// Turn 1: cancel mid-turn after queuing a steer.
	rctx, cancel := context.WithCancel(context.Background())
	tr1 := &modeltest.Scripted{
		Turns: []modeltest.Turn{{Err: context.Canceled}},
	}
	l1, err := AssembleLoop(dir, tr1, "SYS", "gemini-test", loop.Budget{MaxTurns: 4})
	if err != nil {
		t.Fatal(err)
	}
	l1.OnTurnStart = func(int) {
		_ = steer.Steer("stale steer from canceled turn")
		cancel()
	}
	_, _ = RunWithSteer(rctx, l1, "first canceled prompt", steer)
	if steer.Active() || steer.Pending() != 0 {
		t.Fatalf("after canceled turn: active=%v pending=%d, want false/0", steer.Active(), steer.Pending())
	}

	// Turn 2: fresh unrelated turn must NOT see the stale steering message.
	tr2 := &modeltest.Scripted{Turns: []modeltest.Turn{modeltest.Text("clean second reply")}}
	l2, err := AssembleLoop(dir, tr2, "SYS", "gemini-test", loop.Budget{MaxTurns: 4})
	if err != nil {
		t.Fatal(err)
	}
	res, err := RunWithSteer(context.Background(), l2, "fresh unrelated prompt", steer)
	if err != nil || res.Text != "clean second reply" {
		t.Fatalf("second turn: res=%+v err=%v", res, err)
	}
	for _, c := range tr2.Seen[0].Contents {
		for _, p := range c.Parts {
			if strings.Contains(p.Text, "stale steer") {
				t.Fatalf("stale steering message leaked into turn 2: %q", p.Text)
			}
		}
	}

	// DrainOrDeactivate atomically deactivates when empty.
	steer.SetActive(true)
	if err := steer.Steer("one"); err != nil {
		t.Fatal(err)
	}
	if got := steer.DrainOrDeactivate(); len(got) != 1 || !steer.Active() {
		t.Fatalf("DrainOrDeactivate(non-empty) = (%v, active=%v)", got, steer.Active())
	}
	if got := steer.DrainOrDeactivate(); len(got) != 0 || steer.Active() {
		t.Fatalf("DrainOrDeactivate(empty) = (%v, active=%v), want empty & inactive", got, steer.Active())
	}
	if err := steer.Steer("too late"); err == nil {
		t.Fatal("Steer succeeded after DrainOrDeactivate deactivated controller")
	}
}

// SteeringTransport drops stale pre-compaction indices when req.Contents shrinks.
func TestSteeringTransportDropsIndicesOnCompactionShrink(t *testing.T) {
	base := &modeltest.Scripted{Turns: []modeltest.Turn{modeltest.Text("a"), modeltest.Text("b")}}
	steer := NewSteerController()
	steer.SetActive(true)
	_ = steer.Steer("old steer at index 2")

	st := &SteeringTransport{Base: base, Steer: steer}
	req1 := model.Request{
		Model: "m",
		Contents: []model.Content{
			{Role: model.RoleUser, Parts: []model.Part{{Text: "u0"}}},
			{Role: model.RoleModel, Parts: []model.Part{{Text: "m1"}}},
			{Role: model.RoleUser, Parts: []model.Part{{Text: "u2"}}},
		},
	}
	ch1, err := st.Stream(context.Background(), req1)
	if err != nil {
		t.Fatal(err)
	}
	for range ch1 {
	}

	// Simulate compaction shrinking Contents from 3 turns down to 2 turns (different turn at index 2 absent, index 0..1 compacted).
	req2 := model.Request{
		Model: "m",
		Contents: []model.Content{
			{Role: model.RoleUser, Parts: []model.Part{{Text: "compacted summary"}}},
		},
	}
	ch2, err := st.Stream(context.Background(), req2)
	if err != nil {
		t.Fatal(err)
	}
	for range ch2 {
	}
	if len(base.Seen) != 2 {
		t.Fatalf("expected 2 base calls, got %d", len(base.Seen))
	}
	for _, p := range base.Seen[1].Contents[0].Parts {
		if strings.Contains(p.Text, "old steer") {
			t.Fatalf("stale pre-compaction steer replayed onto compacted turn: %q", p.Text)
		}
	}
}
