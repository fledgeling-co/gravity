package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/x/term"
	"github.com/fledgeling-co/gravity/internal/account"
	"github.com/fledgeling-co/gravity/internal/agyauth"
	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/config"
	"github.com/fledgeling-co/gravity/internal/keyring"
	"github.com/fledgeling-co/gravity/internal/outcome"
)

// accountsPath is where the account list persists (AUTH-12).
func accountsPath() string { return filepath.Join(config.ConfigDir(), "accounts.json") }

func loadAccounts() *account.Store {
	s, err := account.Load(accountsPath())
	if err != nil {
		return account.New()
	}
	return s
}

// cmdAuth handles `gty auth <status|list|switch|login>` (CLI-4, AUTH-12).
func cmdAuth(inv cli.Invocation, w io.Writer) int {
	store := loadAccounts()
	switch inv.Command {
	case "status", "":
		active, ok := store.Active()
		key := resolveAPIKey()
		switch {
		case ok:
			fmt.Fprintf(w, "signed in as %s (%s, %s)\n", active.Email, active.ID, active.Mode)
		case key != "":
			fmt.Fprintln(w, "signed in with an api-key credential (backend: api-key)")
		default:
			fmt.Fprintln(w, "not signed in — run gty auth login, or set GEMINI_API_KEY")
			return outcome.ExitError
		}
		return outcome.ExitDone
	case "list":
		active, _ := store.Active()
		authList(w, store.List(), active, resolveAPIKey() != "")
		return outcome.ExitDone
	case "switch":
		if len(inv.Positionals) == 0 {
			fmt.Fprintln(os.Stderr, "gty auth switch: needs an account id")
			return outcome.ExitUsage
		}
		if err := store.Switch(inv.Positionals[0]); err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		if err := store.Save(accountsPath()); err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		fmt.Fprintf(w, "switched to %s\n", inv.Positionals[0])
		return outcome.ExitDone
	case "failover":
		return cmdAuthFailover(inv.Positionals, store, w)
	case "ceiling":
		if len(inv.Positionals) == 0 {
			fmt.Fprintln(os.Stderr, "gty auth ceiling: needs an account id")
			return outcome.ExitUsage
		}
		return cmdAuthCeiling(inv, inv.Positionals[0], store, w)
	case "login":
		return cmdAuthLogin(inv, store, w)
	default:
		fmt.Fprintf(os.Stderr, "gty auth: unknown subcommand %q\n", inv.Command)
		return outcome.ExitUsage
	}
}

// cmdAuthLogin handles sign-in (AUTH-1/7/8). --backend=api-key stores a Gemini
// API key in the OS keychain and activates an api-key account; --import-agy
// reuses an existing agy login from the keychain; otherwise runs browser OAuth.
func cmdAuthLogin(inv cli.Invocation, store *account.Store, w io.Writer) int {
	backend := selectedBackend
	if v := inv.Flags["backend"]; v != "" {
		backend = v
	}
	if backend == "api-key" {
		return cmdAuthAPIKeyLogin(store, os.Stdin, w, keyring.OS)
	}
	if backend != "" && backend != "subscription" {
		fmt.Fprintf(os.Stderr, "gty auth login: unsupported --backend=%q (use api-key or subscription)\n", backend)
		return outcome.ExitUsage
	}
	if inv.Bools["import-agy"] {
		kr, err := keyring.OS()
		if err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		imported, err := agyauth.ImportAgyLogin(ctx, kr, agyauth.GeminiDir())
		if err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		if err := agyauth.StoreGravityToken(ctx, kr, imported.Account, imported.Token); err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		_ = store.Add(account.Account{ID: imported.Account, Mode: account.Subscription, Email: imported.Account, KeyringRef: keyring.Service})
		_ = store.Switch(imported.Account)
		// Re-importing is the owner's signal that they appealed or re-signed-in, so
		// lift any TOS latch on this account (AUTH-13a). Add() is a no-op on an
		// existing account, so this is the only thing that clears it.
		_ = store.ClearTOSDisabled(imported.Account)
		if err := store.Save(accountsPath()); err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		fmt.Fprintf(w, "imported agy login for %s\n", imported.Account)
		return outcome.ExitDone
	}
	return cmdAuthBrowserLogin(store, w)
}

// cmdAuthAPIKeyLogin reads a Gemini API key without echo when r is a terminal
// (or a single line from stdin/pipe), stores it in the OS keychain under
// Gravity's service (AUTH-7, SEC-1), and activates an api-key account.
func cmdAuthAPIKeyLogin(store *account.Store, r io.Reader, w io.Writer, openKR func() (keyring.Keyring, error)) int {
	var raw string
	if f, ok := r.(*os.File); ok && term.IsTerminal(f.Fd()) {
		fmt.Fprint(w, "Gemini API key: ")
		pw, err := term.ReadPassword(f.Fd())
		fmt.Fprintln(w)
		if err != nil {
			fmt.Fprintln(os.Stderr, "gty: reading API key:", err)
			return outcome.ExitError
		}
		raw = string(pw)
	} else {
		line, err := bufio.NewReader(r).ReadString('\n')
		if err != nil && err != io.EOF {
			fmt.Fprintln(os.Stderr, "gty: reading API key:", err)
			return outcome.ExitError
		}
		raw = line
	}
	key := strings.TrimSpace(raw)
	if key == "" {
		fmt.Fprintln(os.Stderr, "gty: API key is empty")
		return outcome.ExitUsage
	}
	kr, err := openKR()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty: no keychain available:", err)
		return outcome.ExitError
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := kr.Set(ctx, keyring.Service, apiKeyAccount, key); err != nil {
		fmt.Fprintln(os.Stderr, "gty: could not store API key:", err)
		return outcome.ExitError
	}
	_ = store.Add(account.Account{ID: "api-key", Mode: account.APIKey, KeyringRef: keyring.Service})
	_ = store.Switch("api-key")
	if err := store.Save(accountsPath()); err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return outcome.ExitError
	}
	fmt.Fprintln(w, "stored Gemini API key in keychain (backend: api-key)")
	return outcome.ExitDone
}

// cmdUsage handles `gty usage [--explain]` (AUTH-15/16/17). It reports what it can
// read about quota/credits and, with --explain, prints the setup guide from
// docs/credits.md.
func cmdUsage(inv cli.Invocation, w io.Writer) int {
	if inv.Bools["explain"] {
		data, err := os.ReadFile("docs/credits.md")
		if err != nil {
			// docs/credits.md ships with the binary's repo; when run elsewhere,
			// print the canonical setup URLs rather than nothing.
			fmt.Fprintln(w, "Set up a Gemini api-key account:")
			fmt.Fprintln(w, "  1. Create an API key:   https://aistudio.google.com/apikey")
			fmt.Fprintln(w, "  2. Enable billing ($5 min prepay): https://aistudio.google.com/billing")
			fmt.Fprintln(w, "  3. Store it: security add-generic-password -s dev.gravity.cli -a gemini-api-key -w <key>")
			fmt.Fprintln(w, "     or set GEMINI_API_KEY in the environment.")
			return outcome.ExitDone
		}
		fmt.Fprint(w, string(data))
		return outcome.ExitDone
	}
	return usageView(w, resolveAPIKey() != "")
}
