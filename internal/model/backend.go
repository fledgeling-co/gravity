package model

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Backends and the Cloud Code Assist envelope (PRD §8.1, §8.4). Backends differ
// only in auth, endpoint and envelope; the canonical history (content/part) and
// the signature rules are shared (MODEL-1).

// BackendKind names a transport.
type BackendKind string

const (
	BackendSubscription BackendKind = "subscription" // Cloud Code v1internal (presents as agy)
	BackendAPIKey       BackendKind = "api-key"      // Go SDK, Gemini API
	BackendVertex       BackendKind = "vertex"       // Go SDK, Vertex AI
	BackendGateway      BackendKind = "gateway"      // OpenAI-compatible gateway (MODEL-10)
	BackendACP          BackendKind = "acp"          // agy over ACP (MODEL-9)
)

// Metered reports whether a backend bills per token.
func (b BackendKind) Metered() bool {
	return b == BackendAPIKey || b == BackendVertex || b == BackendGateway
}

// Cloud Code Assist endpoints (AUTH-1, P7). The daily host is selectable.
const (
	CloudCodeHost      = "https://cloudcode-pa.googleapis.com"
	CloudCodeDailyHost = "https://daily-cloudcode-pa.googleapis.com"
)

// StreamGenerateContentURL is the subscription streaming endpoint; ?alt=sse is
// required (AUTH-1, P7).
func StreamGenerateContentURL(host string) string {
	return host + "/v1internal:streamGenerateContent?alt=sse"
}

// LoadCodeAssistURL is the bootstrap endpoint (P7).
func LoadCodeAssistURL(host string) string { return host + "/v1internal:loadCodeAssist" }

// FetchAvailableModelsURL is the gated model-list endpoint (P7, AUTH-15).
func FetchAvailableModelsURL(host string) string { return host + "/v1internal:fetchAvailableModels" }

// ModelInfo is the model block fetchAvailableModels returns, reduced to the two
// fields a model call reads (P7).
type ModelInfo struct {
	ModelEnum       string `json:"modelEnum"`
	MaxOutputTokens int    `json:"maxOutputTokens"`
}

// The Cloud Code streamGenerateContent envelope (AUTH-10, §8.4). The shape below
// is agy's own, measured against agy 1.5.14 on 2026-11-22 by pointing it at a
// local forwarder and reading six models over two user turns
// Antigravity envelope shape for the Cloud Code Assist streaming endpoint (PRD §8.4).
// deferred (§24 q9). The api-key and Vertex backends send the bare body without
// this envelope.
//
// Top level: project, requestId, request, model, userAgent "antigravity",
// requestType "agent". The inner request carries contents, systemInstruction
// (role "user"), tools, labels, generationConfig and sessionId.

// ThinkingConfig is generationConfig.thinkingConfig as agy sends it: includeThoughts
// true, and thinkingLevel from the model id's suffix — "LOW"/"MEDIUM"/"HIGH" as a
// string, or the integer 100 for xhigh (P7, measured 2026-11-22).
type ThinkingConfig struct {
	IncludeThoughts bool `json:"includeThoughts"`
	ThinkingLevel   any  `json:"thinkingLevel,omitempty"`
}

// EnvelopeGenerationConfig is the request's generationConfig. It carries no
// temperature/top_p/top_k (MODEL-4).
type EnvelopeGenerationConfig struct {
	MaxOutputTokens int             `json:"maxOutputTokens,omitempty"`
	ThinkingConfig  *ThinkingConfig `json:"thinkingConfig,omitempty"`
}

// SystemInstruction is request.systemInstruction; agy sends role "user".
type SystemInstruction struct {
	Role  string `json:"role"`
	Parts []Part `json:"parts"`
}

// EnvelopeRequest is the inner request agy wraps (measured 2026-11-22). Tools is
// the pre-shaped tool block the caller supplies (left as an opaque value so this
// package does not depend on the tools package); nil omits it.
type EnvelopeRequest struct {
	Contents          []Content                `json:"contents"`
	SystemInstruction *SystemInstruction       `json:"systemInstruction,omitempty"`
	Tools             any                      `json:"tools,omitempty"`
	Labels            map[string]string        `json:"labels"`
	GenerationConfig  EnvelopeGenerationConfig `json:"generationConfig"`
	SessionID         string                   `json:"sessionId"`
}

// Envelope is the top-level Cloud Code streamGenerateContent body (AUTH-10, P7).
type Envelope struct {
	Project     string          `json:"project,omitempty"`
	RequestID   string          `json:"requestId"`
	Request     EnvelopeRequest `json:"request"`
	Model       string          `json:"model"`
	UserAgent   string          `json:"userAgent"`
	RequestType string          `json:"requestType"`
}

// EnvelopeParams are the per-call inputs NewEnvelope needs beyond the Request:
// the conversation ids (one set per conversation, so Google keeps one session for
// the server-side prompt cache), the bootstrap project and model enum, the
// transcript counters agy encodes into requestId and labels, and the pre-shaped
// tool block.
type EnvelopeParams struct {
	Project         string // from loadCodeAssist; "" omits it (noProject)
	SessionID       string // signed 64-bit decimal, one per conversation
	CascadeID       string // uuid, one per conversation
	TrajectoryID    string // uuid, one per conversation
	EpochMs         int64
	ContentCount    int    // len(contents): feeds requestId and last_step_index
	PriorModelCalls int    // model calls already in the transcript: feeds labels.request_id
	ModelEnum       string // from fetchAvailableModels; "" omits the model_enum label
	Tools           any    // pre-shaped tool block; nil omits it
}

// NewEnvelope builds the agy-shaped envelope for a request on the subscription
// path (AUTH-10), matching the fields and formats measured from agy 1.5.14
// (2026-11-22). The labels mark whether a non-Gemini or Claude model was used, as
// agy's own labels do, so a Gemini call through this path is labelled the way agy
// labels it.
func NewEnvelope(r Request, p EnvelopeParams) Envelope {
	r = r.WithDefaults()
	lower := strings.ToLower(r.Model)
	claude := strings.HasPrefix(lower, "claude")
	labels := map[string]string{
		"cascade_id":               p.CascadeID,
		"root_cascade_id":          p.CascadeID,
		"trajectory_id":            p.TrajectoryID,
		"last_step_index":          strconv.Itoa(max(0, p.ContentCount-1)),
		"request_id":               fmt.Sprintf("%s-%d", p.TrajectoryID, max(0, p.PriorModelCalls)),
		"used_claude":              boolString(claude),
		"used_claude_conservative": boolString(claude),
		"used_non_gemini_model":    boolString(!strings.HasPrefix(lower, "gemini")),
	}
	if p.ModelEnum != "" {
		labels["model_enum"] = p.ModelEnum
	}
	var sys *SystemInstruction
	if strings.TrimSpace(r.System) != "" {
		sys = &SystemInstruction{Role: "user", Parts: []Part{{Text: r.System}}}
	}
	var think *ThinkingConfig
	if lvl := thinkingLevelValue(r.Config.Thinking); lvl != nil {
		think = &ThinkingConfig{IncludeThoughts: true, ThinkingLevel: lvl}
	}
	return Envelope{
		Project:     p.Project,
		RequestID:   fmt.Sprintf("agent/%s/%d/%s/%d", p.CascadeID, p.EpochMs, p.TrajectoryID, max(1, p.ContentCount)),
		Model:       r.Model,
		UserAgent:   "antigravity",
		RequestType: "agent",
		Request: EnvelopeRequest{
			Contents:          r.Contents,
			SystemInstruction: sys,
			Tools:             p.Tools,
			Labels:            labels,
			GenerationConfig: EnvelopeGenerationConfig{
				MaxOutputTokens: r.Config.MaxOutputTokens,
				ThinkingConfig:  think,
			},
			SessionID: p.SessionID,
		},
	}
}

// thinkingLevelValue encodes the request's thinking level the way agy sends it in
// thinkingConfig.thinkingLevel: an uppercase string, or the integer 100 for xhigh
// (P7). An unset level returns nil so the field is omitted.
func thinkingLevelValue(l ThinkingLevel) any {
	switch l {
	case ThinkingLow:
		return "LOW"
	case ThinkingMedium:
		return "MEDIUM"
	case ThinkingHigh:
		return "HIGH"
	case ThinkingXHigh:
		return 100
	default:
		return nil
	}
}

func boolString(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// Output and timeout budgets (MODEL-6).
const (
	// HTTPTimeout is the minimum model-call HTTP timeout: thinking + output share
	// the cap, and agentic coding runs long.
	HTTPTimeout = 15 * time.Minute
)

// GeminiAPIHost is the public Gemini API host (api-key and the default for the
// Go SDK path).
const GeminiAPIHost = "https://generativelanguage.googleapis.com"

// ValidateModelPathSegment reports whether modelID is a single safe URL path
// segment (non-empty, not "." or "..", and free of path/query/fragment/control
// or whitespace characters).
func ValidateModelPathSegment(modelID string) error {
	if modelID == "" || modelID == "." || modelID == ".." {
		return fmt.Errorf("invalid model id %q", modelID)
	}
	for _, r := range modelID {
		if r == '/' || r == '\\' || r == '?' || r == '#' || r <= 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || unicode.IsSpace(r) {
			return fmt.Errorf("invalid model id: contains disallowed character")
		}
	}
	return nil
}

// BuildAPIKeyStreamURL validates and escapes modelID and builds the public
// generateContent streaming endpoint for a model on the api-key backend
// (MODEL-1).
func BuildAPIKeyStreamURL(host, modelID string) (string, error) {
	if err := ValidateModelPathSegment(modelID); err != nil {
		return "", err
	}
	return strings.TrimRight(host, "/") + "/v1beta/models/" + url.PathEscape(modelID) + ":streamGenerateContent?alt=sse", nil
}

// APIKeyStreamURL is the public generateContent streaming endpoint for a model
// on the api-key backend; ?alt=sse requests the SSE stream (MODEL-1). It
// returns "" when modelID is not a valid single path segment so callers fail
// closed before sending any authenticated request.
func APIKeyStreamURL(host, modelID string) string {
	u, err := BuildAPIKeyStreamURL(host, modelID)
	if err != nil {
		return ""
	}
	return u
}
