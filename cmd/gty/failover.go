package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/fledgeling-co/gravity/internal/account"
	"github.com/fledgeling-co/gravity/internal/errs"
	gloop "github.com/fledgeling-co/gravity/internal/loop"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/runtime"
)

// The failover chain (AUTH-13). On a limit refusal — rate-limited, quota
// exhausted, or the model briefly unavailable — the loop advances to the next
// account the user declared in the chain and retries the turn with its
// transport. A terms-of-service refusal never fails over: it latches the account
// and ends (AUTH-13a). Crossing to a metered account happens only because the
// user put it in the chain, which is their standing consent for the spend
// (AUTH-11). The chain is explicit; Gravity never adds to it.

// isLimitRefusal reports whether err is a refusal that warrants advancing the
// failover chain (AUTH-13): a rate-limit, a quota exhaustion, or the model being
// briefly unavailable.
func isLimitRefusal(err error) bool {
	var ae *errs.Error
	if !errors.As(err, &ae) {
		return false
	}
	switch ae.Reason {
	case errs.ReasonModelRateLimited, errs.ReasonModelUnavailable:
		return true
	}
	return false
}

// buildFailover returns the loop's Failover callback (AUTH-11/13). build makes
// the transport for an account id. A TOS refusal latches and ends; a limit
// refusal advances the chain and hands back the next account's transport; any
// other error ends the run plainly. Each advance is persisted and logged.
func buildFailover(store *account.Store, activeID string, build func(id string) (model.Transport, error)) func(error) (model.Transport, string) {
	return func(err error) (model.Transport, string) {
		if fix, latched := latchTOSViolation(store, currentActive(store, activeID), err); fix != "" {
			if latched {
				persistAccounts(store, os.Stderr)
			}
			return nil, fix
		}
		if !isLimitRefusal(err) {
			return nil, ""
		}
		next, ok := store.AdvanceFailover()
		if !ok {
			// The chain is exhausted (or empty): end on the limit, naming the accounts
			// tried, rather than draining the active one further.
			return nil, "every account in the failover chain hit its limit"
		}
		tr, berr := build(next.ID)
		if berr != nil {
			return nil, fmt.Sprintf("failover to %s failed: %v", next.ID, berr)
		}
		persistAccounts(store, os.Stderr)
		if diagLog != nil {
			diagLog.Info("failed over to the next account", map[string]string{"account": next.ID, "reason": err.Error()})
		}
		return tr, ""
	}
}

// currentActive is the active account id, falling back to the one the chain
// started from.
func currentActive(store *account.Store, fallback string) string {
	if a, ok := store.Active(); ok {
		return a.ID
	}
	return fallback
}

// transportForActive builds the transport for the store's currently active
// account (AUTH-13): subscription or api-key by its mode. It is the build
// closure buildFailover calls after AdvanceFailover has switched the active
// account, so the retry runs on the account the chain moved to.
func transportForActive(mcpEnv *runtime.Environment, modelID string, webSearch bool) func(string) (model.Transport, error) {
	return transportForAccount(mcpEnv, func() string { return modelID }, webSearch, zdrOnlyEnabled)
}

// transportForAccount is transportForActive with the model and ZDR state read
// live (the TUI's /model and /zdr), so a failover honours the session's
// current settings. It builds for the account id it is handed — the one the
// chain just advanced to in memory — never the stale active account on disk,
// and refuses the moved-to account when ZDR (MODEL-14) or the driven-agy
// default (MODEL-9) forbid its backend rather than silently routing around them.
func transportForAccount(mcpEnv *runtime.Environment, modelOf func() string, webSearch bool, zdrOn func() bool) func(string) (model.Transport, error) {
	return func(id string) (model.Transport, error) {
		store := loadAccounts()
		a, ok := store.Get(id)
		if !ok {
			return nil, fmt.Errorf("no account %q", id)
		}
		zdr := zdrOn != nil && zdrOn()
		if err := checkZDRForBackend(zdr, "", a.Mode, "", false); err != nil {
			return nil, err
		}
		modelID := modelOf()
		surface := runSurface(mcpEnv, modelID)
		if a.Mode == account.Subscription {
			if driveAgyEnabled() {
				return nil, fmt.Errorf("account %q is a subscription account and subscription.drive_agy is enabled; a failover cannot silently switch to the wire-reconstruction transport (set subscription.drive_agy=false to opt in)", id)
			}
			res := buildSubscriptionTransport(id, modelID, surface)
			if res.Blocked != "" {
				return nil, errors.New(res.Blocked)
			}
			return res.Transport, nil
		}
		apiKey := resolveAPIKey()
		if apiKey == "" {
			return nil, fmt.Errorf("account %q needs an api-key credential", id)
		}
		t, err := runtime.BuildAPIKeyTransport(nil, apiHost(), modelID, apiKey, webSearch, surface)
		if err != nil {
			return nil, err
		}
		t.Retry = retryPolicy()
		return t, nil
	}
}

// applyConfigFailover seeds the store's failover chain from the failover config
// key when the store has none set, so `gty config set failover a,b` works as the
// PRD describes (AUTH-13) alongside `gty auth failover`. Every id must be a known
// account; an unknown id is reported and the chain is left unset.
func applyConfigFailover(store *account.Store) {
	if len(store.Failover()) > 0 {
		return
	}
	v := setting("failover")
	if v == "" {
		return
	}
	ids := splitList(v)
	if err := store.SetFailover(ids); err != nil && diagLog != nil {
		diagLog.Warn("failover config ignored", map[string]string{"error": err.Error()})
	}
}

// applyAccountCeiling tightens the run's dollar budget to the active account's
// spend ceiling (AUTH-14): the smaller of the two bounds wins, so neither the
// account ceiling nor budget.dollars is exceeded. The subscription
// remaining-fraction floor is enforced where live quota is read (AUTH-15), which
// needs a funded account.
func applyAccountCeiling(b gloop.Budget, store *account.Store) gloop.Budget {
	a, ok := store.Active()
	if !ok {
		return b
	}
	c, ok := store.Ceiling(a.ID)
	if !ok || c.MaxDollars <= 0 {
		return b
	}
	if b.MaxDollars == 0 || c.MaxDollars < b.MaxDollars {
		b.MaxDollars = c.MaxDollars
	}
	return b
}
