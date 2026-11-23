package main

import (
	"context"
	"testing"

	"github.com/lprhodes/gravity/internal/model/modeltest"
)

// AGENT-1: makeDelegate runs a subagent over the transport and returns its text.
func TestMakeDelegate(t *testing.T) {
	tr := &modeltest.Scripted{Turns: []modeltest.Turn{modeltest.Text("explored: found 3 handlers")}}
	d := makeDelegate(tr, t.TempDir(), "test-model")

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
