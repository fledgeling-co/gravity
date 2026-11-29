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
// tool, command prefix, path or host. It uses AST compound analysis so wrappers
// (including leadingWrappers such as command/builtin/env/sudo/exec/doas/runuser),
// `git -c`/`--git-dir` global flags, env-prefixed or compound commands, and
// benign `cd` prefixes never collapse into over-broad allow prefixes like
// `"command bash"`, `"builtin eval"`, `"cd sub"`, or `"git -c"`.
func SuggestRule(a Action) Rule {
	r := Rule{Effect: Allow}
	switch {
	case a.Command != "":
		trimmed := strings.TrimSpace(a.Command)
		an := AnalyzeCompound(trimmed)
		if !an.ParseOK || an.HasDynamicCmd || an.HasOpaqueWrap || an.HasEscapeCD ||
			an.HasRedirect || an.HasPipeToShell || an.HasGuardrailDir {
			r.CommandPrefix = trimmed
			break
		}
		// Collect non-CD commands; ignore inner commands unwrapped from sh -c/eval
		// when checking the top-level command shape.
		var topNonCD []SubCommand
		hadCD := false
		for _, sub := range an.Commands {
			if sub.IsCD {
				hadCD = true
				continue
			}
			if !sub.Nested {
				topNonCD = append(topNonCD, sub)
			}
		}
		if len(topNonCD) != 1 || len(topNonCD[0].RawArgv) == 0 {
			r.CommandPrefix = trimmed
			break
		}
		sub := topNonCD[0]
		if hadCD && sub.DirSafe && sub.Dir != "" && sub.Dir != "." {
			r.PathPrefix = sub.Dir
		}
		raw := sub.RawArgv
		isWrap := isWrapperCommand(raw[0]) || (len(sub.Argv) > 0 && isWrapperCommand(sub.Argv[0]))
		isGitGlobalFlag := basename(raw[0]) == "git" && len(raw) >= 2 && strings.HasPrefix(raw[1], "-")
		if isWrap || isGitGlobalFlag || !an.SimpleOrCDChain {
			if hadCD {
				r.CommandPrefix = formatRuleTokens(raw)
			} else {
				r.CommandPrefix = trimmed
			}
			break
		}
		n := len(raw)
		if n > 2 {
			n = 2
		}
		r.CommandPrefix = formatRuleTokens(raw[:n])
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

// formatRuleTokens formats literal argv tokens into a CommandPrefix string that
// prefixTokens parses back into the exact same tokens (shell-quoting tokens
// containing whitespace or shell metacharacters).
func formatRuleTokens(tokens []string) string {
	parts := make([]string, len(tokens))
	for i, tok := range tokens {
		if needsShellQuote(tok) {
			parts[i] = "'" + strings.ReplaceAll(tok, "'", `'\''`) + "'"
		} else {
			parts[i] = tok
		}
	}
	return strings.Join(parts, " ")
}

func needsShellQuote(tok string) bool {
	if tok == "" {
		return true
	}
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		if c <= ' ' || strings.ContainsRune(`'"\$`+"`"+`|&;<>()#*?[]{}!`, rune(c)) {
			return true
		}
	}
	return false
}

// isWrapperCommand reports whether cmd runs whatever it is given, so a prefix of
// it would be an over-broad allow. Checks both leadingWrappers and script/shell
// interpreters by basename so /usr/bin/bash and bash both match.
func isWrapperCommand(cmd string) bool {
	base := basename(cmd)
	if leadingWrappers[base] {
		return true
	}
	switch base {
	case "bash", "sh", "zsh", "fish", "dash", "ksh", "ash", "mksh", "eval",
		"python", "python3", "perl", "ruby", "node", "deno", "bun":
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
