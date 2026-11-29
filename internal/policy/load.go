package policy

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/fledgeling-co/gravity/internal/fsutil"
)

// Policy files (POL-1). Rules are declared in a JSON file — .gravity/policy.json
// in the repo and ~/.config/gravity/policy.json per user — read into a Policy and
// merged repo-narrows-user. JSON rather than YAML keeps Gravity's zero-extra-
// dependency design (every other config here is JSON); the rules and their
// semantics are exactly those the PRD specifies.
//
// A rule's JSON keys: {"effect":"allow|deny","tool":"","command_prefix":"",
// "path_prefix":"","host":""}.

type ruleJSON struct {
	Effect        string `json:"effect"`
	Tool          string `json:"tool,omitempty"`
	CommandPrefix string `json:"command_prefix,omitempty"`
	PathPrefix    string `json:"path_prefix,omitempty"`
	Host          string `json:"host,omitempty"`
}

type policyJSON struct {
	Rules []ruleJSON `json:"rules"`
}

// LoadFile reads a policy file. A missing file is an empty policy, not an error,
// so a repo or user without one simply contributes no rules.
func LoadFile(path string) (Policy, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return Policy{}, nil
	}
	if err != nil {
		return Policy{}, err
	}
	var pj policyJSON
	if err := json.Unmarshal(data, &pj); err != nil {
		return Policy{}, err
	}
	p := Policy{}
	var parseErrs []error
	for i, r := range pj.Rules {
		var eff Decision
		switch r.Effect {
		case "allow":
			eff = Allow
		case "deny":
			eff = Deny
		case "ask":
			eff = Ask
		default:
			// Report an error for unknown effects (e.g. a typo like "denyy"),
			// while still returning valid rules and failing closed as Ask for
			// the malformed rule so callers that ignore LoadFile errors never
			// silently drop valid Deny rules or widen the rule to Allow.
			eff = Ask
			parseErrs = append(parseErrs, fmt.Errorf("policy rule %d: unknown effect %q", i, r.Effect))
		}
		rule := Rule{
			Effect: eff, Tool: r.Tool, CommandPrefix: r.CommandPrefix,
			PathPrefix: r.PathPrefix, Host: r.Host,
		}
		if rule.Effect == Allow && rule.matchesEverything() {
			continue // a match-everything allow is never intended
		}
		p.Rules = append(p.Rules, rule)
	}
	return p, errors.Join(parseErrs...)
}

// OnlyRestrictions returns a copy of p with its Allow rules removed, so an
// untrusted source (a repo policy under the code being worked on) may only ADD
// Deny/Ask restrictions and can never grant an Allow that lifts an approval
// (POL-1, "repo narrows user"). This is the trust boundary between the user
// policy (trusted) and a repo policy (untrusted).
func OnlyRestrictions(p Policy) Policy {
	var out Policy
	for _, r := range p.Rules {
		if r.Effect == Allow {
			continue
		}
		out.Rules = append(out.Rules, r)
	}
	return out
}

// matchesEverything reports whether a rule has no non-whitespace matcher set,
// so it would match every action. An Allow that matches everything is never
// intended and is dropped by the loader / refused by AppendRule.
func (r Rule) matchesEverything() bool {
	return strings.TrimSpace(r.Tool) == "" &&
		len(prefixTokens(r.CommandPrefix)) == 0 &&
		strings.TrimSpace(r.PathPrefix) == "" &&
		strings.TrimSpace(r.Host) == ""
}

// Describe renders a rule as a human-readable line, for the suggested rule shown
// when a run ends needing approval (POL-2): "allow run_command starting with
// 'go test'".
func (r Rule) Describe() string {
	verb := "allow"
	if r.Effect == Deny {
		verb = "deny"
	} else if r.Effect == Ask {
		verb = "ask before"
	}
	switch {
	case r.CommandPrefix != "":
		return verb + " a command starting with '" + r.CommandPrefix + "'"
	case r.Tool != "":
		return verb + " the " + r.Tool + " tool"
	case r.PathPrefix != "":
		return verb + " paths under '" + r.PathPrefix + "'"
	case r.Host != "":
		return verb + " the host " + r.Host
	}
	return verb + " (unspecified)"
}

// appendRuleMu serializes AppendRule's read-modify-write of policy files.
var appendRuleMu sync.Mutex

// AppendRule adds a rule to the policy file at path, creating it if absent, and
// writes it back owner-only (POL-6: the approval scope "add an allow rule to
// policy"). It refuses a rule that matches every action, the same guard LoadFile
// applies, so an approval can never widen into a blanket allow.
//
// The read-modify-write is serialized within the process so concurrent
// approvals never drop each other's rules, and the write itself is atomic
// (unpredictable temp name, fsync, rename) so a concurrent reader or another
// process never sees a torn policy file.
func AppendRule(path string, r Rule) error {
	if r.matchesEverything() {
		return fmt.Errorf("refusing a rule that matches every action")
	}
	appendRuleMu.Lock()
	defer appendRuleMu.Unlock()
	var pj policyJSON
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &pj); err != nil {
			return fmt.Errorf("policy file %s is not valid JSON: %w", path, err)
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	eff := "ask"
	switch r.Effect {
	case Allow:
		eff = "allow"
	case Deny:
		eff = "deny"
	}
	pj.Rules = append(pj.Rules, ruleJSON{Effect: eff, Tool: r.Tool, CommandPrefix: r.CommandPrefix,
		PathPrefix: r.PathPrefix, Host: r.Host})
	out, err := json.MarshalIndent(pj, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(path, append(out, '\n'), 0o600)
}
