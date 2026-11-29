package policy

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestLoadFileAndOnlyRestrictions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "policy.json")
	os.WriteFile(path, []byte(`{"rules":[{"effect":"deny","command_prefix":"curl"},{"effect":"allow","command_prefix":"ls"},{"effect":"allow"}]}`), 0o644)
	p, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// the match-everything allow is dropped by the loader
	for _, r := range p.Rules {
		if r.Effect == Allow && r.matchesEverything() {
			t.Error("a match-everything allow must be dropped by the loader")
		}
	}
	// OnlyRestrictions drops the remaining allow (repo = untrusted)
	restricted := OnlyRestrictions(p)
	for _, r := range restricted.Rules {
		if r.Effect == Allow {
			t.Error("OnlyRestrictions must drop every allow rule (repo narrows user)")
		}
	}
	if len(restricted.Rules) != 1 { // only the curl deny survives
		t.Errorf("expected 1 restriction rule, got %d", len(restricted.Rules))
	}
	// a missing file is an empty policy, not an error
	if _, err := LoadFile(filepath.Join(dir, "absent.json")); err != nil {
		t.Errorf("missing file should be empty policy: %v", err)
	}
}

// b1-014: whitespace CommandPrefix blanket allows are rejected; unknown effects
// return an error while preserving valid Deny rules and failing closed; Merge
// preserves repo Ask rules and Ask beats Allow; Deny/Ask pathMatches is
// case-insensitive while Allow pathMatches stays exact; AppendRule uses atomic
// random temp files.
func TestLoadFileWhitespaceUnknownEffectAskPrecedenceAndCaseSensitivity(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "policy.json")

	// 1. Whitespace-only CommandPrefix Allow must be dropped by LoadFile, refused by AppendRule,
	// and never match even if constructed directly in memory.
	if err := os.WriteFile(path, []byte(`{"rules":[{"effect":"allow","command_prefix":"   "},{"effect":"deny","command_prefix":"curl"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := LoadFile(path)
	if err != nil {
		t.Fatalf("LoadFile valid rules: %v", err)
	}
	if len(p.Rules) != 1 || p.Rules[0].Effect != Deny {
		t.Fatalf("whitespace allow rule was not dropped: %+v", p.Rules)
	}
	if err := AppendRule(path, Rule{Effect: Allow, CommandPrefix: "   "}); err == nil {
		t.Fatal("AppendRule accepted whitespace-only CommandPrefix")
	}
	directWS := Policy{Rules: []Rule{{Effect: Allow, CommandPrefix: "   "}}}
	if d, matched := directWS.Evaluate(Action{Command: "ls"}); d == Allow || matched {
		t.Fatalf("in-memory whitespace CommandPrefix matched: (%s, %v)", d, matched)
	}

	// 2. Unknown effect string returns an error AND preserves valid Deny rules (fail closed).
	typoPath := filepath.Join(dir, "typo.json")
	if err := os.WriteFile(typoPath, []byte(`{"rules":[{"effect":"deny","command_prefix":"curl"},{"effect":"denyy","command_prefix":"rm"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	tp, terr := LoadFile(typoPath)
	if terr == nil {
		t.Fatal("LoadFile should return an error on unknown effect 'denyy'")
	}
	if d, _ := tp.Evaluate(Action{Command: "curl https://evil.example"}); d != Deny {
		t.Errorf("valid Deny rule lost alongside unknown effect: got %s, want Deny", d)
	}
	if d := ModeAuto.PermitCommand(tp, Action{Command: "rm file.txt"}); d != Ask {
		t.Errorf("unknown effect rule should fail closed to Ask in ModeAuto, got %s", d)
	}

	// 3. Merge preserves repo Ask rules and Deny > Ask > Allow in evalArgv + PermitCommand.
	userPol := Policy{Rules: []Rule{{Effect: Allow, CommandPrefix: "git"}}}
	repoPol := Policy{Rules: []Rule{
		{Effect: Allow, CommandPrefix: "curl"},
		{Effect: Ask, CommandPrefix: "git push"},
	}}
	merged := Merge(userPol, OnlyRestrictions(repoPol))
	if d, matched := merged.Evaluate(Action{Command: "git push origin main"}); d != Ask || !matched {
		t.Fatalf("repo Ask rule did not beat user Allow: (%s, %v)", d, matched)
	}
	if d := ModeAuto.PermitCommand(merged, Action{Command: "git push origin main"}); d != Ask {
		t.Fatalf("ModeAuto.PermitCommand let Allow/Auto bypass repo Ask rule: got %s, want Ask", d)
	}
	if d, _ := merged.Evaluate(Action{Command: "git status"}); d != Allow {
		t.Errorf("unrelated git status should still allow: got %s", d)
	}

	// 4. Case sensitivity: Deny/Ask match case-insensitively (APFS safety), while
	// Allow stays case-sensitive so it never widens access on Linux.
	allowDocs := Policy{Rules: []Rule{{Effect: Allow, CommandPrefix: "cat", PathPrefix: "docs"}}}
	if d, _ := allowDocs.Evaluate(Action{Command: "cd docs && cat readme.md"}); d != Allow {
		t.Errorf("exact-case Allow PathPrefix failed: got %s", d)
	}
	if d, _ := allowDocs.Evaluate(Action{Command: "cd DOCS && cat secret.md"}); d == Allow {
		t.Errorf("Allow PathPrefix widened across case boundary on DOCS")
	}

	// 5. AppendRule writes atomically without leaving predictable path+".tmp".
	appendPath := filepath.Join(dir, "append.json")
	if err := AppendRule(appendPath, Rule{Effect: Allow, CommandPrefix: "go test"}); err != nil {
		t.Fatalf("AppendRule: %v", err)
	}
	if _, err := os.Stat(appendPath + ".tmp"); !os.IsNotExist(err) {
		t.Error("AppendRule left predictable .tmp file behind")
	}
	loaded, err := LoadFile(appendPath)
	if err != nil || len(loaded.Rules) != 1 || loaded.Rules[0].CommandPrefix != "go test" {
		t.Fatalf("AppendRule round-trip wrong: rules=%+v err=%v", loaded.Rules, err)
	}
}

// TestAppendRuleConcurrentIsAtomicAndLossless: concurrent approvals appending
// allow rules must all land, the file must always parse, and no temp file
// (predictable path+".tmp" or otherwise) may be left in the directory (b8-012).
func TestAppendRuleConcurrentIsAtomicAndLossless(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "policy.json")
	const n = 24
	var wg sync.WaitGroup
	errc := make(chan error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errc <- AppendRule(path, Rule{Effect: Allow, CommandPrefix: fmt.Sprintf("cmd-%02d", i)})
		}(i)
	}
	wg.Wait()
	close(errc)
	for err := range errc {
		if err != nil {
			t.Fatalf("AppendRule: %v", err)
		}
	}
	p, err := LoadFile(path)
	if err != nil {
		t.Fatalf("policy file corrupt after concurrent appends: %v", err)
	}
	seen := map[string]bool{}
	for _, r := range p.Rules {
		seen[r.CommandPrefix] = true
	}
	for i := 0; i < n; i++ {
		if want := fmt.Sprintf("cmd-%02d", i); !seen[want] {
			t.Errorf("rule %q lost by a concurrent AppendRule", want)
		}
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 1 || ents[0].Name() != "policy.json" {
		names := make([]string, 0, len(ents))
		for _, e := range ents {
			names = append(names, e.Name())
		}
		t.Fatalf("directory holds %v, want only policy.json (temp file leaked)", names)
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("policy file perm = %v, want 0600", fi.Mode().Perm())
	}
}
