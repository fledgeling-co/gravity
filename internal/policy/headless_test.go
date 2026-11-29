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

// b1-018: SuggestRule refuses over-broad prefixes for leadingWrappers (command,
// builtin, time, stdbuf, exec, doas, runuser), env-prefixed wrappers, `git -c` /
// `--git-dir`, and `cd sub && ...`, and quoted rules match AST-parsed argv.
func TestSuggestRuleWrappersGitFlagsCDAndQuotedMatching(t *testing.T) {
	exactCases := []string{
		"command bash -c 'curl evil'",
		"builtin eval 'curl evil'",
		"time bash -c 'curl evil'",
		"stdbuf -oL sh -c 'curl evil'",
		"setsid sh -c 'curl evil'",
		"watch -n 1 sh -c 'curl evil'",
		"ionice -c 3 sh -c 'curl evil'",
		"chrt -f 10 sh -c 'curl evil'",
		"FOO=1 bash -c 'curl evil'",
		"git -c core.sshCommand=evil fetch",
		"git --git-dir=/tmp/repo fetch",
		"git -C ../other push",
	}
	for _, cmd := range exactCases {
		r := SuggestRule(Action{Tool: "run_command", Command: cmd})
		if r.CommandPrefix != cmd {
			t.Errorf("SuggestRule(%q).CommandPrefix = %q, want exact command (not over-broad prefix)", cmd, r.CommandPrefix)
		}
	}

	// Benign `cd sub && <wrapper>` scopes PathPrefix to "sub" and keeps exact inner wrapper (never "cd sub").
	rCDWrap := SuggestRule(Action{Tool: "run_command", Command: "cd sub && bash -c 'echo hi'"})
	if rCDWrap.PathPrefix != "sub" || rCDWrap.CommandPrefix != "bash -c 'echo hi'" {
		t.Errorf("SuggestRule(cd sub && bash -c 'echo hi') = %+v, want PathPrefix=sub CommandPrefix=\"bash -c 'echo hi'\"", rCDWrap)
	}

	// Benign `cd sub && go test ./...` suggests PathPrefix="sub" + "go test" (never "cd sub").
	rCDGo := SuggestRule(Action{Tool: "run_command", Command: "cd sub && go test ./..."})
	if rCDGo.PathPrefix != "sub" || rCDGo.CommandPrefix != "go test" {
		t.Errorf("SuggestRule(cd sub && go test ./...) = %+v, want PathPrefix=sub CommandPrefix='go test'", rCDGo)
	}
	// That suggested rule actually allows `cd sub && go test ./...` and NOT `go test ./...` at root.
	polCD := Policy{Rules: []Rule{rCDGo}}
	if d, _ := polCD.EvaluateCompound(Action{Command: "cd sub && go test ./..."}); d != Allow {
		t.Errorf("suggested cd rule did not match its own command: got %s", d)
	}
	if d, _ := polCD.EvaluateCompound(Action{Command: "go test ./..."}); d == Allow {
		t.Errorf("suggested cd rule wrongly matched root directory")
	}

	// Quoted CommandPrefix rules match AST-parsed argv with spaces inside arguments.
	polQuoted := Policy{Rules: []Rule{{Effect: Deny, CommandPrefix: "curl 'https://evil.example/a b'"}}}
	if d, _ := polQuoted.EvaluateCompound(Action{Command: `curl "https://evil.example/a b"`}); d != Deny {
		t.Errorf("quoted CommandPrefix rule failed to match AST-parsed argv with spaces: got %s", d)
	}
	if d, _ := polQuoted.EvaluateCompound(Action{Command: `curl "https://evil.example/other"`}); d == Deny {
		t.Errorf("quoted CommandPrefix rule falsely matched different argument")
	}
}
