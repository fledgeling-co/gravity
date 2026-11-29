package tui

import (
	"fmt"
	"strings"

	"github.com/fledgeling-co/gravity/internal/usage"
)

// Status holds the status-line fields (TUI-7): the active account, model,
// thinking level, permission mode, sandbox state, working-view size against its
// budget, the active model's remaining quota, the cached-token share of the last
// request, and session tokens and dollars.
type Status struct {
	Account       string
	Model         string
	Thinking      string
	Mode          string
	Sandbox       string // bwrap / partial / host / none
	ViewPct       int    // working-view fill against budget
	QuotaFraction float64
	CachedPct     int
	Tokens        int
	Dollars       float64
}

// WithQuota populates QuotaFraction from the lowest remaining model quota in r
// (TUI-7, AUTH-15).
func (s Status) WithQuota(r usage.Report) Status {
	if low, ok := r.LowestQuota(); ok {
		s.QuotaFraction = low.RemainingFraction
	}
	return s
}

// Render renders the status line (TUI-7). Every field is labelled, so its
// meaning does not depend on colour (TUI-18).
func (s Status) Render() string {
	return fmt.Sprintf(
		"%s · %s %s · %s · sandbox %s · ctx %d%% · quota %d%% · cache %d%% · %dk tok · $%.2f",
		s.Account, s.Model, s.Thinking, s.Mode, s.Sandbox, s.ViewPct,
		int(s.QuotaFraction*100+0.5), s.CachedPct, s.Tokens/1000, s.Dollars,
	)
}

// FormatUsageReport renders an honest funding/quota summary (AUTH-15, AUTH-16,
// AUTH-16a): per-model remaining quotas when present, observable rate-limit
// state and billing URL instead of a fabricated dollar balance, and an explicit
// notice when free-tier billing disables paid tools.
func FormatUsageReport(r usage.Report) string {
	var lines []string
	for _, q := range r.Quotas {
		pct := int(q.RemainingFraction*100 + 0.5)
		line := fmt.Sprintf("quota %s: %d%% remaining", sanitizeInline(q.Model), pct)
		if q.AtLimit() {
			line += " (at limit)"
		}
		if q.ResetTime != "" {
			line += " · resets " + sanitizeInline(q.ResetTime)
		}
		lines = append(lines, line)
	}
	if state := sanitizeInline(r.RateLimitState); state != "" {
		lines = append(lines, "rate-limit state: "+state)
	}
	billing := sanitizeInline(r.BillingLink)
	if billing == "" {
		billing = usage.BillingURL
	}
	lines = append(lines, "plan credits: not readable from the API — see "+billing)
	if !r.CanRunPaidTools() {
		lines = append(lines, "paid tools (Deep Research, media): billing not enabled — add billing at "+billing)
	}
	return strings.Join(lines, "\n")
}
