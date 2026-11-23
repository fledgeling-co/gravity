package main

import (
	"testing"

	"github.com/lprhodes/gravity/internal/account"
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
