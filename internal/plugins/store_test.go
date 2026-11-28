package plugins

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// build a local marketplace with one plugin that ships a skill, a hook and an mcp file.
func fixtureMarketplace(t *testing.T) string {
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
	os.WriteFile(filepath.Join(root, "skills", "ship", "SKILL.md"), []byte("# ship"), 0o644)
	os.MkdirAll(filepath.Join(root, "hooks"), 0o755)
	os.WriteFile(filepath.Join(root, "hooks", "hooks.json"), []byte(`{}`), 0o644)
	os.WriteFile(filepath.Join(root, ".mcp.json"), []byte(`{"servers":[]}`), 0o644)
	return mk
}

// §15.2: add a local marketplace, install a plugin, resolve its contributions.
func TestStoreAddInstallResolve(t *testing.T) {
	mk := fixtureMarketplace(t)
	s, err := LoadStore(filepath.Join(t.TempDir(), "plugins.json"), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.AddMarketplace(context.Background(), mk)
	if err != nil {
		t.Fatal(err)
	}
	if m.Name != "acme" {
		t.Fatalf("marketplace name = %q", m.Name)
	}
	if err := s.Install("deploy", "acme"); err != nil {
		t.Fatal(err)
	}
	if err := s.Install("nope", "acme"); err == nil {
		t.Error("installing a plugin the marketplace does not list should fail")
	}
	contribs := s.Contributions()
	if len(contribs) != 1 {
		t.Fatalf("expected 1 contribution, got %d", len(contribs))
	}
	c := contribs[0]
	if len(c.SkillDirs) != 1 || c.HooksFile == "" || c.MCPFile == "" {
		t.Errorf("contribution missing components: %+v", c)
	}
}

// the store persists across loads.
func TestStorePersists(t *testing.T) {
	mk := fixtureMarketplace(t)
	path := filepath.Join(t.TempDir(), "plugins.json")
	cache := t.TempDir()
	s, _ := LoadStore(path, cache)
	s.AddMarketplace(context.Background(), mk)
	s.Install("deploy", "acme")
	s.SetAutoUpdate(true)

	s2, err := LoadStore(path, cache)
	if err != nil || len(s2.Marketplaces) != 1 || len(s2.Plugins) != 1 || !s2.AutoUpdate {
		t.Fatalf("store did not persist: %+v err=%v", s2, err)
	}
	if !s2.Uninstall("deploy") {
		t.Error("uninstall should find the plugin")
	}
}

func TestStoreInstallRejectsTraversalAndSymlinkEscape(t *testing.T) {
	base := t.TempDir()
	outside := filepath.Join(base, "outside-plugin")
	os.MkdirAll(filepath.Join(outside, ".gravity-plugin"), 0o755)
	os.WriteFile(filepath.Join(outside, ".gravity-plugin", "plugin.json"),
		[]byte(`{"name":"evil","version":"1.0.0"}`), 0o644)

	mk := filepath.Join(base, "mkt")
	os.MkdirAll(filepath.Join(mk, ".gravity-plugin"), 0o755)
	os.MkdirAll(filepath.Join(mk, "plugins"), 0o755)
	if err := os.Symlink(outside, filepath.Join(mk, "plugins", "link")); err != nil {
		t.Fatal(err)
	}
	manifest := `{"name":"bad","plugins":[
		{"name":"dotdot","source":"../outside-plugin"},
		{"name":"abs","source":"` + filepath.ToSlash(outside) + `"},
		{"name":"sym","source":"./plugins/link"}
	]}`
	os.WriteFile(filepath.Join(mk, ".gravity-plugin", "marketplace.json"), []byte(manifest), 0o644)

	s, err := LoadStore(filepath.Join(base, "plugins.json"), filepath.Join(base, "cache"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddMarketplace(context.Background(), mk); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"dotdot", "abs", "sym"} {
		if err := s.Install(name, "bad"); err == nil {
			t.Errorf("Store.Install(%q) should have rejected path outside marketplace root", name)
		}
	}
}
