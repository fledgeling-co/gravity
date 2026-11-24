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
		// A shell wrapper or interpreter (bash -c, sh -c, env, xargs, sudo,
		// python -c, …) carries its real action in its arguments, so a short prefix
		// would allow anything run through it. For those, suggest the EXACT command.
		if len(fields) > 0 && isWrapperCommand(fields[0]) {
			r.CommandPrefix = a.Command
			break
		}
		n := len(fields)
		if n > 2 {
			n = 2
		}
		r.CommandPrefix = strings.Join(fields[:n], " ")
	case a.Path != "":
		// A write/command tool scoped to a path: suggest the tool AND the path, never
		// a bare tool-wide allow.
		r.Tool = a.Tool
		r.PathPrefix = a.Path
	case a.Tool != "":
		r.Tool = a.Tool
	case a.Host != "":
		r.Host = a.Host
	}
	return r
}

// isWrapperCommand reports whether cmd runs whatever it is given, so a prefix of
// it would be an over-broad allow. The base name is checked, so /usr/bin/bash and
// bash both match.
func isWrapperCommand(cmd string) bool {
	base := cmd
	if i := strings.LastIndexByte(base, '/'); i >= 0 {
		base = base[i+1:]
	}
	switch base {
	case "bash", "sh", "zsh", "fish", "dash", "env", "xargs", "sudo", "doas", "nohup",
		"nice", "timeout", "python", "python3", "perl", "ruby", "node", "deno", "bun", "eval", "exec":
		return true
	}
	return false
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
