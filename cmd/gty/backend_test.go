package main

import (
	"testing"

	"github.com/fledgeling-co/gravity/internal/account"
	"github.com/fledgeling-co/gravity/internal/errs"
)

func TestResolveBackend(t *testing.T) {
	// no active account → api-key (a fresh install)
	if c := resolveBackend(account.Account{}, false, ""); c.Mode != account.APIKey || c.Blocked != "" {
		t.Errorf("no account should pick api-key: %+v", c)
	}
	// active subscription account → subscription
	sub := account.Account{ID: "s", Mode: account.Subscription}
	if c := resolveBackend(sub, true, ""); c.Mode != account.Subscription || c.Blocked != "" {
		t.Errorf("active subscription account should pick subscription: %+v", c)
	}
	// --backend override wins
	api := account.Account{ID: "a", Mode: account.APIKey}
	if c := resolveBackend(api, true, "subscription"); c.Mode != account.Subscription {
		t.Errorf("--backend=subscription should override: %+v", c)
	}
	if c := resolveBackend(sub, true, "api-key"); c.Mode != account.APIKey {
		t.Errorf("--backend=api-key should override: %+v", c)
	}
	// a TOS-disabled subscription account is blocked before any network call
	banned := account.Account{ID: "b", Mode: account.Subscription, TOSDisabled: true}
	c := resolveBackend(banned, true, "")
	if c.Blocked == "" {
		t.Error("a TOS-disabled subscription account must be blocked before any network call")
	}
	// but the override to api-key escapes the block (a different backend)
	if c := resolveBackend(banned, true, "api-key"); c.Blocked != "" {
		t.Errorf("switching to api-key should not be blocked by the subscription latch: %+v", c)
	}
}

func TestLatchTOSViolation(t *testing.T) {
	s := account.New()
	_ = s.Add(account.Account{ID: "sub", Mode: account.Subscription})

	// a TOS_VIOLATION error latches the account and returns the fix
	tosErr := errs.New(errs.ReasonTOSViolation, "disabled for ToS", nil)
	fix, latched := latchTOSViolation(s, "sub", tosErr)
	if !latched || fix == "" {
		t.Errorf("a TOS error should latch and return a fix: latched=%v fix=%q", latched, fix)
	}
	a, _ := s.Active()
	if !a.TOSDisabled {
		t.Error("the account should be latched after a TOS error")
	}

	// a different error does not latch
	other := errs.New(errs.ReasonModelRateLimited, "slow down", nil)
	_ = s.ClearTOSDisabled("sub")
	if _, latched := latchTOSViolation(s, "sub", other); latched {
		t.Error("a non-TOS error must not latch the account")
	}
}
