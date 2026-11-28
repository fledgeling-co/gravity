package main

import (
	"context"
	"testing"

	"github.com/fledgeling-co/gravity/internal/model/modeltest"
	"github.com/fledgeling-co/gravity/internal/runtime"
)

// AGENT-1: makeDelegate runs a subagent over the transport and returns its text.
func TestMakeDelegate(t *testing.T) {
	tr := &modeltest.Scripted{Turns: []modeltest.Turn{modeltest.Text("explored: found 3 handlers")}}
	d := makeDelegate(tr, t.TempDir(), "test-model", runtime.ModeAuto, nil, nil)

	out, err := d(context.Background(), "explore", "survey the handlers")
	if err != nil {
		t.Fatal(err)
	}
	if out != "explored: found 3 handlers" {
		t.Errorf("subagent output = %q", out)
	}
	// an unknown kind is rejected
	if _, err := d(context.Background(), "bogus", "x"); err == nil {
		t.Error("an unknown subagent kind should be rejected")
	}
}

// AGENT-4 / privilege: a worker is refused unless the parent run may write.
func TestDelegateWorkerRequiresWritableParent(t *testing.T) {
	tr := &modeltest.Scripted{Turns: []modeltest.Turn{modeltest.Text("ok")}}
	d := makeDelegate(tr, t.TempDir(), "test-model", runtime.ModePlan, nil, nil)
	if _, err := d(context.Background(), "worker", "write a file"); err == nil {
		t.Error("a worker must be refused when the parent is in plan mode (no privilege escalation)")
	}
	// explore is fine in plan mode (read-only)
	if _, err := d(context.Background(), "explore", "look around"); err != nil {
		t.Errorf("explore should be allowed in plan mode: %v", err)
	}
}
