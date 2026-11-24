package policy

import (
	"strings"
	"testing"
)

// POL-2: headless maps Ask to needs_approval with a suggested rule.
func TestHeadlessDecide(t *testing.T) {
	if r := HeadlessDecide(Allow, Action{Command: "ls"}); r.Outcome != "proceed" {
		t.Errorf("allow → %s", r.Outcome)
	}
	if r := HeadlessDecide(Deny, Action{Command: "rm -rf /"}); r.Outcome != "error" {
		t.Errorf("deny → %s", r.Outcome)
	}
	r := HeadlessDecide(Ask, Action{Command: "npm run build --prod"})
	if r.Outcome != "needs_approval" {
		t.Fatalf("ask → %s, want needs_approval", r.Outcome)
	}
	if r.SuggestedRule.Effect != Allow || r.SuggestedRule.CommandPrefix != "npm run" {
		t.Errorf("suggested rule = %+v", r.SuggestedRule)
	}
}

func TestSuggestRule(t *testing.T) {
	if r := SuggestRule(Action{Tool: "delegate"}); r.Tool != "delegate" {
		t.Error("tool rule")
	}
	if r := SuggestRule(Action{Path: "/etc"}); r.PathPrefix != "/etc" {
		t.Error("path rule")
	}
}

// POL-5: the truncation notice names the hidden bytes.
func TestTruncationNotice(t *testing.T) {
	if TruncationNotice(0) != "" {
		t.Error("no hidden bytes → no notice")
	}
	n := TruncationNotice(2048)
	if !strings.Contains(n, "2048") || !strings.Contains(n, "unverified") {
		t.Errorf("notice = %q", n)
	}
}

func TestSuggestRuleNotOverBroad(t *testing.T) {
	// a shell wrapper gets the exact command, not a 2-token prefix
	r := SuggestRule(Action{Tool: "run_command", Command: "bash -c 'rm -rf /'"})
	if r.CommandPrefix != "bash -c 'rm -rf /'" {
		t.Errorf("a shell wrapper should suggest the exact command, got %q", r.CommandPrefix)
	}
	// a path-scoped tool suggests tool+path, not a bare tool allow
	r = SuggestRule(Action{Tool: "write_to_file", Path: "src/a.go"})
	if r.Tool == "" || r.PathPrefix == "" {
		t.Errorf("a path-scoped tool should suggest tool+path, got %+v", r)
	}
	// an ordinary command still gets a bounded prefix
	r = SuggestRule(Action{Tool: "run_command", Command: "go test ./..."})
	if r.CommandPrefix != "go test" {
		t.Errorf("an ordinary command should suggest a 2-token prefix, got %q", r.CommandPrefix)
	}
}
