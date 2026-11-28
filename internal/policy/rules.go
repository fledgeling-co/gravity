package policy

import (
	"path/filepath"
	"strings"
)

// Rule is one allow or deny over a tool, command prefix, path prefix or host
// (POL-1). A zero field is a wildcard for that dimension; at least one must be
// set. A command prefix matches on parsed argv tokens, not a raw string, so an
// extra space, a leading env assignment or a wrapper cannot evade it.
type Rule struct {
	Effect        Decision // Allow or Deny
	Tool          string
	CommandPrefix string
	PathPrefix    string
	Host          string
}

// Action is what a rule is matched against.
type Action struct {
	Tool    string
	Command string
	Path    string
	Host    string
}

func (r Rule) matchesArgv(argv []string, a Action) bool {
	any := false
	if r.Tool != "" {
		any = true
		if r.Tool != a.Tool {
			return false
		}
	}
	if r.CommandPrefix != "" {
		any = true
		if argv == nil || !matchTokens(argv, strings.Fields(r.CommandPrefix)) {
			return false
		}
	}
	if r.PathPrefix != "" {
		any = true
		if !pathMatches(a.Path, r.PathPrefix) {
			return false
		}
	}
	if r.Host != "" {
		any = true
		if r.Host != a.Host {
			return false
		}
	}
	return any // a rule with no criteria matches nothing
}

func pathMatches(path, prefix string) bool {
	if path == "" {
		return false
	}
	p := filepath.Clean(path)
	pre := filepath.Clean(prefix)
	return p == pre || strings.HasPrefix(p, pre+string(filepath.Separator))
}

// Policy is a set of rules (POL-1).
type Policy struct {
	Rules []Rule
}

// Evaluate returns the decision for an action and whether any rule matched. Deny
// always wins. A command is decomposed into its simple commands (chaining,
// pipes, substitutions): a deny matching any part denies the whole, and an allow
// is returned only when the command is a single simple command and every part is
// allowed — a chained or unparseable command never auto-allows (POL-1).
func (p Policy) Evaluate(a Action) (Decision, bool) {
	return p.evaluate(a, 0)
}

func (p Policy) evaluate(a Action, depth int) (Decision, bool) {
	if a.Command == "" {
		return p.evalArgv(nil, a)
	}
	an := analyze(a.Command)
	if !an.parseOK {
		return p.evalArgv(nil, a) // only non-command rules can apply; command allows cannot
	}
	anyMatch := false
	allAllow := true
	for _, raw := range an.argvs {
		argv := stripEnvAndPath(raw)
		d, m := p.evalArgv(argv, a)
		if m {
			anyMatch = true
		}
		if d == Deny {
			return Deny, true
		}
		if d != Allow {
			allAllow = false
		}
		// Recurse into wrapper shells (`sh -c '...'`, `bash -lc '...'`, `eval ...`)
		// so explicit command deny rules cannot be bypassed via nesting (POL-1).
		if depth < 8 {
			if inner := wrapperInner(argv); inner != "" && inner != a.Command {
				innerAction := a
				innerAction.Command = inner
				id, im := p.evaluate(innerAction, depth+1)
				if im {
					anyMatch = true
				}
				if id == Deny {
					return Deny, true
				}
				allAllow = false // wrapped commands never auto-allow
			}
		}
	}
	if len(an.argvs) > 0 && an.simple && allAllow {
		return Allow, true
	}
	return Ask, anyMatch
}

func (p Policy) evalArgv(argv []string, a Action) (Decision, bool) {
	matched := false
	allow := false
	for _, r := range p.Rules {
		if !r.matchesArgv(argv, a) {
			continue
		}
		matched = true
		if r.Effect == Deny {
			return Deny, true
		}
		if r.Effect == Allow {
			allow = true
		}
	}
	if allow {
		return Allow, true
	}
	return Ask, matched
}

// Merge combines the user and repo policies under the repo-narrows-user rule
// (POL-1): the repo may add deny rules (narrowing), but its allow rules are
// dropped, because the repo file can only narrow, never widen.
func Merge(user, repo Policy) Policy {
	out := Policy{Rules: append([]Rule{}, user.Rules...)}
	for _, r := range repo.Rules {
		if r.Effect == Deny {
			out.Rules = append(out.Rules, r)
		}
	}
	return out
}
