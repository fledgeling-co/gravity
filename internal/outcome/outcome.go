// Package outcome is Gravity's run-outcome vocabulary (PRD §7.2) and the headless
// exit-code mapping (CLI-5). Every run ends with exactly one Outcome; headless
// mode maps each to a distinct exit code so scripts can branch on the result.
package outcome

// Outcome is how a run ended (§7.2).
type Outcome string

const (
	Done            Outcome = "done"             // finished and verified (LOOP-6)
	DoneUnverified  Outcome = "done_unverified"  // finished, no verification run
	Blocked         Outcome = "blocked"          // cannot proceed; carries the blocker
	NeedsApproval   Outcome = "needs_approval"   // headless: an action needs approval
	BudgetExhausted Outcome = "budget_exhausted" // a budget was hit (LOOP-4)
	Stalled         Outcome = "stalled"          // looped or idled out (LOOP-3/5)
	Error           Outcome = "error"            // failed; carries the reason (§17)
)

// All is every valid outcome, in the §7.2 order.
var All = []Outcome{Done, DoneUnverified, Blocked, NeedsApproval, BudgetExhausted, Stalled, Error}

// Exit codes for headless mode (CLI-5). Usage and interrupt are not outcomes but
// share the code space.
const (
	ExitDone            = 0
	ExitError           = 1
	ExitUsage           = 2 // a command-line usage error
	ExitDoneUnverified  = 3
	ExitBlocked         = 4
	ExitNeedsApproval   = 5
	ExitBudgetExhausted = 6
	ExitStalled         = 7
	ExitInterrupted     = 130 // interrupted (SIGINT)
)

// Valid reports whether o is a known outcome.
func (o Outcome) Valid() bool {
	switch o {
	case Done, DoneUnverified, Blocked, NeedsApproval, BudgetExhausted, Stalled, Error:
		return true
	}
	return false
}

// String returns the wire form.
func (o Outcome) String() string { return string(o) }

// ExitCode maps an outcome to its CLI-5 exit code. An unknown outcome maps to
// ExitError, because an unrecognised end is a failure, not a success.
func (o Outcome) ExitCode() int {
	switch o {
	case Done:
		return ExitDone
	case DoneUnverified:
		return ExitDoneUnverified
	case Blocked:
		return ExitBlocked
	case NeedsApproval:
		return ExitNeedsApproval
	case BudgetExhausted:
		return ExitBudgetExhausted
	case Stalled:
		return ExitStalled
	case Error:
		return ExitError
	default:
		return ExitError
	}
}
