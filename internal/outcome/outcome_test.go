package outcome

import "testing"

// CLI-5: every outcome maps to its specified exit code, and the codes are distinct.
func TestExitCodes(t *testing.T) {
	want := map[Outcome]int{
		Done:            0,
		Error:           1,
		DoneUnverified:  3,
		Blocked:         4,
		NeedsApproval:   5,
		BudgetExhausted: 6,
		Stalled:         7,
	}
	for o, code := range want {
		if got := o.ExitCode(); got != code {
			t.Errorf("%s.ExitCode() = %d, want %d", o, got, code)
		}
	}
	// codes are distinct across all outcomes
	seen := map[int]Outcome{}
	for _, o := range All {
		c := o.ExitCode()
		if prev, dup := seen[c]; dup {
			t.Errorf("exit code %d shared by %s and %s", c, prev, o)
		}
		seen[c] = o
	}
}

func TestUsageAndInterruptCodes(t *testing.T) {
	if ExitUsage != 2 {
		t.Errorf("ExitUsage = %d, want 2", ExitUsage)
	}
	if ExitInterrupted != 130 {
		t.Errorf("ExitInterrupted = %d, want 130", ExitInterrupted)
	}
}

func TestValid(t *testing.T) {
	for _, o := range All {
		if !o.Valid() {
			t.Errorf("%s should be valid", o)
		}
	}
	if Outcome("nope").Valid() {
		t.Error("unknown outcome reported valid")
	}
	if got := Outcome("nope").ExitCode(); got != ExitError {
		t.Errorf("unknown outcome exit = %d, want %d", got, ExitError)
	}
}
