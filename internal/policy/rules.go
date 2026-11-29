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
		if strings.TrimSpace(r.Tool) == "" {
			return false
		}
		any = true
		if r.Tool != a.Tool {
			return false
		}
	}
	if r.CommandPrefix != "" {
		toks := prefixTokens(r.CommandPrefix)
		if len(toks) == 0 {
			return false // whitespace-only prefix never matches
		}
		any = true
		if argv == nil || !matchCommandPrefix(argv, toks, r.Effect != Allow) {
			return false
		}
	}
	if r.PathPrefix != "" {
		if strings.TrimSpace(r.PathPrefix) == "" {
			return false
		}
		any = true
		// Deny and Ask rules match case-insensitively to prevent APFS case-variant
		// bypasses (e.g. `cd SECRETS`); Allow rules stay case-sensitive so they
		// never widen access on case-sensitive Linux filesystems.
		if !pathMatches(a.Path, r.PathPrefix, r.Effect != Allow) {
			return false
		}
	}
	if r.Host != "" {
		if strings.TrimSpace(r.Host) == "" {
			return false
		}
		any = true
		if r.Host != a.Host {
			return false
		}
	}
	return any // a rule with no criteria matches nothing
}

func matchCommandPrefix(argv, toks []string, skipGitGlobalFlags bool) bool {
	if matchTokens(argv, toks) {
		return true
	}
	// For restriction rules (Deny/Ask), skip git global flags (-C, -c, --git-dir, ...)
	// so `git -C . push` cannot evade `Deny: git push`. Allow rules keep exact
	// matchTokens so `Allow: git status` never allows `git -c core.pager=... status`.
	if skipGitGlobalFlags && len(argv) >= 2 && len(toks) >= 2 && argv[0] == "git" && toks[0] == "git" {
		sub, rest := gitSubcommand(argv[1:])
		if sub != "" && sub == toks[1] {
			return len(toks) == 2 || matchTokens(rest, toks[2:])
		}
	}
	return false
}

func pathMatches(path, prefix string, caseInsensitive bool) bool {
	if path == "" || strings.TrimSpace(prefix) == "" {
		return false
	}
	p := filepath.ToSlash(filepath.Clean(path))
	pre := filepath.ToSlash(filepath.Clean(prefix))
	if caseInsensitive {
		p = strings.ToLower(p)
		pre = strings.ToLower(pre)
	}
	if pre == "/" {
		return strings.HasPrefix(p, "/")
	}
	return p == pre || strings.HasPrefix(p, pre+"/")
}

// Policy is a set of rules (POL-1).
type Policy struct {
	Rules []Rule
}

// Evaluate returns the decision for an action and whether any rule matched
// (POL-1, POL-7). It delegates to EvaluateCompound so every caller shares the
// same wrapper/shell/compound AST precision (Deny > Ask > Allow).
func (p Policy) Evaluate(a Action) (Decision, bool) {
	return p.EvaluateCompound(a)
}

func (p Policy) evalArgv(argv []string, a Action) (Decision, bool) {
	matched := false
	ask := false
	allow := false
	for _, r := range p.Rules {
		if !r.matchesArgv(argv, a) {
			continue
		}
		matched = true
		switch r.Effect {
		case Deny:
			return Deny, true
		case Ask:
			ask = true
		case Allow:
			allow = true
		}
	}
	if ask {
		return Ask, true
	}
	if allow {
		return Allow, true
	}
	return Ask, matched
}

// Merge combines the user and repo policies under the repo-narrows-user rule
// (POL-1): the repo may add Deny and Ask restrictions (narrowing), while its
// Allow rules are dropped, matching OnlyRestrictions.
func Merge(user, repo Policy) Policy {
	out := Policy{Rules: append([]Rule{}, user.Rules...)}
	for _, r := range repo.Rules {
		if r.Effect == Deny || r.Effect == Ask {
			out.Rules = append(out.Rules, r)
		}
	}
	return out
}
