package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/lprhodes/gravity/internal/account"
	"github.com/lprhodes/gravity/internal/agyauth"
	"github.com/lprhodes/gravity/internal/cli"
	"github.com/lprhodes/gravity/internal/config"
	"github.com/lprhodes/gravity/internal/keyring"
	"github.com/lprhodes/gravity/internal/outcome"
	usagepkg "github.com/lprhodes/gravity/internal/usage"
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
		accts := store.List()
		if len(accts) == 0 {
			if resolveAPIKey() != "" {
				fmt.Fprintln(w, "api-key (keychain)\tapi-key\t[active]")
				return outcome.ExitDone
			}
			fmt.Fprintln(w, "no accounts — run gty auth login")
			return outcome.ExitDone
		}
		active, _ := store.Active()
		for _, a := range accts {
			mark := ""
			if a.ID == active.ID {
				mark = "\t[active]"
			}
			fmt.Fprintf(w, "%s\t%s\t%s%s\n", a.ID, a.Mode, a.Email, mark)
		}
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
	case "login":
		return cmdAuthLogin(inv, store, w)
	default:
		fmt.Fprintf(os.Stderr, "gty auth: unknown subcommand %q\n", inv.Command)
		return outcome.ExitUsage
	}
}

// cmdAuthLogin handles sign-in (AUTH-1/8). --import-agy reuses an existing agy
// login from the keychain; the fresh browser OAuth flow needs a real Google
// sign-in and is reported as the manual step rather than faked.
func cmdAuthLogin(inv cli.Invocation, store *account.Store, w io.Writer) int {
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
	fmt.Fprintln(w, "To sign in with a Google subscription, Gravity opens a browser OAuth flow presenting as agy.")
	fmt.Fprintln(w, "That step needs a real Google sign-in. Alternatives that work now:")
	fmt.Fprintln(w, "  gty auth login --import-agy   reuse an existing agy login from the keychain")
	fmt.Fprintln(w, "  set GEMINI_API_KEY (or store it in the keychain) to use an api-key account")
	fmt.Fprintln(w, "Run gty usage --explain for the full setup and credits guide.")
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
	rep := usagepkg.NewReport()
	key := resolveAPIKey()
	if key == "" {
		fmt.Fprintln(w, "no credential found — run gty auth login or gty usage --explain")
		fmt.Fprintf(w, "billing: %s\n", rep.BillingLink)
		return outcome.ExitError
	}
	fmt.Fprintln(w, "backend: api-key (credential found in env or keychain)")
	fmt.Fprintf(w, "manage credits and billing: %s\n", rep.BillingLink)
	fmt.Fprintln(w, "live quota is read per model from the backend during a run; run gty usage --explain for setup.")
	return outcome.ExitDone
}
