package model

import "time"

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

// ModelInfo is the envelope's model block (AUTH-10, P7).
type ModelInfo struct {
	ModelEnum       string `json:"modelEnum"`
	MaxOutputTokens int    `json:"maxOutputTokens"`
}

// Envelope wraps a generateContent body for the Cloud Code Assist path (AUTH-10,
// P7). The api-key and Vertex backends send the body without this envelope.
type Envelope struct {
	SessionID    string            `json:"sessionId"`
	CascadeID    string            `json:"cascadeId"`
	TrajectoryID string            `json:"trajectoryId"`
	ModelInfo    ModelInfo         `json:"modelInfo"`
	EpochMs      int64             `json:"epochMs"`
	Labels       map[string]string `json:"labels"`
	Contents     []Content         `json:"contents"`
	System       string            `json:"systemInstruction,omitempty"`
}

// NewEnvelope builds an envelope for a request on the subscription path (AUTH-10).
// Labels carry used_non_gemini_model, model_enum and request_id, as agy's do.
func NewEnvelope(sessionID, cascadeID, trajectoryID, requestID string, r Request, epochMs int64) Envelope {
	return Envelope{
		SessionID:    sessionID,
		CascadeID:    cascadeID,
		TrajectoryID: trajectoryID,
		ModelInfo:    ModelInfo{ModelEnum: r.Model, MaxOutputTokens: r.Config.MaxOutputTokens},
		EpochMs:      epochMs,
		Labels: map[string]string{
			"used_non_gemini_model": "false",
			"model_enum":            r.Model,
			"request_id":            requestID,
		},
		Contents: r.Contents,
		System:   r.System,
	}
}

// Output and timeout budgets (MODEL-6).
const (
	// HTTPTimeout is the minimum model-call HTTP timeout: thinking + output share
	// the cap, and agentic coding runs long.
	HTTPTimeout = 15 * time.Minute
	// BackgroundDecodeThreshold is the output-token count above which Gravity uses
	// background long decode and concatenates continuation hops.
	BackgroundDecodeThreshold = 65536
)

// NeedsBackgroundDecode reports whether an expected output size requires the
// background long-decode path (MODEL-6).
func NeedsBackgroundDecode(expectedOutputTokens int) bool {
	return expectedOutputTokens > BackgroundDecodeThreshold
}

// GeminiAPIHost is the public Gemini API host (api-key and the default for the
// Go SDK path).
const GeminiAPIHost = "https://generativelanguage.googleapis.com"

// APIKeyStreamURL is the public generateContent streaming endpoint for a model
// on the api-key backend; ?alt=sse requests the SSE stream (MODEL-1).
func APIKeyStreamURL(host, modelID string) string {
	return host + "/v1beta/models/" + modelID + ":streamGenerateContent?alt=sse"
}
