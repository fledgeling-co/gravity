package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/account"
	"github.com/fledgeling-co/gravity/internal/config"
	"github.com/fledgeling-co/gravity/internal/keyring"
	gloop "github.com/fledgeling-co/gravity/internal/loop"
	"github.com/fledgeling-co/gravity/internal/outcome"
)

// Panel #9: end-to-end verification that a fractional repo budget (0.5 turns /
// 0.5 tokens) NEVER disables the user's trusted cap through runBudget() -> Budget.Exceeded.
func TestPanel9FractionalRepoBudgetNeverDisablesLimit(t *testing.T) {
	home := t.TempDir()
	repo := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GRAVITY_BUDGET_TURNS", "")
	t.Setenv("GRAVITY_BUDGET_TOKENS", "")

	if err := config.WriteUser("", "budget.turns", "10"); err != nil {
		t.Fatalf("WriteUser turns: %v", err)
	}
	if err := config.WriteUser("", "budget.tokens", "5000"); err != nil {
		t.Fatalf("WriteUser tokens: %v", err)
	}
	repoDir := filepath.Join(repo, ".gravity")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "settings.yaml"), []byte("settings:\n  budget.turns: \"0.5\"\n  budget.tokens: \"0.5\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	oldwd, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(oldwd) })
	if err := os.Chdir(repo); err != nil {
		t.Fatal(err)
	}

	b := runBudget()
	if b.MaxTurns != 10 {
		t.Fatalf("MaxTurns = %d, want 10 (fractional repo value must not truncate to 0)", b.MaxTurns)
	}
	if b.MaxTokens != 5000 {
		t.Fatalf("MaxTokens = %d, want 5000", b.MaxTokens)
	}
	if got := b.Exceeded(gloop.Spent{Turns: 10}); got != "turns" {
		t.Fatalf("Budget.Exceeded at 10 turns = %q, want turns", got)
	}
	if got := b.Exceeded(gloop.Spent{Tokens: 5000}); got != "tokens" {
		t.Fatalf("Budget.Exceeded at 5000 tokens = %q, want tokens", got)
	}
}

// Panel #9: `gty auth login --backend=api-key` stores the key in the keychain
// and activates an account.APIKey record instead of entering browser OAuth.
func TestPanel9AuthLoginAPIKey(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))

	kr := keyring.NewMemory()
	store := account.New()
	var out bytes.Buffer

	code := cmdAuthAPIKeyLogin(store, strings.NewReader("AIzaTestKey1234567890abcdefghijklmnop\n"), &out, func() (keyring.Keyring, error) {
		return kr, nil
	})
	if code != outcome.ExitDone {
		t.Fatalf("cmdAuthAPIKeyLogin exit = %d, want 0 (out=%q)", code, out.String())
	}
	gotKey, err := kr.Get(context.Background(), keyring.Service, apiKeyAccount)
	if err != nil || gotKey != "AIzaTestKey1234567890abcdefghijklmnop" {
		t.Fatalf("keychain Get = %q err=%v", gotKey, err)
	}
	active, ok := store.Active()
	if !ok || active.Mode != account.APIKey {
		t.Fatalf("active account = %+v ok=%v, want Mode=api-key", active, ok)
	}
	// Empty key rejected with ExitUsage.
	if code := cmdAuthAPIKeyLogin(store, strings.NewReader("   \n"), &out, func() (keyring.Keyring, error) { return kr, nil }); code != outcome.ExitUsage {
		t.Fatalf("empty API key exit = %d, want ExitUsage", code)
	}
}

// Panel #9: verify CI and release workflows do not pin retired macos-14 and
// release DMG packaging specifically selects a Darwin Mach-O binary.
func TestPanel9WorkflowsValid(t *testing.T) {
	root := filepath.Join("..", "..")
	for _, rel := range []string{".github/workflows/ci.yml", ".github/workflows/release.yml"} {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		if strings.Contains(string(data), "macos-14") {
			t.Errorf("%s still references retired macos-14 runner", rel)
		}
	}
	relData, _ := os.ReadFile(filepath.Join(root, ".github/workflows/release.yml"))
	if !strings.Contains(string(relData), "*darwin*") || !strings.Contains(string(relData), "Mach-O") {
		t.Errorf("release.yml must filter *darwin* binary and verify Mach-O before DMG creation")
	}
}
