package agyauth

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/fledgeling-co/gravity/internal/keyring"
)

// AUTH-8: import reads agy's active account and token, then Gravity stores it
// under its own service.
func TestImportAgyLogin(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "google_accounts.json"),
		[]byte(`{"active":"user@example.com","old":["old@x"]}`), 0o600)

	kr := keyring.NewMemory()
	ctx := context.Background()
	kr.Set(ctx, AgyKeyringService, "user@example.com", "agy-token-xyz")

	got, err := ImportAgyLogin(ctx, kr, dir)
	if err != nil {
		t.Fatal(err)
	}
	if got.Account != "user@example.com" || got.Token != "agy-token-xyz" {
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

// AUTH-8: when google_accounts.json has no active account, import falls back to
// agy's current keyring item (gemini/antigravity), using the email the token
// carries — so a working agy session imports even with active:null.
func TestImportFallsBackToKeychainToken(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "google_accounts.json"),
		[]byte(`{"active":null,"old":["me@gmail.com"]}`), 0o600)

	kr := keyring.NewMemory()
	ctx := context.Background()
	enc, err := EncodeAgyToken(AgyToken{AccessToken: "ya29.live", RefreshToken: "r", Email: "me@gmail.com", AuthMethod: "consumer"})
	if err != nil {
		t.Fatal(err)
	}
	kr.Set(ctx, AgyTokenService, AgyTokenAccount, enc)

	got, err := ImportAgyLogin(ctx, kr, dir)
	if err != nil {
		t.Fatalf("fallback import failed: %v", err)
	}
	if got.Account != "me@gmail.com" {
		t.Fatalf("account = %q, want the email from the token", got.Account)
	}
	// The stored token must decode back (so the subscription path can read it).
	back, err := DecodeAgyToken(got.Token)
	if err != nil || back.AccessToken != "ya29.live" || back.Email != "me@gmail.com" {
		t.Fatalf("stored token does not round-trip: %+v err=%v", back, err)
	}
}
