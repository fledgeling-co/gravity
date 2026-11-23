package agents

import "testing"

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

func TestKindValid(t *testing.T) {
	for _, k := range []Kind{Explore, Review, Worker} {
		if !k.Valid() {
			t.Errorf("%s should be valid", k)
		}
	}
	if Kind("boss").Valid() {
		t.Error("unknown kind valid")
	}
}

// AGENT-2: tool subsets per kind.
func TestToolSubsets(t *testing.T) {
	ex := ToolSubset(Explore)
	if contains(ex, "run_command") || contains(ex, "edit") {
		t.Error("explore must be read/search only")
	}
	if !contains(ex, "grep_search") {
		t.Error("explore should have grep_search")
	}
	rv := ToolSubset(Review)
	if !contains(rv, "run_command") {
		t.Error("review should have run_command (read-only)")
	}
	if contains(rv, "edit") {
		t.Error("review must not edit")
	}
	wk := ToolSubset(Worker)
	if !contains(wk, "edit") || !contains(wk, "write_to_file") {
		t.Error("worker should be able to write")
	}
}

func TestCanWrite(t *testing.T) {
	if CanWrite(Explore) || CanWrite(Review) {
		t.Error("only worker may write")
	}
	if !CanWrite(Worker) {
		t.Error("worker may write")
	}
}

// AGENT-3: the caps are as specified.
func TestCaps(t *testing.T) {
	if MaxDepth != 1 {
		t.Errorf("MaxDepth = %d, want 1", MaxDepth)
	}
	if MaxConcurrency != 3 {
		t.Errorf("MaxConcurrency = %d, want 3", MaxConcurrency)
	}
}
