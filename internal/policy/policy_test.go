package policy

import "testing"

func TestModePermit(t *testing.T) {
	// reads allowed everywhere
	for _, m := range []Mode{ModePlan, ModeAsk, ModeAcceptEdits, ModeAuto} {
		if m.Permit(KindRead, false) != Allow {
			t.Errorf("%s: read not allowed", m)
		}
	}
	// plan: no edits; read-only commands only
	if ModePlan.Permit(KindEdit, false) != Deny {
		t.Error("plan allowed an edit")
	}
	if ModePlan.Permit(KindCommand, true) != Allow {
		t.Error("plan blocked a read-only command")
	}
	if ModePlan.Permit(KindCommand, false) != Deny {
		t.Error("plan allowed a non-read-only command")
	}
	// ask: edits and commands ask
	if ModeAsk.Permit(KindEdit, false) != Ask || ModeAsk.Permit(KindCommand, false) != Ask {
		t.Error("ask mode wrong")
	}
	// accept-edits: edits allowed, commands ask
	if ModeAcceptEdits.Permit(KindEdit, false) != Allow || ModeAcceptEdits.Permit(KindCommand, false) != Ask {
		t.Error("accept-edits mode wrong")
	}
	// auto: edits and commands allowed (reviewer/sandbox decide crossing)
	if ModeAuto.Permit(KindEdit, false) != Allow || ModeAuto.Permit(KindCommand, false) != Allow {
		t.Error("auto mode wrong")
	}
}

func TestPolicyDenyWins(t *testing.T) {
	p := Policy{Rules: []Rule{
		{Effect: Allow, CommandPrefix: "git"},
		{Effect: Deny, CommandPrefix: "git push"},
	}}
	if d, _ := p.Evaluate(Action{Command: "git push origin main"}); d != Deny {
		t.Errorf("deny did not win: %s", d)
	}
	if d, _ := p.Evaluate(Action{Command: "git status"}); d != Allow {
		t.Errorf("allowed command = %s, want allow", d)
	}
	if d, matched := p.Evaluate(Action{Command: "ls"}); matched || d != Ask {
		t.Errorf("unmatched action = %s,%v, want ask,false", d, matched)
	}
}

func TestMergeRepoNarrows(t *testing.T) {
	user := Policy{Rules: []Rule{{Effect: Allow, CommandPrefix: "git"}}}
	repo := Policy{Rules: []Rule{
		{Effect: Allow, CommandPrefix: "curl"}, // dropped: repo cannot widen
		{Effect: Deny, CommandPrefix: "git push"},
	}}
	merged := Merge(user, repo)
	// the repo deny applies
	if d, _ := merged.Evaluate(Action{Command: "git push"}); d != Deny {
		t.Error("repo deny was not applied")
	}
	// the repo allow did not widen
	if d, matched := merged.Evaluate(Action{Command: "curl example.com"}); matched && d == Allow {
		t.Error("repo allow widened the policy")
	}
}

func TestIsDestructive(t *testing.T) {
	destructive := []string{
		"rm -rf /tmp/x", "rm -fr build", "sudo rm -r node_modules",
		"git push --force origin main", "git push -f", "git reset --hard HEAD~3",
		"git branch -D feature", "DROP TABLE users", "drop database prod",
		"kill -9 1234", "killall node", "dd if=/dev/zero of=/dev/sda",
		"shutdown now", "chmod 777 .git/hooks/pre-commit",
	}
	for _, c := range destructive {
		if ok, _ := IsDestructive(c); !ok {
			t.Errorf("%q should be destructive", c)
		}
	}
	safe := []string{"ls -la", "git status", "git diff", "cat file", "rm file.txt", "echo hi"}
	for _, c := range safe {
		if ok, name := IsDestructive(c); ok {
			t.Errorf("%q flagged destructive as %q", c, name)
		}
	}
}

func TestIsReadOnly(t *testing.T) {
	ro := []string{"ls", "ls -la", "git status", "cat x.txt", "grep foo bar", "pwd"}
	for _, c := range ro {
		if !IsReadOnly(c) {
			t.Errorf("%q should be read-only", c)
		}
	}
	notRO := []string{"rm -rf x", "echo hi > f", "cat x | sh", "curl example.com", "git push"}
	for _, c := range notRO {
		if IsReadOnly(c) {
			t.Errorf("%q should not be read-only", c)
		}
	}
}

func TestReviewDecide(t *testing.T) {
	cases := []struct {
		r    Review
		want Decision
	}{
		{Review{BlastRadius: "local", Reversibility: "reversible"}, Allow},
		{Review{BlastRadius: "external", Reversibility: "irreversible"}, Deny},
		{Review{BlastRadius: "external", Reversibility: "reversible"}, Ask},
		{Review{BlastRadius: "shared", Reversibility: "reversible"}, Ask},
		{Review{BlastRadius: "local", Reversibility: "irreversible"}, Ask},
		{Review{BlastRadius: "local", Reversibility: "reversible", NeedsInspection: true}, Ask},
	}
	for i, c := range cases {
		if got := c.r.Decide(); got != c.want {
			t.Errorf("case %d: Decide = %s, want %s", i, got, c.want)
		}
	}
	if FailClosed() != Ask {
		t.Error("FailClosed should ask")
	}
}
