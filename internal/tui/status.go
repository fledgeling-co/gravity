package tui

import "fmt"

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

// Render renders the status line (TUI-7). Every field is labelled, so its
// meaning does not depend on colour (TUI-18).
func (s Status) Render() string {
	return fmt.Sprintf(
		"%s · %s %s · %s · sandbox %s · ctx %d%% · quota %d%% · cache %d%% · %dk tok · $%.2f",
		s.Account, s.Model, s.Thinking, s.Mode, s.Sandbox, s.ViewPct,
		int(s.QuotaFraction*100+0.5), s.CachedPct, s.Tokens/1000, s.Dollars,
	)
}
