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
	for _, n := range []string{"", "../etc", "a/b", "a.b"} {
		if err := CreateConfiguration(n); err == nil {
			t.Errorf("name %q should be rejected", n)
		}
	}
}
