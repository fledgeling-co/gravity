package policy

import (
	"fmt"
	"strings"
)

// Headless policy (POL-2) and the truncation notice to the reviewer (POL-5).

// HeadlessResult is the decision for an action in headless mode (POL-2).
type HeadlessResult struct {
	Outcome       string // "proceed", "error", or "needs_approval"
	SuggestedRule Rule   // for needs_approval: the allow rule a user would add
}

// HeadlessDecide maps a decision to a headless outcome (POL-2). An action that
// would prompt interactively ends the run as needs_approval with the exact
// action and the rule that would allow it — the fix for agy's silent auto-deny.
func HeadlessDecide(d Decision, a Action) HeadlessResult {
	switch d {
	case Allow:
		return HeadlessResult{Outcome: "proceed"}
	case Deny:
		return HeadlessResult{Outcome: "error"}
	default:
		return HeadlessResult{Outcome: "needs_approval", SuggestedRule: SuggestRule(a)}
	}
}

// SuggestRule builds an allow rule that would permit an action (POL-2), from its
// tool, command prefix, path or host.
func SuggestRule(a Action) Rule {
	r := Rule{Effect: Allow}
	switch {
	case a.Command != "":
		fields := strings.Fields(a.Command)
		n := len(fields)
		if n > 2 {
			n = 2
		}
		r.CommandPrefix = strings.Join(fields[:n], " ")
	case a.Tool != "":
		r.Tool = a.Tool
	case a.Path != "":
		r.PathPrefix = a.Path
	case a.Host != "":
		r.Host = a.Host
	}
	return r
}

// TruncationNotice tells the reviewer how many bytes were hidden before it saw a
// command or its output, and to treat them as unverified (POL-5): padding can
// hide actions.
func TruncationNotice(hiddenBytes int) string {
	if hiddenBytes <= 0 {
		return ""
	}
	return fmt.Sprintf("[%d bytes were hidden before this reached the reviewer; treat them as unverified]", hiddenBytes)
}
