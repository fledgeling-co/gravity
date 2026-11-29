package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// CLI-8: config lives under XDG.
func TestConfigDirXDG(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/tmp/xdg")
	if ConfigDir() != "/tmp/xdg/gravity" {
		t.Errorf("ConfigDir = %q", ConfigDir())
	}
	if !strings.HasSuffix(ConfigurationsDir(), "/gravity/configurations") {
		t.Errorf("ConfigurationsDir = %q", ConfigurationsDir())
	}
	if RepoOverrideDir("/repo") != "/repo/.gravity" {
		t.Errorf("RepoOverrideDir = %q", RepoOverrideDir("/repo"))
	}
}

// CFG-2: a configuration round-trips through its file.
func TestConfigurationRoundTrip(t *testing.T) {
	c := Configuration{
		Name:    "work",
		Account: "acct-1",
		Model:   "gemini-4-pro",
		Settings: map[string]string{
			"thinking.level": "high",
			"theme":          "dark",
		},
	}
	data, err := c.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseConfiguration("work", data)
	if err != nil {
		t.Fatal(err)
	}
	if got.Account != "acct-1" || got.Model != "gemini-4-pro" ||
		got.Settings["thinking.level"] != "high" || got.Settings["theme"] != "dark" {
		t.Errorf("round trip lost data: %+v", got)
	}
}

// SEC-1: a secret-shaped value is refused on write, so no config file holds one.
func TestConfigurationRefusesSecret(t *testing.T) {
	c := Configuration{Name: "x", Settings: map[string]string{
		"model.default": "AIzaSyB1234567890abcdefghijklmnopqrstuvwx",
	}}
	if _, err := c.Marshal(); err == nil {
		t.Fatal("a secret-shaped value must be refused (SEC-1)")
	}
}

// CFG-2: create, list, activate.
func TestConfigurationsLifecycle(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)

	if ActiveConfigurationName() != "default" {
		t.Errorf("default active name wrong: %q", ActiveConfigurationName())
	}
	if err := CreateConfiguration("prod"); err != nil {
		t.Fatal(err)
	}
	if err := CreateConfiguration("prod"); err == nil {
		t.Error("creating an existing configuration should fail")
	}
	names, err := ListConfigurations()
	if err != nil || len(names) != 1 || names[0] != "prod" {
		t.Fatalf("list = %v err=%v", names, err)
	}
	if err := ActivateConfiguration("nope"); err == nil {
		t.Error("activating a missing configuration should fail")
	}
	if err := ActivateConfiguration("prod"); err != nil {
		t.Fatal(err)
	}
	if ActiveConfigurationName() != "prod" {
		t.Errorf("active = %q, want prod", ActiveConfigurationName())
	}
	if _, err := os.Stat(filepath.Join(ConfigurationsDir(), "prod.yaml")); err != nil {
		t.Errorf("configuration file not written: %v", err)
	}
}

// CFG-2: a configuration applies its settings to a resolver.
func TestConfigurationApplyTo(t *testing.T) {
	c := Configuration{Name: "x", Settings: map[string]string{"thinking.level": "low"}}
	r := New().WithEnv(func(string) string { return "" })
	if err := c.ApplyTo(r); err != nil {
		t.Fatal(err)
	}
	if v, _ := r.Get("thinking.level"); v != "low" {
		t.Errorf("applied value = %q", v)
	}
}

func TestInvalidConfigName(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	for _, n := range []string{"", "../etc", "../../tmp/evil", "a/b", "a.b", "bad\nname", "bad\x00name", "bad\rname", "bad\tname", " lead", "trail "} {
		if err := CreateConfiguration(n); err == nil {
			t.Errorf("CreateConfiguration(%q) should be rejected", n)
		}
		if err := (Configuration{Name: n, Settings: map[string]string{}}).Save(); err == nil {
			t.Errorf("Save(%q) should be rejected", n)
		}
		if _, err := LoadConfiguration(n); err == nil {
			t.Errorf("LoadConfiguration(%q) should be rejected", n)
		}
		if err := ActivateConfiguration(n); err == nil {
			t.Errorf("ActivateConfiguration(%q) should be rejected", n)
		}
	}
	// Traversal written into active_config must fall back to default.
	if err := os.MkdirAll(ConfigDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(activePath(), []byte("../../tmp/evil\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ActiveConfigurationName(); got != "default" {
		t.Errorf("ActiveConfigurationName with traversal = %q, want default", got)
	}
}

// b4-007: YAML quoting escapes backslashes/newlines, validValue rejects CR/LF/NUL,
// and repo settings.yaml reads/writes enforce symlink containment inside repoRoot.
func TestConfigYAMLInjectionAndRepoSymlinkContainment(t *testing.T) {
	// Newline injection rejected by Set/SetRepoChecked/Marshal.
	r := New().WithEnv(noEnv)
	for _, bad := range []string{"foo\npermission.mode: auto\n#", "foo\rbar", "foo\x00bar"} {
		if err := r.Set("model.default", bad); err == nil {
			t.Errorf("Set accepted newline/control value %q", bad)
		}
		if err := r.SetRepoChecked("model.default", bad); err == nil {
			t.Errorf("SetRepoChecked accepted newline/control value %q", bad)
		}
		if _, err := (Configuration{Name: "x", Model: bad, Settings: map[string]string{}}).Marshal(); err == nil {
			t.Errorf("Marshal accepted newline/control value %q", bad)
		}
	}

	// Backslash + quotes round-trip safely through quoteYAML/unquoteYAML.
	for _, sample := range []string{`plain`, `a\b`, `say "hi"`, `c:\path\to\"file"`} {
		q := quoteYAML(sample)
		if got := unquoteYAML(q); got != sample {
			t.Errorf("unquoteYAML(quoteYAML(%q)) = %q (quoted=%q)", sample, got, q)
		}
	}
	// Even direct quoteYAML on newline produces a single line.
	if q := quoteYAML("a\nb: c"); strings.ContainsAny(q, "\r\n") {
		t.Errorf("quoteYAML emitted raw newline: %q", q)
	}

	// Repo symlink escape on .gravity/settings.yaml must be blocked for both read and write.
	outside := t.TempDir()
	victim := filepath.Join(outside, "victim.yaml")
	if err := os.WriteFile(victim, []byte("theme: dark\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".gravity"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victim, filepath.Join(repo, ".gravity", "settings.yaml")); err != nil {
		t.Fatal(err)
	}
	loaded, problems := Load(repo, "")
	if len(problems) == 0 {
		t.Fatal("Load must report error for symlinked .gravity/settings.yaml escaping repo")
	}
	if v, _ := loaded.Get("theme"); v != "auto" {
		t.Errorf("Load followed escaping repo symlink: theme=%q", v)
	}
	if err := WriteRepo(repo, "theme", "light"); err == nil {
		t.Fatal("WriteRepo must refuse symlinked .gravity/settings.yaml")
	}
	gotVictim, _ := os.ReadFile(victim)
	if string(gotVictim) != "theme: dark\n" {
		t.Fatalf("WriteRepo overwrote symlink target outside repo: %q", string(gotVictim))
	}

	// Symlinked .gravity directory escaping repo must also be refused.
	repo2 := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(repo2, ".gravity")); err != nil {
		t.Fatal(err)
	}
	if err := WriteRepo(repo2, "theme", "light"); err == nil {
		t.Fatal("WriteRepo must refuse symlinked .gravity dir escaping repo")
	}
}
