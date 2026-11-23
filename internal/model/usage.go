package model

// Usage is the token accounting read from every response (MODEL-7). InputTokens
// is the whole prompt count; CachedInputTokens is the cached subset of it;
// thinking tokens are billed at the output rate.
type Usage struct {
	InputTokens       int
	CachedInputTokens int
	OutputTokens      int
	ThoughtTokens     int
}

// Price is a per-model rate in dollars per million tokens (MODEL-7).
type Price struct {
	InputPerM       float64
	CachedInputPerM float64
	OutputPerM      float64 // output including thinking
}

// Cost computes the dollar cost of the usage at the given price. Cached input is
// billed at the cached rate, the rest of the input at the input rate, and output
// plus thinking at the output rate.
func (u Usage) Cost(p Price) float64 {
	uncached := u.InputTokens - u.CachedInputTokens
	if uncached < 0 {
		uncached = 0
	}
	out := u.OutputTokens + u.ThoughtTokens
	return (float64(uncached)*p.InputPerM +
		float64(u.CachedInputTokens)*p.CachedInputPerM +
		float64(out)*p.OutputPerM) / 1e6
}

// CachedFraction is the share of input tokens served from cache (TUI-7).
func (u Usage) CachedFraction() float64 {
	if u.InputTokens == 0 {
		return 0
	}
	return float64(u.CachedInputTokens) / float64(u.InputTokens)
}

// Total is every billable token.
func (u Usage) Total() int {
	return u.InputTokens + u.OutputTokens + u.ThoughtTokens
}

// Add accumulates another usage into this one.
func (u Usage) Add(o Usage) Usage {
	return Usage{
		InputTokens:       u.InputTokens + o.InputTokens,
		CachedInputTokens: u.CachedInputTokens + o.CachedInputTokens,
		OutputTokens:      u.OutputTokens + o.OutputTokens,
		ThoughtTokens:     u.ThoughtTokens + o.ThoughtTokens,
	}
}
