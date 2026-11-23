package ext

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// LoadHooksInto registers required and advisory hooks from a hook file, and
// rejects an unknown event name so a typo is caught rather than never firing.
func TestLoadHooksInto(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hooks.json")
	os.WriteFile(path, []byte(`{"hooks":{"pre_tool":[{"command":"/usr/bin/true","required":true}],"post_tool":[{"command":"/usr/bin/true"}]}}`), 0o644)

	h := NewHooks()
	if err := LoadHooksInto(h, path); err != nil {
		t.Fatal(err)
	}
	if !h.Any() {
		t.Fatal("expected hooks to be registered")
	}
	// pre_tool runs and the required hook (exit 0) allows.
	if d := h.Run(context.Background(), PreTool, HookInput{Event: PreTool}); d.Blocked {
		t.Errorf("a zero-exit required hook should allow: %+v", d)
	}

	bad := filepath.Join(dir, "bad.json")
	os.WriteFile(bad, []byte(`{"hooks":{"not_an_event":[{"command":"x"}]}}`), 0o644)
	if err := LoadHooksInto(NewHooks(), bad); err == nil {
		t.Error("an unknown event name should be rejected")
	}

	// a missing file is not an error.
	if err := LoadHooksInto(NewHooks(), filepath.Join(dir, "absent.json")); err != nil {
		t.Errorf("a missing hook file should be a no-op, got %v", err)
	}
}

// A required hook whose command cannot start fails CLOSED (blocks), proving a
// security gate cannot be removed by deleting its file.
func TestRequiredHookFailsClosed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hooks.json")
	os.WriteFile(path, []byte(`{"hooks":{"pre_tool":[{"command":"/nonexistent/gate","required":true}]}}`), 0o644)
	h := NewHooks()
	if err := LoadHooksInto(h, path); err != nil {
		t.Fatal(err)
	}
	if d := h.Run(context.Background(), PreTool, HookInput{Event: PreTool}); !d.Blocked {
		t.Errorf("a required hook that cannot start must block (fail closed): %+v", d)
	}
}

// skillDescription reads the front-matter description; FormatSkills renders it.
func TestSkillDescriptionAndFormat(t *testing.T) {
	dir := t.TempDir()
	sk := filepath.Join(dir, "deploy")
	os.MkdirAll(sk, 0o755)
	os.WriteFile(filepath.Join(sk, "SKILL.md"),
		[]byte("---\nname: deploy\ndescription: deploy a service to prod\n---\n# deploy\n"), 0o644)
	// a second skill with no front matter falls back to the first prose line.
	sk2 := filepath.Join(dir, "lint")
	os.MkdirAll(sk2, 0o755)
	os.WriteFile(filepath.Join(sk2, "SKILL.md"), []byte("# lint\n\nRun the linters and fix findings.\n"), 0o644)

	skills := DiscoverSkills([]string{dir})
	if len(skills) != 2 {
		t.Fatalf("expected 2 skills, got %d", len(skills))
	}
	byName := map[string]Skill{}
	for _, s := range skills {
		byName[s.Name] = s
	}
	if byName["deploy"].Description != "deploy a service to prod" {
		t.Errorf("front-matter description = %q", byName["deploy"].Description)
	}
	if byName["lint"].Description != "Run the linters and fix findings." {
		t.Errorf("fallback description = %q", byName["lint"].Description)
	}

	text := FormatSkills(skills)
	if !strings.Contains(text, "deploy a service to prod") || !strings.Contains(text, "## Available skills") {
		t.Errorf("FormatSkills missing content:\n%s", text)
	}
	if FormatSkills(nil) != "" {
		t.Error("no skills should render as an empty section")
	}
}
