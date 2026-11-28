package main

import (
	"errors"

	"github.com/fledgeling-co/gravity/internal/account"
	"github.com/fledgeling-co/gravity/internal/errs"
)

// Backend selection (decision 2026-11-24, docs/decisions/2026-11-24-agy-subscription-wiring.html,
// option N). The active account's mode selects the backend — subscription is the
// default for interactive work (PRD §8.2, AUTH-12) but only once the owner has
// imported a subscription account, so a fresh install with only an api-key (or no
// account) uses api-key. A --backend flag overrides for one run. A subscription
// account the backend has disabled for a terms-of-service violation is blocked
// here, before any network call, so it is never retried into worse enforcement
// (AUTH-13a); the block lifts only on an explicit re-import.

// backendChoice is resolveBackend's decision.
type backendChoice struct {
	Mode    account.Mode
	Blocked string // non-empty: end before any network call, with this reason and fix
}

// resolveBackend applies the selection rule. active/hasActive come from the
// account store; override is the --backend flag value ("" when unset).
func resolveBackend(active account.Account, hasActive bool, override string) backendChoice {
	mode := account.APIKey
	if hasActive {
		mode = active.Mode
	}
	switch override {
	case "subscription":
		mode = account.Subscription
	case "api-key":
		mode = account.APIKey
	}
	if mode == account.Subscription && hasActive && active.TOSDisabled {
		return backendChoice{
			Mode:    mode,
			Blocked: "subscription account disabled for a terms-of-service violation: " + account.DecideRefusal(account.RefusalTOSViolation).Fix,
		}
	}
	return backendChoice{Mode: mode}
}

// latchTOSViolation marks the account TOS-disabled when err is a generation-time
// TOS_VIOLATION refusal (AUTH-13a), so later runs stop before any network call.
// It returns the terminal fix and whether it latched; the caller persists the
// store. A non-ToS error returns ("", false) — no failover, the run ends plainly.
func latchTOSViolation(store *account.Store, id string, err error) (fix string, latched bool) {
	var ae *errs.Error
	if errors.As(err, &ae) && ae.Reason == errs.ReasonTOSViolation {
		return account.DecideRefusal(account.RefusalTOSViolation).Fix, store.MarkTOSDisabled(id)
	}
	return "", false
}
