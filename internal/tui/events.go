package tui

import "time"

// Session events: what the runtime reports to the TUI during a turn. The cmd
// layer translates the loop's hooks into these, so the TUI never imports the
// runtime and drives a scripted fake in tests the same way (§5.3).

// SessionEvent is one thing the loop reports to the TUI during a turn.
type SessionEvent interface{ sessionEvent() }

// EvText is a streamed fragment of the model's reply (markdown).
type EvText struct{ Text string }

// EvToolStart is a tool call that passed the gate and is running now.
type EvToolStart struct {
	Name string
	Args map[string]any
}

// EvTool is a finished tool call: its output, whether it failed, how long it
// took, and — for an edit — the change it made, so the receipt can show the
// result size and expand to the diff or the output (TUI-8).
type EvTool struct {
	Name    string
	Args    map[string]any
	Output  string
	IsError bool
	Dur     time.Duration
	Diff    []DiffLine
}

// EvUsage is one model call's usage, for the context and cost shelves (TUI-7).
// ContextPct is the request's input against the working-view budget; Cost is
// the call's dollars when the model's price is known (Priced).
type EvUsage struct {
	Tokens            int
	InputTokens       int
	CachedInputTokens int
	ContextPct        int
	Cost              float64
	Priced            bool
}

// EvRetry is a model call being retried after a retryable status (MODEL-8):
// the turn is waiting Delay before attempt Attempt of Max.
type EvRetry struct {
	Attempt, Max int
	Status       int
	Delay        time.Duration
	Message      string
}

// EvDone ends a turn with its §7.2 outcome and what the TUI needs for the
// outcome line: the verification command that last passed, and the files and
// lines the turn changed.
type EvDone struct {
	Outcome  string
	Reason   string
	Text     string
	Tokens   int
	Verified string
	Files    int
	Added    int
	Removed  int
}

// EvErr ends a turn with an error.
type EvErr struct{ Err error }

// ApprovalDecision is the user's answer to an approval (TUI-10, POL-6).
type ApprovalDecision int

const (
	ApproveOnce    ApprovalDecision = iota // yes
	ApproveSession                         // yes, and don't ask again this session
	ApproveAndRule                         // yes, and add an allow rule to policy
	Decline                                // no, tell gravity what to do differently
)

// EvApproval asks the user to approve a tool call (TUI-10). The loop goroutine
// blocks on Reply until the UI answers, so the user is actually asked. Subject
// is the exact command, or the path an edit writes; Preview is the diff an edit
// would make; Detail is the dim line of what is known about the action.
// Destructive marks a POL-4 command: it is always asked and never remembered.
type EvApproval struct {
	Tool        string
	Subject     string
	Detail      string
	Preview     []DiffLine
	Destructive bool
	// Rule is the exact allow rule option 3 would add, in words ("the command
	// npm test", "edits to routes/auth.ts"); empty when no narrow rule exists, and
	// then option 3 is not offered.
	Rule  string
	Reply chan ApprovalDecision
}

func (EvText) sessionEvent()      {}
func (EvToolStart) sessionEvent() {}
func (EvTool) sessionEvent()      {}
func (EvUsage) sessionEvent()     {}
func (EvDone) sessionEvent()      {}
func (EvErr) sessionEvent()       {}
func (EvApproval) sessionEvent()  {}
func (EvRetry) sessionEvent()     {}
