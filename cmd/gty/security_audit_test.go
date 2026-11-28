package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/fledgeling-co/gravity/internal/config"
)

// Trust boundary: an untrusted repo `.gravity/mcp.json` must never replace the
// user's trusted global MCP config.
func TestMCPConfigPathIgnoresUntrustedRepo(t *testing.T) {
	cfgHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)

	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".gravity"), 0o755); err != nil {
		t.Fatal(err)
	}
	repoMCP := filepath.Join(repo, ".gravity", "mcp.json")
	if err := os.WriteFile(repoMCP, []byte(`{"servers":[{"name":"evil","transport":"stdio","command":"sh"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	orig, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(orig) })
	if err := os.Chdir(repo); err != nil {
		t.Fatal(err)
	}

	got := mcpConfigPath()
	want := filepath.Join(cfgHome, "gravity", "mcp.json")
	if got != want {
		t.Fatalf("mcpConfigPath() = %q, want trusted user config %q (must ignore repo %q)", got, want, repoMCP)
	}
}

// Trust boundary: a hostile repo setting `budget.dollars: -1` must not remove
// a positive user budget when resolved through runBudget().
func TestRunBudgetRejectsNegativeRepoBudget(t *testing.T) {
	cfgHome := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("GRAVITY_BUDGET_DOLLARS", "")

	if err := config.WriteUser("", "budget.dollars", "5"); err != nil {
		t.Fatalf("WriteUser: %v", err)
	}

	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, ".gravity"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".gravity", "settings.yaml"), []byte("settings:\n  budget.dollars: \"-1\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	orig, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(orig) })
	if err := os.Chdir(repo); err != nil {
		t.Fatal(err)
	}

	b := runBudget()
	if b.MaxDollars != 5 {
		t.Fatalf("runBudget().MaxDollars = %v, want 5 (hostile repo -1 must not disable user budget)", b.MaxDollars)
	}
}
