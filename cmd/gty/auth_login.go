package main

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/fledgeling-co/gravity/internal/account"
	"github.com/fledgeling-co/gravity/internal/agyauth"
	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/keyring"
	"github.com/fledgeling-co/gravity/internal/outcome"
)

// The real sign-in, failover chain and spend ceilings (AUTH-5/6/13/14). The
// browser OAuth flow scans the agy binary for its client pairs, opens the
// system browser, and stores the resulting token under Gravity's own keychain
// item — never a config file (SEC-1).

// openSystemBrowser opens url in the user's browser (AUTH-5).
func openSystemBrowser(url string) error {
	var name string
	var args []string
	switch runtime.GOOS {
	case "darwin":
		name, args = "open", []string{url}
	case "windows":
		name, args = "rundll32", []string{"url.dll,FileProtocolHandler", url}
	default:
		name, args = "xdg-open", []string{url}
	}
	return exec.Command(name, args...).Start()
}

// agyCreds scans the installed agy binary for its OAuth client pairs (AUTH-6),
// memoised in agyauth by path+mtime+size.
func agyCreds() ([]agyauth.Cred, error) {
	info, err := agyauth.ScanBinary(agyBinaryPath())
	if err != nil {
		return nil, fmt.Errorf("read the agy binary for its OAuth client: %w (install agy, or use an api-key account)", err)
	}
	return info.Creds, nil
}

// cmdAuthBrowserLogin runs the installed-app sign-in and stores the token
// (AUTH-5/6). It is the branch of cmdAuthLogin taken without --import-agy.
func cmdAuthBrowserLogin(store *account.Store, w io.Writer) int {
	creds, err := agyCreds()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return outcome.ExitError
	}
	kr, err := keyring.OS()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty: no keychain available:", err)
		return outcome.ExitError
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	fmt.Fprintln(w, "Opening your browser to sign in with Google…")
	res, err := agyauth.BrowserLogin(ctx, creds, openSystemBrowser)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty: sign-in did not complete:", err)
		return outcome.ExitError
	}
	id := res.Email
	if id == "" {
		id = "subscription"
	}
	encoded, err := agyauth.EncodeAgyToken(res.Token)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return outcome.ExitError
	}
	if err := agyauth.StoreGravityToken(ctx, kr, id, encoded); err != nil {
		fmt.Fprintln(os.Stderr, "gty: could not store the token:", err)
		return outcome.ExitError
	}
	_ = store.Add(account.Account{ID: id, Mode: account.Subscription, Email: res.Email, KeyringRef: keyring.Service})
	_ = store.Switch(id)
	_ = store.ClearTOSDisabled(id)
	if err := store.Save(accountsPath()); err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return outcome.ExitError
	}
	fmt.Fprintf(w, "signed in as %s\n", id)
	return outcome.ExitDone
}

// cmdAuthFailover sets or shows the failover chain (AUTH-13).
func cmdAuthFailover(args []string, store *account.Store, w io.Writer) int {
	if len(args) == 0 {
		chain := store.Failover()
		if len(chain) == 0 {
			fmt.Fprintln(w, "no failover chain set; gty auth failover <id>,<id>,… sets one")
			return outcome.ExitDone
		}
		fmt.Fprintln(w, strings.Join(chain, " → "))
		return outcome.ExitDone
	}
	ids := splitList(args[0])
	if err := store.SetFailover(ids); err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return outcome.ExitError
	}
	if err := store.Save(accountsPath()); err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return outcome.ExitError
	}
	fmt.Fprintf(w, "failover chain: %s\n", strings.Join(ids, " → "))
	return outcome.ExitDone
}

// cmdAuthCeiling sets an account's spend ceiling (AUTH-14): --dollars for a
// metered account, --stop-before-fraction for a subscription.
func cmdAuthCeiling(inv cli.Invocation, id string, store *account.Store, w io.Writer) int {
	if _, ok := store.Get(id); !ok {
		fmt.Fprintf(os.Stderr, "gty: no account %q\n", id)
		return outcome.ExitError
	}
	var c account.Ceiling
	if v, has := inv.Flags["dollars"]; has {
		usd, err := parseStrictPositiveUSD("--dollars", v)
		if err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitUsage
		}
		c.MaxDollars = usd
	}
	if v, has := inv.Flags["stop-before-fraction"]; has {
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 || f > 1 {
			fmt.Fprintf(os.Stderr, "gty: --stop-before-fraction must be a finite number in (0, 1], got %q\n", v)
			return outcome.ExitUsage
		}
		c.StopBeforeFraction = f
	}
	if c.MaxDollars <= 0 && c.StopBeforeFraction <= 0 {
		fmt.Fprintln(os.Stderr, "gty: a ceiling needs --dollars <n> or --stop-before-fraction <0..1>")
		return outcome.ExitUsage
	}
	store.SetCeiling(id, c)
	if err := store.Save(accountsPath()); err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return outcome.ExitError
	}
	fmt.Fprintf(w, "spend ceiling for %s: dollars=%.2f stop-before-fraction=%.3f\n", id, c.MaxDollars, c.StopBeforeFraction)
	return outcome.ExitDone
}

// splitList splits a comma or space separated id list, dropping blanks.
func splitList(s string) []string {
	var out []string
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' }) {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

// newTokenSource builds a refreshing token source for an account from its stored
// token (AUTH-9), wired to scan the agy binary for the refresh client and to
// re-store a refreshed token under Gravity's own keychain item.
func newTokenSource(id string, tok agyauth.AgyToken) *agyauth.TokenSource {
	ts := agyauth.NewTokenSource(id, tok)
	ts.Creds = agyCreds
	ts.Save = func(t agyauth.AgyToken) error {
		enc, err := agyauth.EncodeAgyToken(t)
		if err != nil {
			return err
		}
		kr, err := keyring.OS()
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return agyauth.StoreGravityToken(ctx, kr, id, enc)
	}
	ts.OnRefresh = func(ev agyauth.RefreshEvent) {
		if diagLog != nil {
			fields := map[string]string{"account": ev.Account, "ok": strconv.FormatBool(ev.OK)}
			if ev.Err != "" {
				fields["error"] = ev.Err
			}
			diagLog.Info("subscription token refreshed", fields)
		}
	}
	return ts
}
