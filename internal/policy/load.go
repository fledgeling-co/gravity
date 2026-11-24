package policy

import (
	"encoding/json"
	"os"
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
	for _, r := range pj.Rules {
		eff := Ask
		switch r.Effect {
		case "allow":
			eff = Allow
		case "deny":
			eff = Deny
		}
		p.Rules = append(p.Rules, Rule{
			Effect: eff, Tool: r.Tool, CommandPrefix: r.CommandPrefix,
			PathPrefix: r.PathPrefix, Host: r.Host,
		})
	}
	return p, nil
}
