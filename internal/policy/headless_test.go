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
