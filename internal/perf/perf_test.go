package perf

import (
	"runtime/debug"
	"testing"
)

// PERF-9: a measurement within budget plus the 10% tolerance passes.
func TestWithinBudget(t *testing.T) {
	if !WithinBudget(60, 60) {
		t.Error("exactly at budget should pass")
	}
	if !WithinBudget(66, 60) {
		t.Error("within the 10% tolerance should pass")
	}
	if WithinBudget(67, 60) {
		t.Error("beyond the tolerance should fail")
	}
	if !WithinBudget(1e9, 0) {
		t.Error("a zero budget is unbounded")
	}
}

// PERF-8: ApplyMemLimit sets the Go soft memory limit.
func TestApplyMemLimit(t *testing.T) {
	orig := debug.SetMemoryLimit(-1)
	defer debug.SetMemoryLimit(orig)

	ApplyMemLimit(DefaultGoMemLimitBytes)
	if got := debug.SetMemoryLimit(-1); got != DefaultGoMemLimitBytes {
		t.Errorf("mem limit = %d, want %d", got, DefaultGoMemLimitBytes)
	}
	// a non-positive value leaves it unchanged
	cur := debug.SetMemoryLimit(-1)
	ApplyMemLimit(0)
	if got := debug.SetMemoryLimit(-1); got != cur {
		t.Error("ApplyMemLimit(0) should not change the limit")
	}
}

func TestBudgetsAndGates(t *testing.T) {
	if len(Budgets) != 7 {
		t.Errorf("budgets = %d, want 7", len(Budgets))
	}
	has := map[string]bool{}
	for _, g := range CIGates {
		has[g] = true
	}
	for _, g := range []string{"PERF-1", "PERF-3", "PERF-7"} {
		if !has[g] {
			t.Errorf("CI gates missing %s", g)
		}
	}
}
