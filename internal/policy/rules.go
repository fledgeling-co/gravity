package policy

import "strings"

// Rule is one allow or deny over a tool, command prefix, path prefix or host
// (POL-1). A zero field is a wildcard for that dimension; at least one must be set.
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

func (r Rule) matches(a Action) bool {
	any := false
	if r.Tool != "" {
		any = true
		if r.Tool != a.Tool {
			return false
		}
	}
	if r.CommandPrefix != "" {
		any = true
		if !strings.HasPrefix(strings.TrimSpace(a.Command), r.CommandPrefix) {
			return false
		}
	}
	if r.PathPrefix != "" {
		any = true
		if !strings.HasPrefix(a.Path, r.PathPrefix) {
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

// Policy is a set of rules (POL-1).
type Policy struct {
	Rules []Rule
}

// Evaluate returns the decision for an action and whether any rule matched. Deny
// always wins: if any deny matches, the result is Deny even when an allow also
// matches (POL-1).
func (p Policy) Evaluate(a Action) (Decision, bool) {
	matched := false
	allow := false
	for _, r := range p.Rules {
		if !r.matches(a) {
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
