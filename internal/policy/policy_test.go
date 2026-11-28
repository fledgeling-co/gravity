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

// The classifier bypasses the security review flagged must stay closed.
func TestClassifierBypassesClosed(t *testing.T) {
	if IsReadOnly("ls\nrm -rf /") {
		t.Error("newline-chained command read as read-only (plan-mode bypass)")
	}
	if ok, _ := IsDestructive("ls\nrm -rf /"); !ok {
		t.Error("newline-chained rm -rf not caught")
	}
	for _, c := range []string{"rm --recursive --force /x", "rm -R /x", "git push --mirror", "git push +main"} {
		if ok, _ := IsDestructive(c); !ok {
			t.Errorf("%q should be destructive", c)
		}
	}
	if ok, _ := IsDestructive("rm -rf \"unterminated"); !ok {
		t.Error("unparseable command should fail toward destructive")
	}
	for _, c := range []string{"cat x | sh", "echo hi > f", "echo $(rm -rf /)", "ls && rm x"} {
		if IsReadOnly(c) {
			t.Errorf("%q should not be read-only", c)
		}
	}
}

// Deny rules must survive command obfuscation (wrapper, path, env, spacing).
func TestDenyRuleNotBypassable(t *testing.T) {
	p := Policy{Rules: []Rule{{Effect: Deny, CommandPrefix: "git push"}}}
	for _, c := range []string{
		"git push origin main",
		"git  push origin main",
		"/usr/bin/git push",
		"sudo git push",
		"VAR=x git push --force",
		"ls && git push",
		`sh -c "git push origin main"`,
		`bash -lc 'git push origin main'`,
		`eval "git push origin main"`,
	} {
		if d, _ := p.Evaluate(Action{Command: c}); d != Deny {
			t.Errorf("deny bypassed by %q: got %s", c, d)
		}
	}
	if d, _ := p.Evaluate(Action{Command: "github-cli status"}); d == Deny {
		t.Error("deny wrongly matched github-cli")
	}
}

// Round-2 hardening: wrappers, path binaries, flag variants.
func TestWrapperAndFlagBypassesClosed(t *testing.T) {
	destructive := []string{
		`sh -c "rm -rf /"`,
		"bash -lc 'rm -rf /tmp/x'",
		"xargs rm -rf",
		"nice -n 10 rm -rf /x",
		"timeout 5 rm -rf /x",
		"git push --force-with-lease",
		"git push origin :release", // delete refspec
		"git -C . push --force",
		"git -c a=b reset --hard",
		"git -C repo clean -fd",
		"git -C repo branch -D feature",
		"git rebase main",
		"git -C repo rebase origin/main",
		"git branch -d merged",
		"kill 1234", // any kill
		"killall node",
	}
	for _, c := range destructive {
		if ok, _ := IsDestructive(c); !ok {
			t.Errorf("%q should be destructive", c)
		}
	}
	// read-only must reject path-specified binaries and dangerous flags
	notRO := []string{
		"/bin/ls",
		"./ls",
		"git log --output=/etc/passwd",
		"git diff --ext-diff",
		"sudo ls",
	}
	for _, c := range notRO {
		if IsReadOnly(c) {
			t.Errorf("%q should not be read-only", c)
		}
	}
	// plain safe commands still read-only
	for _, c := range []string{"ls", "git status", "cat x"} {
		if !IsReadOnly(c) {
			t.Errorf("%q should be read-only", c)
		}
	}
}

// POL-7: Mode.PermitCommand integrates compound AST precision with mode gates.
func TestModePermitCommandCompound(t *testing.T) {
	pol := Policy{Rules: []Rule{
		{Effect: Allow, CommandPrefix: "git"},
		{Effect: Deny, CommandPrefix: "git push"},
	}}
	if got := ModeAsk.PermitCommand(pol, Action{Command: "cd apps/web && git status"}); got != Allow {
		t.Errorf("ModeAsk.PermitCommand(cd apps/web && git status) = %s, want allow", got)
	}
	if got := ModeAuto.PermitCommand(pol, Action{Command: "cd apps/web && git push origin main"}); got != Deny {
		t.Errorf("ModeAuto.PermitCommand(denied git push) = %s, want deny", got)
	}
	if got := ModeAuto.PermitCommand(pol, Action{Command: "cd apps/web && rm -rf /"}); got != Ask {
		t.Errorf("ModeAuto.PermitCommand(destructive rm -rf) = %s, want ask", got)
	}
	if got := ModePlan.PermitCommand(Policy{}, Action{Command: "cd apps/web && git diff"}); got != Allow {
		t.Errorf("ModePlan.PermitCommand(benign cd + read-only) = %s, want allow", got)
	}
	if got := ModePlan.PermitCommand(Policy{}, Action{Command: "cd .. && git diff"}); got != Deny {
		t.Errorf("ModePlan.PermitCommand(escaping cd) = %s, want deny", got)
	}
}
