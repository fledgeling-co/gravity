package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/outcome"
)

func gtyConfig(t *testing.T, args ...string) (string, int) {
	t.Helper()
	var buf bytes.Buffer
	_, code := dispatchSubcommand(append([]string{"config"}, args...), &buf)
	return buf.String(), code
}

// gty config set persists to the active configuration, --repo to the repo file,
// and every read resolves the layers in CFG-1's order (CFG-1, CFG-2, CFG-3).
func TestConfigSetPersistsAndLayers(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "cfg"))
	t.Chdir(t.TempDir())
	selectedConfig = ""
	t.Cleanup(func() { selectedConfig = "" })

	if out, code := gtyConfig(t, "set", "budget.turns", "12"); code != outcome.ExitDone {
		t.Fatalf("set: %q %d", out, code)
	}
	if out, _ := gtyConfig(t, "get", "budget.turns"); !strings.Contains(out, "= 12 (user)") {
		t.Fatalf("a set value did not persist to the next read: %q", out)
	}
	gtyConfig(t, "set", "--repo", "model.default", "gemini-4-neon")
	if out, _ := gtyConfig(t, "get", "model.default"); !strings.Contains(out, "gemini-4-neon (repo)") {
		t.Fatalf("repo layer: %q", out)
	}
	if b, err := os.ReadFile(filepath.Join(".gravity", "settings.yaml")); err != nil || !strings.Contains(string(b), "gemini-4-neon") {
		t.Fatalf("repo file: %q %v", b, err)
	}
	out, _ := gtyConfig(t, "set", "--repo", "permission.mode", "auto")
	if !strings.Contains(out, "can only make permission.mode stricter") {
		t.Fatalf("a repo write that cannot take effect should say so: %q", out)
	}
	if out, _ := gtyConfig(t, "get", "permission.mode"); !strings.Contains(out, "= ask") {
		t.Fatalf("a repository loosened a security setting: %q", out)
	}
	t.Setenv("GRAVITY_MODEL_DEFAULT", "gemini-4-carbon")
	if out, _ := gtyConfig(t, "get", "model.default"); !strings.Contains(out, "gemini-4-carbon (env)") {
		t.Fatalf("env should outrank the repo file: %q", out)
	}

	gtyConfig(t, "configurations", "create", "work")
	selectedConfig = "work"
	gtyConfig(t, "set", "budget.turns", "99")
	selectedConfig = ""
	if out, _ := gtyConfig(t, "get", "budget.turns"); !strings.Contains(out, "= 12") {
		t.Fatalf("--config wrote the active configuration instead of its own: %q", out)
	}
	gtyConfig(t, "configurations", "activate", "work")
	if out, _ := gtyConfig(t, "get", "budget.turns"); !strings.Contains(out, "= 99") {
		t.Fatalf("activating a configuration did not switch the user layer: %q", out)
	}
	if out, _ := gtyConfig(t, "configurations", "list"); !strings.Contains(out, "❯ work") {
		t.Fatalf("list should mark the active configuration: %q", out)
	}
	gtyConfig(t, "unset", "budget.turns")
	if out, _ := gtyConfig(t, "get", "budget.turns"); !strings.Contains(out, "= 50 (default)") {
		t.Fatalf("unset should fall back to the default: %q", out)
	}
	if _, code := gtyConfig(t, "set", "redact.env", "AIzaSyA1234567890123456789012345678901234"); code == outcome.ExitDone {
		t.Fatal("a secret-shaped value was written to config")
	}
}
