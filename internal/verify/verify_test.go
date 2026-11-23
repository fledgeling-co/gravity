package verify

import "testing"

// LOOP-10: the completion checklist passes only when every item is true.
func TestChecklist(t *testing.T) {
	full := Checklist{true, true, true, true}
	if !full.Passed() {
		t.Error("a full checklist should pass")
	}
	partial := Checklist{true, false, true, true}
	if partial.Passed() {
		t.Error("a checklist with verification not run should fail")
	}
	if CompletionCheckDefault || ReviewDefault {
		t.Error("completion check and review are off by default")
	}
}

// VER-3: attempts are bounded and selection reports pass@1 separately.
func TestAttempts(t *testing.T) {
	if !(Attempts{N: 1}).Valid() || !(Attempts{N: 5}).Valid() {
		t.Error("1..5 attempts are valid")
	}
	if (Attempts{N: 6}).Valid() || (Attempts{N: 0}).Valid() {
		t.Error("out-of-range attempts are invalid")
	}
}

func TestSelect(t *testing.T) {
	// a passing attempt is selected even if not the first
	sel, passed := Select([]AttemptResult{
		{Index: 0, TestsPassed: false, ReviewerScore: 0.9},
		{Index: 1, TestsPassed: true, ReviewerScore: 0.3},
	})
	if sel != 1 || !passed {
		t.Errorf("select = %d,%v, want 1,true", sel, passed)
	}
	// none pass tests → highest reviewer score, selectedPassed false
	sel, passed = Select([]AttemptResult{
		{Index: 0, ReviewerScore: 0.4},
		{Index: 1, ReviewerScore: 0.8},
	})
	if sel != 1 || passed {
		t.Errorf("select = %d,%v, want 1,false", sel, passed)
	}
}

func TestPass1(t *testing.T) {
	if !Pass1([]AttemptResult{{Index: 0, TestsPassed: true}, {Index: 1, TestsPassed: false}}) {
		t.Error("pass@1 should read the first attempt")
	}
	if Pass1([]AttemptResult{{Index: 0, TestsPassed: false}, {Index: 1, TestsPassed: true}}) {
		t.Error("pass@1 is the first attempt, not any attempt")
	}
}
