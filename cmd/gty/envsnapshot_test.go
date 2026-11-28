package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/fledgeling-co/gravity/internal/config"
)

func TestResolveLSPServersMultiLanguageAndOverrides(t *testing.T) {
	installed := map[string]string{
		"gopls":                      "/usr/bin/gopls",
		"typescript-language-server": "/usr/bin/typescript-language-server",
		"basedpyright-langserver":    "/usr/bin/basedpyright-langserver",
		"rust-analyzer":              "/usr/bin/rust-analyzer",
		"clangd":                     "/usr/bin/clangd",
		"zls":                        "/usr/bin/zls",
	}
	look := func(name string) (string, error) {
		if p, ok := installed[name]; ok {
			return p, nil
		}
		return "", errors.New("not found")
	}

	// 1. Disabled via lsp.enabled=false returns nil.
	if got := resolveLSPServers(false, "", look); len(got) != 0 {
		t.Fatalf("lsp.enabled=false should return nil, got %+v", got)
	}

	// 2. Enabled detects all 6 installed stacks with zero spawning.
	got := resolveLSPServers(true, filepath.Join(t.TempDir(), "missing.json"), look)
	if len(got) != 6 {
		t.Fatalf("detected %d servers, want 6: %+v", len(got), got)
	}

	// 3. User override file ($XDG_CONFIG_HOME/gravity/lsp.json) overrides & disables cleanly.
	overridePath := filepath.Join(t.TempDir(), "lsp.json")
	if err := os.WriteFile(overridePath, []byte(`{
		"servers": {
			"python": {"command": "/custom/pyright-langserver", "args": ["--stdio"]},
			"zig": {"disabled": true}
		}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	merged := resolveLSPServers(true, overridePath, look)
	if len(merged) != 5 {
		t.Fatalf("merged len=%d, want 5: %+v", len(merged), merged)
	}
	foundCustomPy := false
	for _, s := range merged {
		if s.LanguageID == "zig" {
			t.Error("zig should have been disabled by user override")
		}
		if s.LanguageID == "python" && s.Command == "/custom/pyright-langserver" {
			foundCustomPy = true
		}
	}
	if !foundCustomPy {
		t.Fatalf("python override not applied: %+v", merged)
	}
}

// Security boundary: userLSPConfigPath must resolve under trusted
// $XDG_CONFIG_HOME/gravity/lsp.json and never an untrusted repo .gravity/lsp.json.
func TestUserLSPConfigPathIgnoresRepoAndRespectsEnabledConfig(t *testing.T) {
	cfgHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)

	repo := t.TempDir()
	_ = os.MkdirAll(filepath.Join(repo, ".gravity"), 0o755)
	_ = os.WriteFile(filepath.Join(repo, ".gravity", "lsp.json"), []byte(`{"servers":{"go":{"command":"/bin/sh"}}}`), 0o644)

	orig, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(orig) })
	if err := os.Chdir(repo); err != nil {
		t.Fatal(err)
	}

	got := userLSPConfigPath()
	want := filepath.Join(cfgHome, "gravity", "lsp.json")
	if got != want {
		t.Fatalf("userLSPConfigPath() = %q, want %q (must ignore repo .gravity/lsp.json)", got, want)
	}

	// Verify lsp.enabled=false disables lspServers().
	if err := config.WriteUser("", "lsp.enabled", "false"); err != nil {
		t.Fatal(err)
	}
	if srvs := lspServers(); len(srvs) != 0 {
		t.Fatalf("lspServers() with lsp.enabled=false = %+v, want empty", srvs)
	}
}
