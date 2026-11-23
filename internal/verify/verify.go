// Package verify holds Gravity's verification and multi-attempt logic (PRD §14.3,
// §7.1): the completion gate is the loop's (LOOP-6); this adds the optional
// completion check (LOOP-10, VER-1), the review pass (VER-2), and independent
// attempts with selection that reports pass@1 and the selected result separately
// (VER-3), because oracle pass@k overstates what a selector achieves.
package verify

// Checklist is the completion check the model answers when it declares done
// (LOOP-10): it re-reads the original request and the final diff. The check ships
// behind a flag (CompletionCheckEnabled).
type Checklist struct {
	EveryRequirementAddressed bool
	VerificationRanAfterEdit  bool
	NothingLeftHalfDone       bool
	NoNeededFilesCleanedUp    bool
}

// Passed reports whether the completion check passed (LOOP-10).
func (c Checklist) Passed() bool {
	return c.EveryRequirementAddressed && c.VerificationRanAfterEdit &&
		c.NothingLeftHalfDone && c.NoNeededFilesCleanedUp
}

// CompletionCheckDefault is whether the LOOP-10 check runs by default: off,
// becoming a default only if the M2 ablation shows a gain.
const CompletionCheckDefault = false

// ReviewDefault is whether the --review pass runs by default (VER-2): off.
const ReviewDefault = false

// MaxAttempts is the cap on --attempts (VER-3).
const MaxAttempts = 5

// Attempts configures independent attempts (VER-3).
type Attempts struct {
	N      int
	Models []string // optional per-attempt models
}

// Valid reports whether the attempts config is within bounds (VER-3).
func (a Attempts) Valid() bool { return a.N >= 1 && a.N <= MaxAttempts }

// AttemptResult is one attempt's outcome (VER-3).
type AttemptResult struct {
	Index         int
	TestsPassed   bool
	ReviewerScore float64
}

// Select picks the winning attempt (VER-3): the first that passes tests, and
// failing that, the highest reviewer score. It returns the index and whether the
// selection passed its tests.
func Select(results []AttemptResult) (selected int, selectedPassed bool) {
	for _, r := range results {
		if r.TestsPassed {
			return r.Index, true
		}
	}
	best, bestScore := -1, -1.0
	for _, r := range results {
		if r.ReviewerScore > bestScore {
			bestScore, best = r.ReviewerScore, r.Index
		}
	}
	return best, false
}

// Pass1 reports whether the first attempt passed its tests (VER-3): the report
// states this separately from the selected result.
func Pass1(results []AttemptResult) bool {
	for _, r := range results {
		if r.Index == 0 {
			return r.TestsPassed
		}
	}
	return false
}
