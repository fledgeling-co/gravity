package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/loop"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/model/modeltest"
	"github.com/fledgeling-co/gravity/internal/plan"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/session"
	"github.com/fledgeling-co/gravity/internal/tui"
)

func TestTuiConvoRewindRestoresAndTruncates(t *testing.T) {
	dir := t.TempDir()
	convo := newTuiConvo(dir)

	_, eh, turn := convo.begin() // turn 1
	p := filepath.Join(dir, "f.txt")
	_ = os.WriteFile(p, []byte("v0"), 0o644)
	eh.Record("f.txt", turn, []byte("v0"), true)
	_ = os.WriteFile(p, []byte("v1"), 0o644)
	eh.NoteWrite("f.txt", []byte("v1"))
	convo.commit([]model.Content{{Role: model.RoleUser, Parts: []model.Part{{Text: "hi"}}}})

	msg, err := convo.rewind()
	if err != nil {
		t.Fatalf("rewind: %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != "v0" {
		t.Fatalf("file not restored: %q (%s)", b, msg)
	}
	if len(convo.history) != 0 {
		t.Fatalf("conversation not truncated: %d turns left", len(convo.history))
	}
	if again, _ := convo.rewind(); again != "nothing to rewind" {
		t.Fatalf("a second rewind should be a no-op, got %q", again)
	}
}

func TestTuiConvoRewindDropsStaleSnapshots(t *testing.T) {
	dir := t.TempDir()
	convo := newTuiConvo(dir)
	fileB := filepath.Join(dir, "b.txt")
	fileC := filepath.Join(dir, "c.txt")
	_ = os.WriteFile(fileB, []byte("P"), 0o644)
	_ = os.WriteFile(fileC, []byte("M"), 0o644)

	// turn 1: a no-op turn to advance the counter
	convo.begin()
	convo.commit([]model.Content{{Role: model.RoleUser, Parts: []model.Part{{Text: "1"}}}})

	// turn 2: edit b.txt P->Q
	_, eh, t2 := convo.begin()
	eh.Record("b.txt", t2, []byte("P"), true)
	_ = os.WriteFile(fileB, []byte("Q"), 0o644)
	eh.NoteWrite("b.txt", []byte("Q"))
	convo.commit([]model.Content{{Role: model.RoleUser}, {Role: model.RoleUser}})

	// rewind turn 2 -> b.txt back to P (and its snapshot must be dropped)
	if _, err := convo.rewind(); err != nil {
		t.Fatalf("rewind 1: %v", err)
	}
	if b, _ := os.ReadFile(fileB); string(b) != "P" {
		t.Fatalf("b.txt not restored: %q", b)
	}

	// turn 2 reused: edit c.txt M->N (b.txt untouched this turn)
	_, eh2, t2b := convo.begin()
	eh2.Record("c.txt", t2b, []byte("M"), true)
	_ = os.WriteFile(fileC, []byte("N"), 0o644)
	eh2.NoteWrite("c.txt", []byte("N"))
	convo.commit([]model.Content{{Role: model.RoleUser}, {Role: model.RoleUser}})
	_ = os.WriteFile(fileB, []byte("B-current"), 0o644) // b.txt now owned by something else

	// rewind must restore only c.txt; the stale b.txt snapshot must not reappear
	if _, err := convo.rewind(); err != nil {
		t.Fatalf("rewind 2: %v (stale snapshot not dropped)", err)
	}
	if c, _ := os.ReadFile(fileC); string(c) != "M" {
		t.Fatalf("c.txt not restored: %q", c)
	}
	if b, _ := os.ReadFile(fileB); string(b) != "B-current" {
		t.Fatalf("a stale snapshot wrongly reverted b.txt: %q", b)
	}
}

// SESS-7: /clear resets history, marks, edit history/tracker, plan, closes the
// prior session cleanly, and opens a fresh session log.
func TestTuiConvoClearResetsStateAndReopensSession(t *testing.T) {
	dir := t.TempDir()
	sessRoot := t.TempDir()
	convo := newTuiConvo(dir)
	t.Cleanup(convo.closeSession)

	s1, err := session.Create(sessRoot, "sess-before-clear")
	if err != nil {
		t.Fatal(err)
	}
	convo.setSession(s1)

	// Populate history, marks, edit history, tracker, plan, and resume state.
	l, err := runtime.AssembleLoop(dir, nil, "S", "m", loop.Budget{})
	if err != nil {
		t.Fatal(err)
	}
	convo.shareTracker(l)
	p := filepath.Join(dir, "a.txt")
	_ = os.WriteFile(p, []byte("hello"), 0o644)
	if _, err := l.Exec.Edit.Read("a.txt"); err != nil {
		t.Fatal(err)
	}
	if !convo.tracker.WasRead("a.txt") {
		t.Fatal("expected tracker to record a.txt before clear")
	}
	if err := l.Exec.Plan.Replace([]plan.Item{{ID: "1", Text: "old task", Status: plan.InProgress}}); err != nil {
		t.Fatalf("Plan.Replace: %v", err)
	}
	_, eh, turn := convo.begin()
	eh.Record("a.txt", turn, []byte("hello"), true)
	convo.commit([]model.Content{
		{Role: model.RoleUser, Parts: []model.Part{{Text: "remember banana"}}},
		{Role: model.RoleModel, Parts: []model.Part{{Text: "noted"}}},
	})
	convo.resumeID = "stale-resume"
	convo.resumeTurns = 4

	if err := convo.clear(); err != nil {
		t.Fatalf("convo.clear(): %v", err)
	}
	if len(convo.history) != 0 {
		t.Fatalf("history not cleared: %d items remain", len(convo.history))
	}
	if len(convo.marks) != 0 || convo.turn != 0 {
		t.Fatalf("marks=%v turn=%d, want empty marks and turn 0", convo.marks, convo.turn)
	}
	if convo.tracker.WasRead("a.txt") {
		t.Fatal("edit tracker still remembers files read before /clear")
	}
	if pl := convo.planLines(); pl != "" {
		t.Fatalf("plan not cleared: %q", pl)
	}
	if convo.resumeID != "" || convo.resumeTurns != 0 {
		t.Fatalf("resume state not cleared: id=%q turns=%d", convo.resumeID, convo.resumeTurns)
	}
	if msg, err := convo.rewind(); err != nil || msg != "nothing to rewind" {
		t.Fatalf("rewind after clear = (%q, %v), want nothing to rewind", msg, err)
	}

	// Prior session lock was released (re-opening writable succeeds) and a brand
	// new session is now active in the same session root.
	reopened, err := session.Open(sessRoot, "sess-before-clear")
	if err != nil {
		t.Fatalf("reopen prior session: %v", err)
	}
	defer reopened.Close()
	if reopened.ReadOnly {
		t.Fatal("prior session is still locked after /clear")
	}
	s2, s2ID := convo.activeSession()
	if s2 == nil || s2ID == "" || s2ID == "sess-before-clear" {
		t.Fatalf("fresh session not opened after /clear: sess=%v id=%q", s2, s2ID)
	}
	if filepath.Dir(s2.Dir) != sessRoot {
		t.Fatalf("fresh session created outside root %q: %q", sessRoot, s2.Dir)
	}
}

// SESS-7: the next prompt sent through tuiRunner after /clear receives empty
// prior conversation history and records into the new session.
func TestTuiConvoClearNextPromptGetsEmptyHistory(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cwd := t.TempDir()
	convo := newTuiConvo(cwd)
	t.Cleanup(convo.closeSession)

	scripted := &modeltest.Scripted{
		Turns: []modeltest.Turn{
			modeltest.Text("stored banana"),
			modeltest.Text("it was banana"),
			modeltest.Text("fresh reply"),
		},
	}
	newTransport := func(string, bool) (model.Transport, error) { return scripted, nil }
	settings := tuiSettings{
		mode:  func() string { return "plan" },
		model: func() string { return "gemini-test" },
		think: func() string { return "" },
	}
	runner := tuiRunner(cwd, newTransport, nil, nil, settings, convo)

	drain := func(prompt string) {
		t.Helper()
		ch := runner(context.Background(), prompt)
		for range ch {
		}
	}

	_, firstSessID := convo.activeSession()
	drain("remember secret word banana")
	drain("what was the word?")
	if len(scripted.Seen) < 2 {
		t.Fatalf("expected at least 2 model calls before clear, got %d", len(scripted.Seen))
	}
	// Second turn before /clear should carry prior conversation history.
	if len(scripted.Seen[1].Contents) < 3 {
		t.Fatalf("second turn before clear had %d contents, want >= 3", len(scripted.Seen[1].Contents))
	}

	if err := convo.clear(); err != nil {
		t.Fatalf("convo.clear(): %v", err)
	}
	_, secondSessID := convo.activeSession()
	if secondSessID == "" || secondSessID == firstSessID {
		t.Fatalf("expected new session id after clear: before=%q after=%q", firstSessID, secondSessID)
	}

	callsBefore := len(scripted.Seen)
	drain("fresh start after clear")
	if len(scripted.Seen) <= callsBefore {
		t.Fatal("model was not called after /clear")
	}
	req := scripted.Seen[callsBefore]
	if len(req.Contents) != 1 {
		t.Fatalf("next prompt after /clear received %d history entries, want 1 (empty prior history)", len(req.Contents))
	}
	var joined strings.Builder
	for _, c := range req.Contents {
		for _, p := range c.Parts {
			joined.WriteString(p.Text)
		}
	}
	if strings.Contains(joined.String(), "banana") {
		t.Fatalf("prior history leaked after /clear: %q", joined.String())
	}
	if !strings.Contains(joined.String(), "fresh start after clear") {
		t.Fatalf("fresh prompt missing from request: %q", joined.String())
	}
}

// blockingCancelTransport emits one chunk then blocks until ctx is canceled,
// exercising the cancel-delivery race between l.Run returning context.Canceled
// and tuiRunner writing the terminal EvErr to the TUI channel.
type blockingCancelTransport struct{}

func (blockingCancelTransport) Stream(ctx context.Context, _ model.Request) (<-chan model.StreamEvent, error) {
	ch := make(chan model.StreamEvent, 2)
	go func() {
		defer close(ch)
		ch <- model.StreamEvent{Parts: []model.Part{{Text: "partial"}}}
		<-ctx.Done()
		ch <- model.StreamEvent{Err: ctx.Err()}
	}()
	return ch, nil
}

// Regression test: cancelling a running turn via Esc/Ctrl+C must deliver the
// terminal EvErr on every single iteration (never dropped by select vs rctx.Done).
func TestTuiRunnerCancelAlwaysDeliversTerminalErr(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cwd := t.TempDir()
	convo := newTuiConvo(cwd)
	t.Cleanup(convo.closeSession)

	newTransport := func(string, bool) (model.Transport, error) { return blockingCancelTransport{}, nil }
	settings := tuiSettings{
		mode:  func() string { return "plan" },
		model: func() string { return "gemini-test" },
		think: func() string { return "" },
	}
	runner := tuiRunner(cwd, newTransport, nil, nil, settings, convo)

	const iters = 50
	for i := 0; i < iters; i++ {
		rctx, cancel := context.WithCancel(context.Background())
		ch := runner(rctx, "write a long essay")

		gotText := false
		gotErr := false
		for ev := range ch {
			switch e := ev.(type) {
			case tui.EvText:
				if !gotText {
					gotText = true
					cancel()
				}
			case tui.EvErr:
				if errors.Is(e.Err, context.Canceled) || strings.Contains(e.Err.Error(), "context canceled") {
					gotErr = true
				}
			}
		}
		cancel()
		if !gotErr {
			t.Fatalf("iteration %d/%d: channel closed after cancel without delivering terminal EvErr", i+1, iters)
		}
	}
}
