package main

import (
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/loop"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/plan"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/session"
	"github.com/fledgeling-co/gravity/internal/shell"
)

// A background job started on one turn is still listed by /jobs on the next, and
// the plan the model maintains survives between prompts (SHELL-2, PLAN-1).
func TestConvoSharesJobsAndPlanAcrossTurns(t *testing.T) {
	cwd := t.TempDir()
	convo := newTuiConvo(cwd)

	// Turn 1: share into a loop, start a background job and set a plan item.
	l1, err := runtime.AssembleLoop(cwd, nil, "S", "m", loop.Budget{})
	if err != nil {
		t.Fatal(err)
	}
	convo.shareTracker(l1)
	id, err := l1.Exec.Jobs.Start("sleep 30", shell.Options{Dir: cwd}, shell.ReadySpec{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l1.Exec.Jobs.Stop(id) })
	if err := l1.Exec.Plan.Replace([]plan.Item{{ID: "1", Text: "write the parser", Status: plan.InProgress}}); err != nil {
		t.Fatal(err)
	}

	// Turn 2: a fresh loop shares the same convo and sees the job and the plan.
	l2, err := runtime.AssembleLoop(cwd, nil, "S", "m", loop.Budget{})
	if err != nil {
		t.Fatal(err)
	}
	convo.shareTracker(l2)
	if l2.Exec.Jobs != l1.Exec.Jobs {
		t.Fatal("the job manager was not shared across turns")
	}
	// A plan update on turn 2 must reach the shared plan /plan reads.
	if err := l2.Exec.Plan.Replace([]plan.Item{
		{ID: "1", Text: "write the parser", Status: plan.Done},
		{ID: "2", Text: "add the tests", Status: plan.InProgress},
	}); err != nil {
		t.Fatal(err)
	}

	jl := convo.jobLines()
	if !strings.Contains(jl, id) || !strings.Contains(jl, "running") {
		t.Fatalf("/jobs = %q, want the running job", jl)
	}
	// /jobs stop ends the running job.
	if msg := convo.stopJob(id); !strings.Contains(msg, id) {
		t.Fatalf("stopJob = %q", msg)
	}

	pl := convo.planLines()
	if !strings.Contains(pl, "add the tests") || !strings.Contains(pl, "◐") || !strings.Contains(pl, "☒") {
		t.Fatalf("/plan = %q, want the turn-2 plan update (done + in-progress)", pl)
	}
}

// /compact drops the middle of a long conversation, keeping the goal and the
// recent turns (CTX-5).
func TestConvoCompact(t *testing.T) {
	convo := newTuiConvo(t.TempDir())
	if convo.compact() != "nothing to compact yet" {
		t.Fatal("an empty conversation should have nothing to compact")
	}
	// A long history: /compact summarises the middle.
	for i := 0; i < 20; i++ {
		convo.history = append(convo.history, model.Content{Role: model.RoleUser, Parts: []model.Part{{Text: "turn"}}})
	}
	before := len(convo.history)
	msg := convo.compact()
	if !strings.Contains(msg, "summarised") || len(convo.history) >= before {
		t.Fatalf("compact = %q, history %d→%d", msg, before, len(convo.history))
	}
}

// A conversation saved to a session is offered and resumed by a later launch in
// the same directory (TUI-15): the restored history continues the next prompt.
func TestConvoResumeRoundTrip(t *testing.T) {
	root := t.TempDir()
	cwd := t.TempDir()

	// First launch: run a turn and persist the conversation.
	s1, err := session.Create(root, "sess-a")
	if err != nil {
		t.Fatal(err)
	}
	if err := s1.RecordWorkDir(cwd); err != nil {
		t.Fatal(err)
	}
	c1 := newTuiConvo(cwd)
	c1.sess = s1
	c1.commit([]model.Content{
		{Role: model.RoleUser, Parts: []model.Part{{Text: "add a rate limiter"}}},
		{Role: model.RoleModel, Parts: []model.Part{{Text: "done", ThoughtSignature: "sig-1"}}},
	})
	s1.Close() // release the lock so the session is resumable

	// Second launch in the same directory finds it.
	cand, ok := session.FindResumeCandidate(root, cwd)
	if !ok || cand.ID != "sess-a" {
		t.Fatalf("resume candidate = %+v %v", cand, ok)
	}
	c2 := newTuiConvo(cwd)
	c2.resumeRoot, c2.resumeID = root, cand.ID
	msg := c2.resume()
	if !strings.Contains(msg, "1 turn") {
		t.Fatalf("resume note = %q", msg)
	}
	if len(c2.history) != 2 || c2.history[1].Parts[0].ThoughtSignature != "sig-1" {
		t.Fatalf("restored history = %+v; the thought signature must survive", c2.history)
	}
	// Resuming is one-shot.
	if m := c2.resume(); !strings.Contains(m, "no previous session") {
		t.Fatalf("second resume = %q, want it to decline", m)
	}
}
