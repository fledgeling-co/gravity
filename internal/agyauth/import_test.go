package agyauth

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/lprhodes/gravity/internal/keyring"
)

// AUTH-8: import reads agy's active account and token, then Gravity stores it
// under its own service.
func TestImportAgyLogin(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "google_accounts.json"),
		[]byte(`{"active":"me@diolog.com.au","old":["old@x"]}`), 0o600)

	kr := keyring.NewMemory()
	ctx := context.Background()
	kr.Set(ctx, AgyKeyringService, "me@diolog.com.au", "agy-token-xyz")

	got, err := ImportAgyLogin(ctx, kr, dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.Account != "me@diolog.com.au" || got.Token != "agy-token-xyz" {
		t.Fatalf("imported = %+v", got)
	}

	// Gravity re-stores under its OWN service, not agy's.
	if err := StoreGravityToken(ctx, kr, got.Account, got.Token); err != nil {
		t.Fatal(err)
	}
	if v, _ := kr.Get(ctx, keyring.Service, got.Account); v != "agy-token-xyz" {
		t.Errorf("token not stored under Gravity service: %q", v)
	}
}

func TestImportNoActiveAccount(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "google_accounts.json"), []byte(`{"active":"","old":[]}`), 0o600)
	if _, err := ImportAgyLogin(context.Background(), keyring.NewMemory(), dir); err == nil {
		t.Error("no active account should fail, not import a blank identity")
	}
}

func TestImportMissingToken(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "google_accounts.json"), []byte(`{"active":"me@x"}`), 0o600)
	if _, err := ImportAgyLogin(context.Background(), keyring.NewMemory(), dir); err == nil {
		t.Error("a missing token should error, not fall back")
	}
}
