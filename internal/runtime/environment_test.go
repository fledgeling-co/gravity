package runtime

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/loop"
	"github.com/fledgeling-co/gravity/internal/plugins"
)

// build a local marketplace with one plugin shipping a described skill and a
// required pre_tool hook, install it, and return the loaded store.
func fixtureStore(t *testing.T) *plugins.Store {
	t.Helper()
	mk := t.TempDir()
	os.MkdirAll(filepath.Join(mk, ".gravity-plugin"), 0o755)
	os.WriteFile(filepath.Join(mk, ".gravity-plugin", "marketplace.json"),
		[]byte(`{"name":"acme","plugins":[{"name":"deploy","source":"./plugins/deploy"}]}`), 0o644)
	root := filepath.Join(mk, "plugins", "deploy")
	os.MkdirAll(filepath.Join(root, ".gravity-plugin"), 0o755)
	os.WriteFile(filepath.Join(root, ".gravity-plugin", "plugin.json"),
		[]byte(`{"name":"deploy","version":"1.0.0","description":"deploy helpers"}`), 0o644)
	os.MkdirAll(filepath.Join(root, "skills", "ship"), 0o755)
	os.WriteFile(filepath.Join(root, "skills", "ship", "SKILL.md"),
		[]byte("---\nname: ship\ndescription: ship a release to production\n---\n# ship\n"), 0o644)
	os.MkdirAll(filepath.Join(root, "hooks"), 0o755)
	os.WriteFile(filepath.Join(root, "hooks", "hooks.json"),
		[]byte(`{"hooks":{"pre_tool":[{"command":"/usr/bin/true","required":true}]}}`), 0o644)
	os.WriteFile(filepath.Join(root, ".mcp.json"), []byte(`{"servers":[]}`), 0o644)

	s, err := plugins.LoadStore(filepath.Join(t.TempDir(), "plugins.json"), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddMarketplace(context.Background(), mk); err != nil {
		t.Fatal(err)
	}
	if err := s.Install("deploy", "acme"); err != nil {
		t.Fatal(err)
	}
	return s
}

// §15.2: an installed plugin's skill, hook and mcp file reach a run through the
// environment, and ApplyTo appends the skills section to the loop's first turn.
func TestAssembleEnvironment(t *testing.T) {
	store := fixtureStore(t)
	cwd := t.TempDir()
	env := AssembleEnvironment(context.Background(), cwd, filepath.Join(t.TempDir(), "mcp.json"), store, nil)
	defer env.Close()

	if len(env.Skills) == 0 {
		t.Fatal("expected the plugin's skill to be discovered")
	}
	if !strings.Contains(env.SkillsText, "ship a release to production") {
		t.Errorf("skills section missing the skill description:\n%s", env.SkillsText)
	}
	if env.Hooks == nil || !env.Hooks.Any() {
		t.Error("expected the plugin's hook to be registered")
	}

	l, err := AssembleLoop(cwd, nil, "sys", "m", loop.Budget{MaxTurns: 1})
	if err != nil {
		t.Fatal(err)
	}
	before := l.Instructions
	env.ApplyTo(l)
	if !strings.Contains(l.Instructions, "ship a release to production") {
		t.Error("ApplyTo did not append the skills section to the loop instructions")
	}
	if l.Hooks == nil || !l.Hooks.Any() {
		t.Error("ApplyTo did not attach the hooks")
	}
	if l.Instructions == before && before != "" {
		t.Error("instructions were not extended")
	}
}

// A nil store contributes nothing and AssembleEnvironment still returns a usable
// environment.
func TestAssembleEnvironmentNilStore(t *testing.T) {
	cwd := t.TempDir()
	env := AssembleEnvironment(context.Background(), cwd, filepath.Join(t.TempDir(), "mcp.json"), nil, nil)
	defer env.Close()
	if env.SkillsText != "" {
		t.Errorf("no plugins and no workspace skills should yield no skills section, got %q", env.SkillsText)
	}
	if len(env.MCPDispatch) != 0 {
		t.Errorf("no servers configured should yield no dispatch, got %d", len(env.MCPDispatch))
	}
	// ApplyTo on a loop must be a no-op that does not panic.
	l, _ := AssembleLoop(cwd, nil, "sys", "m", loop.Budget{MaxTurns: 1})
	env.ApplyTo(l)
}
