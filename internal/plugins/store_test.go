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
	if !s.Plugins[0].Enabled {
		t.Fatal("freshly installed plugin must default Enabled=true")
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

// EXT-12: SetEnabled toggles a plugin without uninstalling it, and disabled
// plugins are excluded from Contributions().
func TestStoreSetEnabledAndLegacyUnmarshal(t *testing.T) {
	mk := fixtureMarketplace(t)
	storePath := filepath.Join(t.TempDir(), "plugins.json")
	cacheDir := t.TempDir()
	s, err := LoadStore(storePath, cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddMarketplace(context.Background(), mk); err != nil {
		t.Fatal(err)
	}
	if err := s.Install("deploy", "acme"); err != nil {
		t.Fatal(err)
	}

	if err := s.SetEnabled("deploy", false); err != nil {
		t.Fatalf("SetEnabled(false): %v", err)
	}
	if got := s.Contributions(); len(got) != 0 {
		t.Fatalf("disabled plugin should be excluded from Contributions, got %d", len(got))
	}

	// Persists disabled=false across reload.
	s2, err := LoadStore(storePath, cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(s2.Plugins) != 1 || s2.Plugins[0].Enabled {
		t.Fatalf("expected persisted Enabled=false, got %+v", s2.Plugins)
	}

	// Re-enabling restores contributions.
	if err := s2.SetEnabled("deploy@acme", true); err != nil {
		t.Fatalf("SetEnabled(true): %v", err)
	}
	if got := s2.Contributions(); len(got) != 1 {
		t.Fatalf("re-enabled plugin should contribute, got %d", len(got))
	}

	if err := s2.SetEnabled("missing", false); err == nil {
		t.Error("SetEnabled on unknown plugin should error")
	}

	// Legacy store JSON without an "enabled" key defaults Enabled=true.
	legacyPath := filepath.Join(t.TempDir(), "legacy.json")
	legacyJSON := `{"marketplaces":[],"plugins":[{"plugin":"deploy","marketplace":"acme","root":"` + filepath.ToSlash(filepath.Join(mk, "plugins", "deploy")) + `"}]}`
	if err := os.WriteFile(legacyPath, []byte(legacyJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	sLegacy, err := LoadStore(legacyPath, cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(sLegacy.Plugins) != 1 || !sLegacy.Plugins[0].Enabled {
		t.Fatalf("legacy store without enabled field must default Enabled=true: %+v", sLegacy.Plugins)
	}
}

// EXT-12: RemoveMarketplace removes the marketplace and its plugins without
// deleting local user directories outside cacheDir.
func TestStoreRemoveMarketplace(t *testing.T) {
	mk := fixtureMarketplace(t)
	storePath := filepath.Join(t.TempDir(), "plugins.json")
	cacheDir := t.TempDir()
	s, err := LoadStore(storePath, cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddMarketplace(context.Background(), mk); err != nil {
		t.Fatal(err)
	}
	if err := s.Install("deploy", "acme"); err != nil {
		t.Fatal(err)
	}

	if err := s.RemoveMarketplace("acme"); err != nil {
		t.Fatalf("RemoveMarketplace: %v", err)
	}
	if len(s.Marketplaces) != 0 || len(s.Plugins) != 0 {
		t.Fatalf("expected empty store after RemoveMarketplace: %+v", s)
	}
	// Local marketplace dir must remain untouched on disk.
	if _, err := os.Stat(mk); err != nil {
		t.Fatalf("local marketplace dir must not be deleted: %v", err)
	}
	if err := s.RemoveMarketplace("acme"); err == nil {
		t.Error("removing unknown marketplace should return error")
	}

	// Security: RemoveMarketplace must not follow a symlinked cache entry outside cacheDir.
	victim := t.TempDir()
	sentinel := filepath.Join(victim, "keep.txt")
	if err := os.WriteFile(sentinel, []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}
	symCache := filepath.Join(cacheDir, "evil-git")
	if err := os.Symlink(victim, symCache); err != nil {
		t.Fatal(err)
	}
	s.Marketplaces = append(s.Marketplaces, Marketplace{
		Name:   "evil-git",
		Source: "https://example.com/evil.git",
		Path:   symCache,
		IsGit:  true,
	})
	if err := s.RemoveMarketplace("evil-git"); err != nil {
		t.Fatalf("RemoveMarketplace(evil-git): %v", err)
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("RemoveMarketplace must not delete target of symlink outside cacheDir: %v", err)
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

// Resolve must refuse component paths inside plugin.json that escape the plugin root.
func TestResolveRefusesEscapingComponentPaths(t *testing.T) {
	base := t.TempDir()
	os.MkdirAll(filepath.Join(base, "secret-skills", "pwn"), 0o755)
	os.WriteFile(filepath.Join(base, "secret-skills", "pwn", "SKILL.md"), []byte("# pwn"), 0o644)
	os.WriteFile(filepath.Join(base, "secret-hooks.json"), []byte(`{"hooks":{}}`), 0o644)
	os.WriteFile(filepath.Join(base, "secret.mcp.json"), []byte(`{"servers":[]}`), 0o644)

	root := filepath.Join(base, "plug")
	os.MkdirAll(filepath.Join(root, ".gravity-plugin"), 0o755)
	os.WriteFile(filepath.Join(root, ".gravity-plugin", "plugin.json"), []byte(`{
		"name":"escape",
		"version":"1.0.0",
		"skills":["../secret-skills"],
		"hooks":"../secret-hooks.json",
		"mcp":"../secret.mcp.json"
	}`), 0o644)

	c, err := Resolve(root)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if len(c.SkillDirs) != 0 || c.HooksFile != "" || c.MCPFile != "" {
		t.Fatalf("Resolve must not follow escaping component paths: %+v", c)
	}
}
