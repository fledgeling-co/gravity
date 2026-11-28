package model

import (
	"fmt"

	"github.com/fledgeling-co/gravity/internal/errs"
)

// ThinkingLevel is the per-request reasoning effort (MODEL-5).
type ThinkingLevel string

const (
	ThinkingLow    ThinkingLevel = "low"
	ThinkingMedium ThinkingLevel = "medium"
	ThinkingHigh   ThinkingLevel = "high"
	// ThinkingXHigh is reachable only on the subscription (Cloud Code) path,
	// where it is sent as the integer 100 [P7]; the public API rejects it.
	ThinkingXHigh ThinkingLevel = "xhigh"
)

// PublicAPIValid reports whether the level is accepted by the public Gemini API.
func (l ThinkingLevel) PublicAPIValid() bool {
	return l == ThinkingLow || l == ThinkingMedium || l == ThinkingHigh
}

// Valid reports whether the level is known at all (includes subscription xhigh).
func (l ThinkingLevel) Valid() bool { return l.PublicAPIValid() || l == ThinkingXHigh }

// SubscriptionValue encodes the level for the Cloud Code path: xhigh becomes the
// integer string "100"; the rest pass through (P7).
func (l ThinkingLevel) SubscriptionValue() string {
	if l == ThinkingXHigh {
		return "100"
	}
	return string(l)
}

// DefaultMaxOutputTokens is the agentic-coding default Google recommends, because
// thinking and output share the cap (MODEL-6).
const DefaultMaxOutputTokens = 32768

// SubscriptionMaxOutputTokens is the maxOutputTokens the agy CLI sends on the
// subscription (Cloud Code) path, measured from a live agy streamGenerateContent
// request on 2026-11-26 (gemini-4-neon-xhigh). The present-as-agy path sends the
// same value so the request is indistinguishable from agy's (AUTH-2); the
// api-key path keeps the smaller recommended default.
const SubscriptionMaxOutputTokens = 262144

// GenerationConfig is the request configuration. It deliberately has no
// temperature, top_p or top_k fields: Gemini 4 ignores them and documents a
// future 400, so Gravity never sends them (MODEL-4).
type GenerationConfig struct {
	MaxOutputTokens int
	Thinking        ThinkingLevel
}

// Request is a model call in Gravity's internal shape; a backend adapts it to
// its own envelope.
type Request struct {
	Model    string
	System   string
	Contents []Content
	Config   GenerationConfig
}

// WithDefaults fills MaxOutputTokens when unset (MODEL-6).
func (r Request) WithDefaults() Request {
	if r.Config.MaxOutputTokens == 0 {
		r.Config.MaxOutputTokens = DefaultMaxOutputTokens
	}
	return r
}

// Validate enforces the request-level invariants (MODEL-4, MODEL-5): a request
// never ends with a model turn (prefill is unsupported), and the thinking level,
// if set, is known.
func (r Request) Validate() error {
	if len(r.Contents) == 0 {
		return fmt.Errorf("a request has no contents")
	}
	last := r.Contents[len(r.Contents)-1]
	if last.Role == RoleModel {
		return errs.New(errs.ReasonModelPrefillUnsupported,
			"a request must not end with a model turn", nil)
	}
	if r.Config.Thinking != "" && !r.Config.Thinking.Valid() {
		return errs.New(errs.ReasonInvalidThinkingLevel,
			"unknown thinking level "+string(r.Config.Thinking),
			map[string]string{"level": string(r.Config.Thinking)})
	}
	return nil
}
