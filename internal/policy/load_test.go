package policy

import (
	"os"
	"path/filepath"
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
