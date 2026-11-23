// Package usage reports Gravity's three fundings honestly (PRD §8.7): the
// subscription's real per-model remaining quota (AUTH-15), the api-key account's
// Google-AI-plan credits — reported as the observable rate-limit state plus a
// billing link rather than a fabricated dollar balance (AUTH-16) — and the fact
// that a free-tier account cannot run the paid tools (AUTH-16a).
package usage

// BillingURL is where the api-key dollar balance is actually managed (AUTH-16).
const BillingURL = "https://aistudio.google.com/billing"

// Quota is a subscription model's remaining quota (AUTH-15), read from
// fetchAvailableModels' quotaInfo after the loadCodeAssist bootstrap.
type Quota struct {
	Model             string
	RemainingFraction float64 // 0–1
	ResetTime         string
}

// AtLimit reports whether the model's quota is exhausted, a limit for failover
// (AUTH-13).
func (q Quota) AtLimit() bool { return q.RemainingFraction <= 0 }

// Report is what gty usage shows (AUTH-15, AUTH-16). It states what it can read
// and is honest about what it cannot: there is no documented programmatic read
// of the dollar balance, so the report links the billing page and gives the
// observable rate-limit state rather than inventing a number.
type Report struct {
	Quotas            []Quota // subscription, per model (AUTH-15)
	RateLimitState    string  // api-key observable state from 429s / response headers (AUTH-16)
	BillingLink       string  // where the dollar balance is managed (AUTH-16)
	FreeTierNoBilling bool    // AUTH-16a: billing is not set up
}

// NewReport builds a report with the billing link set.
func NewReport() Report { return Report{BillingLink: BillingURL} }

// CanRunPaidTools reports whether the paid tools (Deep Research, media) can run
// (AUTH-16a): a free-tier account without billing cannot.
func (r Report) CanRunPaidTools() bool { return !r.FreeTierNoBilling }

// LowestQuota returns the model with the least remaining subscription quota, for
// the status line and failover decisions (TUI-7, AUTH-13).
func (r Report) LowestQuota() (Quota, bool) {
	if len(r.Quotas) == 0 {
		return Quota{}, false
	}
	low := r.Quotas[0]
	for _, q := range r.Quotas[1:] {
		if q.RemainingFraction < low.RemainingFraction {
			low = q
		}
	}
	return low, true
}
