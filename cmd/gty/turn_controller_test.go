package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/model/modeltest"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/tui"
)

// blockingStepTransport holds step 1 until release is closed so tests can
// execute concurrent /btw side queries or mid-turn Steer calls deterministically.
type blockingStepTransport struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
	mu      sync.Mutex
	seen    []model.Request
	turns   []modeltest.Turn
}

func (b *blockingStepTransport) Stream(ctx context.Context, r model.Request) (<-chan model.StreamEvent, error) {
	b.mu.Lock()
	idx := len(b.seen)
	b.seen = append(b.seen, r)
	var turn modeltest.Turn
	if idx < len(b.turns) {
		turn = b.turns[idx]
	} else {
		turn = modeltest.Text("done")
	}
	b.mu.Unlock()

	ch := make(chan model.StreamEvent, 2)
	go func() {
		defer close(ch)
		if idx == 0 {
			b.once.Do(func() { close(b.started) })
			select {
			case <-b.release:
			case <-ctx.Done():
				ch <- model.StreamEvent{Err: ctx.Err()}
				return
			}
		}
		ch <- model.StreamEvent{Parts: turn.Parts, Usage: turn.Usage, FinishReason: turn.FinishReason}
	}()
	return ch, nil
}

// TUI-25 & TUI-26: TurnController supports mid-turn Steer preserving MODEL-2
// pairing, FIFO prompt queueing, and non-blocking isolated /btw side queries
// that refuse writes and never mutate main convo.history.
func TestTUITurnControllerSteerQueueAndBtw(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cwd := t.TempDir()
	if err := os.WriteFile(filepath.Join(cwd, "README.md"), []byte("# Gravity\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	convo := newTuiConvo(cwd)
	t.Cleanup(convo.closeSession)
	// Seed an initial exchange in main history.
	convo.commit([]model.Content{
		{Role: model.RoleUser, Parts: []model.Part{{Text: "initial task"}}},
		{Role: model.RoleModel, Parts: []model.Part{{Text: "initial reply"}}},
	})

	mainTr := &blockingStepTransport{
		started: make(chan struct{}),
		release: make(chan struct{}),
		turns: []modeltest.Turn{
			modeltest.Call("list_dir", map[string]any{"path": "."}),
			modeltest.Text("steered main reply"),
		},
	}
	sideTr := &modeltest.Scripted{
		Turns: []modeltest.Turn{
			modeltest.Call("write_to_file", map[string]any{"path": "bad.txt", "content": "nope"}),
			modeltest.Call("view_file", map[string]any{"path": "README.md"}),
			modeltest.Text("README says Gravity."),
		},
	}

	var trMu sync.Mutex
	trCalls := 0
	newTransport := func(_ string, allowExternal bool) (model.Transport, error) {
		trMu.Lock()
		defer trMu.Unlock()
		trCalls++
		// First call is main Start (allowExternal depends on mode); side query passes allowExternal=false.
		if trCalls == 1 {
			return mainTr, nil
		}
		return sideTr, nil
	}
	set := tuiSettings{
		mode:  func() string { return "auto" },
		model: func() string { return "gemini-test" },
		think: func() string { return "" },
	}

	tc := newTUITurnController(cwd, newTransport, nil, nil, set, convo)
	if _, err := tc.Queue().Enqueue("follow-up task"); err != nil {
		t.Fatalf("Queue.Enqueue: %v", err)
	}

	// Start main turn; it blocks on step 1 until release is closed.
	mainCh := tc.Start(context.Background(), "inspect project")
	<-mainTr.started

	// Queue a mid-turn steer while main turn is running.
	if err := tc.Steer("focus on README"); err != nil {
		t.Fatalf("Steer while running: %v", err)
	}

	// Run non-blocking /btw side query while main turn is STILL blocked!
	histBeforeSide := snapshotConvoHistory(convo)
	sideCh := tc.RunSideQuery(context.Background(), "what is in README.md?")
	var sideDone tui.EvDone
	sawWriteErr := false
	for ev := range sideCh {
		switch e := ev.(type) {
		case tui.EvTool:
			if e.Name == "write_to_file" && e.IsError {
				sawWriteErr = true
			}
		case tui.EvDone:
			sideDone = e
		case tui.EvErr:
			t.Fatalf("unexpected side EvErr: %v", e.Err)
		}
	}
	if !sawWriteErr {
		t.Fatal("/btw did not report write_to_file refusal")
	}
	if _, err := os.Stat(filepath.Join(cwd, "bad.txt")); err == nil {
		t.Fatal("/btw wrote bad.txt to workspace")
	}
	if sideDone.Text != "README says Gravity." {
		t.Fatalf("sideDone.Text = %q", sideDone.Text)
	}
	// Main history must still be unchanged by /btw!
	if !reflect.DeepEqual(snapshotConvoHistory(convo), histBeforeSide) {
		t.Fatal("/btw mutated main convo.history")
	}

	// Now unblock main turn and drain to completion.
	close(mainTr.release)
	var mainDone tui.EvDone
	for ev := range mainCh {
		switch e := ev.(type) {
		case tui.EvDone:
			mainDone = e
		case tui.EvErr:
			t.Fatalf("unexpected main EvErr: %v", e.Err)
		}
	}
	if mainDone.Text != "steered main reply" {
		t.Fatalf("mainDone.Text = %q", mainDone.Text)
	}
	finalHist := snapshotConvoHistory(convo)
	if err := runtime.ValidateToolPairing(finalHist); err != nil {
		t.Fatalf("final history broke MODEL-2 pairing: %v", err)
	}
	foundSteer := false
	for _, c := range finalHist {
		for _, p := range c.Parts {
			if strings.Contains(p.Text, "focus on README") {
				foundSteer = true
			}
		}
	}
	if !foundSteer {
		t.Fatal("mid-turn steer missing from committed main history")
	}
	// Queued follow-up remains ready for FIFO Pop on turn completion.
	next, ok := tc.Queue().Pop()
	if !ok || next.Text != "follow-up task" {
		t.Fatalf("Queue.Pop = (%+v, %v), want follow-up task", next, ok)
	}
}

// Race regression (carrying forward Wave 0 cancel fix): cancelling a turn on
// tuiTurnController.Start must deliver terminal EvErr 50/50 times with zero drops.
func TestTUITurnControllerCancelAlwaysDeliversTerminalErr(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	cwd := t.TempDir()
	convo := newTuiConvo(cwd)
	t.Cleanup(convo.closeSession)

	newTransport := func(string, bool) (model.Transport, error) { return blockingCancelTransport{}, nil }
	set := tuiSettings{
		mode:  func() string { return "plan" },
		model: func() string { return "gemini-test" },
		think: func() string { return "" },
	}
	tc := newTUITurnController(cwd, newTransport, nil, nil, set, convo)

	const iters = 50
	for i := 0; i < iters; i++ {
		rctx, cancel := context.WithCancel(context.Background())
		ch := tc.Start(rctx, "long stream")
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
			t.Fatalf("iteration %d/%d: TurnController.Start dropped terminal EvErr after cancel", i+1, iters)
		}
	}
}
