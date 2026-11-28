package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/fledgeling-co/gravity/internal/account"
	"github.com/fledgeling-co/gravity/internal/errs"
	gloop "github.com/fledgeling-co/gravity/internal/loop"
	"github.com/fledgeling-co/gravity/internal/model"
)

// A limit refusal advances the failover chain and retries on the next account's
// transport; a TOS refusal latches and ends; the chain, once exhausted, ends the
// run (AUTH-11/13).
func TestFailoverChainAdvancesAndLatches(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	store := account.New()
	_ = store.Add(account.Account{ID: "sub", Mode: account.Subscription})
	_ = store.Add(account.Account{ID: "paid", Mode: account.APIKey})
	_ = store.SetFailover([]string{"sub", "paid"})
	_ = store.Switch("sub")
	if err := store.Save(accountsPath()); err != nil {
		t.Fatal(err)
	}

	var built []string
	build := func(id string) (model.Transport, error) {
		built = append(built, id)
		return &model.GatewayTransport{}, nil
	}
	fo := buildFailover(store, "sub", build)

	// A rate-limit refusal advances to the next account and returns a transport.
	rate := errs.New(errs.ReasonModelRateLimited, "slow down", nil)
	tr, reason := fo(rate)
	if tr == nil || reason != "" {
		t.Fatalf("a limit refusal should fail over: tr=%v reason=%q", tr, reason)
	}
	if a, _ := store.Active(); a.ID != "paid" || len(built) != 1 || built[0] != "paid" {
		t.Fatalf("chain did not advance to paid: active=%v built=%v", a, built)
	}

	// From the last account, the chain is exhausted and the run ends.
	if tr, reason := fo(rate); tr != nil || reason == "" {
		t.Fatalf("an exhausted chain should end the run: tr=%v reason=%q", tr, reason)
	}

	// A non-limit error does not fail over.
	if tr, reason := fo(errors.New("boom")); tr != nil || reason != "" {
		t.Fatalf("a plain error should not fail over: tr=%v reason=%q", tr, reason)
	}

	// A TOS refusal latches the active account and ends with the fix.
	_ = store.Switch("sub")
	tos := errs.New(errs.ReasonTOSViolation, "disabled", nil)
	if tr, reason := fo(tos); tr != nil || reason == "" {
		t.Fatalf("a TOS refusal should end, not fail over: tr=%v reason=%q", tr, reason)
	}
	if a, _ := store.Get("sub"); !a.TOSDisabled {
		t.Fatal("the TOS refusal did not latch the account")
	}
}

// The failover config key seeds the chain when the store has none (AUTH-13).
func TestApplyConfigFailoverSeedsChain(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(t.TempDir(), "cfg"))
	selectedConfig = ""
	t.Cleanup(func() { selectedConfig = "" })
	t.Setenv("GRAVITY_FAILOVER", "a,b")
	store := account.New()
	_ = store.Add(account.Account{ID: "a", Mode: account.Subscription})
	_ = store.Add(account.Account{ID: "b", Mode: account.APIKey})
	applyConfigFailover(store)
	if chain := store.Failover(); len(chain) != 2 || chain[0] != "a" || chain[1] != "b" {
		t.Fatalf("chain = %v, want [a b] from config", chain)
	}
	// An already-set chain is not overwritten.
	_ = store.SetFailover([]string{"b"})
	applyConfigFailover(store)
	if chain := store.Failover(); len(chain) != 1 {
		t.Fatalf("config overwrote an explicit chain: %v", chain)
	}
}

// An account's dollar ceiling tightens the run's dollar budget (AUTH-14).
func TestApplyAccountCeilingTightensBudget(t *testing.T) {
	store := account.New()
	_ = store.Add(account.Account{ID: "paid", Mode: account.APIKey})
	_ = store.Switch("paid")
	store.SetCeiling("paid", account.Ceiling{MaxDollars: 2})

	// No budget set: the ceiling becomes the budget.
	if b := applyAccountCeiling(gloop.Budget{}, store); b.MaxDollars != 2 {
		t.Fatalf("ceiling should set the dollar budget: %v", b)
	}
	// A looser budget is tightened to the ceiling; a tighter one is kept.
	if b := applyAccountCeiling(gloop.Budget{MaxDollars: 5}, store); b.MaxDollars != 2 {
		t.Fatalf("ceiling should tighten a looser budget: %v", b)
	}
	if b := applyAccountCeiling(gloop.Budget{MaxDollars: 1}, store); b.MaxDollars != 1 {
		t.Fatalf("a tighter budget should win over the ceiling: %v", b)
	}
	_ = os.Remove(accountsPath())
}
