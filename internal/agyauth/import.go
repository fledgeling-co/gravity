package agyauth

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/fledgeling-co/gravity/internal/keyring"
)

// Importing an existing agy login (AUTH-8). `gty auth login --import-agy` reuses
// an agy sign-in instead of a fresh browser flow: it reads agy's active account
// from ~/.gemini/google_accounts.json and the token from the keyring service agy
// writes. The read is bounded — one keyring read, with the package's own timeout
// — so an unprompted backend cannot hang the run.

// AgyKeyringService is the keyring service agy stores its OAuth token under. agy
// uses zalando/go-keyring (P6); this is its service name.
const AgyKeyringService = "google-gemini-cli"

// GeminiDir is agy's config directory (~/.gemini).
func GeminiDir() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".gemini")
}

// googleAccounts is the shape of agy's google_accounts.json: the active account
// email and the previously used ones.
type googleAccounts struct {
	Active string   `json:"active"`
	Old    []string `json:"old"`
}

// ActiveAgyAccount reads the active account email from agy's
// google_accounts.json in geminiDir (AUTH-8). An empty or malformed file is an
// error, not an empty success, so the caller never imports a blank identity.
func ActiveAgyAccount(geminiDir string) (string, error) {
	data, err := os.ReadFile(filepath.Join(geminiDir, "google_accounts.json"))
	if err != nil {
		return "", fmt.Errorf("read agy accounts: %w", err)
	}
	var ga googleAccounts
	if err := json.Unmarshal(data, &ga); err != nil {
		return "", fmt.Errorf("parse agy accounts: %w", err)
	}
	if strings.TrimSpace(ga.Active) == "" {
		return "", fmt.Errorf("agy has no active account to import")
	}
	return ga.Active, nil
}

// ImportedLogin is the result of importing an agy login (AUTH-8).
type ImportedLogin struct {
	Account string // the email agy had active
	Token   string // the token read from agy's keyring item
}

// ImportAgyLogin reads agy's sign-in and returns it for Gravity to re-store under
// its own service (AUTH-7, AUTH-8). It prefers agy's current keyring item
// (service "gemini", account "antigravity"), which carries both the token and the
// signed-in email, so an import works even when google_accounts.json has no
// active account (the file records `active: null` after agy rotates or signs the
// account out, while the keyring token is still valid). It falls back to the
// older layout — the active account from google_accounts.json plus a token under
// the per-email service — for an agy install that still uses it. A missing token
// in both places is reported with the fix, never a silent miss.
func ImportAgyLogin(ctx context.Context, kr keyring.Keyring, geminiDir string) (ImportedLogin, error) {
	// Current layout: the go-keyring-base64 item under gemini/antigravity.
	if tok, err := ReadAgyToken(ctx, kr); err == nil && strings.TrimSpace(tok.AccessToken) != "" {
		account := strings.TrimSpace(tok.Email)
		if account == "" {
			account = "subscription" // the token carried no email; name it generically
		}
		encoded, err := EncodeAgyToken(tok)
		if err != nil {
			return ImportedLogin{}, fmt.Errorf("re-encode agy token: %w", err)
		}
		return ImportedLogin{Account: account, Token: encoded}, nil
	}

	// Older layout: the active account from google_accounts.json, token per email.
	email, err := ActiveAgyAccount(geminiDir)
	if err != nil {
		return ImportedLogin{}, fmt.Errorf("%w (sign in with agy first, or run gty auth login without --import-agy)", err)
	}
	token, err := kr.Get(ctx, AgyKeyringService, email)
	if err != nil {
		return ImportedLogin{}, fmt.Errorf("read agy token for %s: %w (sign in with agy first, or run gty auth login without --import-agy)", email, err)
	}
	if strings.TrimSpace(token) == "" {
		return ImportedLogin{}, fmt.Errorf("agy token for %s is empty", email)
	}
	return ImportedLogin{Account: email, Token: token}, nil
}

// StoreGravityToken writes an imported token under Gravity's own keyring service
// (AUTH-7), so Gravity reads its own item thereafter and never agy's.
func StoreGravityToken(ctx context.Context, kr keyring.Keyring, account, token string) error {
	return kr.Set(ctx, keyring.Service, account, token)
}
