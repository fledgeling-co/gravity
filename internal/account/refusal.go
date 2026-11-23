package account

// Refusal handling (AUTH-11). When a backend refuses a request, Gravity ends the
// turn with the named reason and the fix; it never swaps to a different backend
// on its own. Account failover within the same backend is a separate, explicit
// mechanism the user opts into (AUTH-13, AdvanceFailover) and is not triggered
// here. Decided by panel on 23 November 2026 (docs/decisions/2026-11-23-authq9).

// RefusalReason names a backend refusal Gravity recognises.
type RefusalReason string

const (
	RefusalUnsupportedClient RefusalReason = "UNSUPPORTED_CLIENT"
	RefusalBootstrapDeclined RefusalReason = "BOOTSTRAP_DECLINED"
	RefusalNoProject         RefusalReason = "NO_PROJECT"
	RefusalModelNotOffered   RefusalReason = "MODEL_NOT_OFFERED"
	RefusalAuthExpired       RefusalReason = "SUBSCRIPTION_AUTH_EXPIRED"
	RefusalRateLimited       RefusalReason = "RATE_LIMITED"
	RefusalQuotaExhausted    RefusalReason = "QUOTA_EXHAUSTED"
	// RefusalTOSViolation is the subscription endpoint disabling an account for a
	// terms-of-service violation (a 403 PERMISSION_DENIED with reason TOS_VIOLATION,
	// observed live 2026-11-24). It is terminal and never swaps backend; the caller
	// also latches the account so later runs end before any network call (AUTH-13a).
	RefusalTOSViolation RefusalReason = "TOS_VIOLATION"
)

// RefusalDecision is how Gravity handles a refusal (AUTH-11). Terminal is always
// true — the turn ends; SwapBackend is always false — Gravity never changes the
// backend on its own. Fix is the exact next step shown to the user.
type RefusalDecision struct {
	Terminal    bool
	SwapBackend bool
	Fix         string
}

var refusalFixes = map[RefusalReason]string{
	RefusalUnsupportedClient: "the backend does not recognise this client; run gty doctor, then gty auth login to re-establish the agy identity",
	RefusalBootstrapDeclined: "the backend declined to bootstrap this account; check the account is entitled, then gty auth login",
	RefusalNoProject:         "no project is associated with this account; set one in AI Studio, then gty auth login",
	RefusalModelNotOffered:   "the backend does not offer this model for this account; choose another with gty models list",
	RefusalAuthExpired:       "your sign-in expired; run gty auth login to sign in again",
	RefusalRateLimited:       "the backend is rate-limiting; wait for the backoff, lower concurrency.max, or switch account with gty auth switch",
	RefusalQuotaExhausted:    "this account's quota is exhausted; wait for it to reset, raise the plan, or switch account with gty auth switch",
	RefusalTOSViolation:      "this account is disabled for a terms-of-service violation; appeal it, or use a different account with gty auth switch — gty will not call the backend on it again until you re-import it",
}

// Known reports whether r is a refusal Gravity recognises.
func (r RefusalReason) Known() bool { _, ok := refusalFixes[r]; return ok }

// DecideRefusal returns the handling for a refusal (AUTH-11). It always ends the
// turn and never swaps backend; an unknown refusal is still terminal, with a
// generic fix, rather than being retried or routed elsewhere.
func DecideRefusal(r RefusalReason) RefusalDecision {
	fix, ok := refusalFixes[r]
	if !ok {
		fix = "the backend refused the request; run gty doctor for the specific cause"
	}
	return RefusalDecision{Terminal: true, SwapBackend: false, Fix: fix}
}

// AllRefusals is every recognised refusal, for tests and docs.
var AllRefusals = []RefusalReason{
	RefusalUnsupportedClient, RefusalBootstrapDeclined, RefusalNoProject,
	RefusalModelNotOffered, RefusalAuthExpired, RefusalRateLimited, RefusalQuotaExhausted, RefusalTOSViolation,
}
