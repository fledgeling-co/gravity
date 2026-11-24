package main

import (
	"strings"
	"testing"

	"github.com/lprhodes/gravity/internal/loop"
	"github.com/lprhodes/gravity/internal/model"
	"github.com/lprhodes/gravity/internal/plan"
	"github.com/lprhodes/gravity/internal/runtime"
	"github.com/lprhodes/gravity/internal/shell"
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
	*l1.Exec.Plan = plan.Plan{Items: []plan.Item{{ID: "1", Text: "write the parser", Status: plan.InProgress}}}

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
	*l2.Exec.Plan = plan.Plan{Items: []plan.Item{
		{ID: "1", Text: "write the parser", Status: plan.Done},
		{ID: "2", Text: "add the tests", Status: plan.InProgress},
	}}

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
