// Package model holds Gravity's canonical conversation shape — the
// generateContent content/part model (PRD MODEL-1) — and the invariants Gravity
// enforces before sending to Gemini, so a malformed turn is caught locally
// rather than as a 400. Backends (subscription, api-key, vertex) differ only in
// auth, endpoint and envelope; the history and these rules are shared (§8.1).
package model

// Role is the author of a turn.
type Role string

const (
	RoleUser  Role = "user"
	RoleModel Role = "model"
)

// InlineData carries verified base64-encoded multimodal payload bytes
// (PNG, JPEG, WebP, PDF) in Gemini's canonical generateContent wire shape (MM-1).
type InlineData struct {
	MIMEType string `json:"mimeType"`
	Data     string `json:"data"`
}

// Part is one piece of a turn. Exactly one of Text, InlineData, FunctionCall or
// FunctionResponse is set; Thought marks a reasoning part; ThoughtSignature is
// the opaque signature Gemini attaches and Gravity must preserve byte-identical
// (MODEL-2, MODEL-3, MM-1).
type Part struct {
	Text             string            `json:"text,omitempty"`
	InlineData       *InlineData       `json:"inlineData,omitempty"`
	Thought          bool              `json:"thought,omitempty"`
	FunctionCall     *FunctionCall     `json:"functionCall,omitempty"`
	FunctionResponse *FunctionResponse `json:"functionResponse,omitempty"`
	ThoughtSignature string            `json:"thoughtSignature,omitempty"`
}

// FunctionCall is a tool call the model emitted.
// FunctionCall is a tool call the model emitted. ID is the call id the backend
// assigns (the subscription/Cloud Code path sends one, which agy echoes on the
// result); "" on backends that send none.
type FunctionCall struct {
	ID   string         `json:"id,omitempty"`
	Name string         `json:"name"`
	Args map[string]any `json:"args,omitempty"`
}

// FunctionResponse is a tool result returned to the model. ID echoes the call id
// the backend assigned (AUTH-2: agy includes it), omitted when there is none.
type FunctionResponse struct {
	ID       string         `json:"id,omitempty"`
	Name     string         `json:"name"`
	Response map[string]any `json:"response,omitempty"`
}

// Content is one turn: a role and its parts.
type Content struct {
	Role  Role   `json:"role"`
	Parts []Part `json:"parts"`
}

// IsCall reports whether the part is a function call.
func (p Part) IsCall() bool { return p.FunctionCall != nil }

// IsResult reports whether the part is a function response.
func (p Part) IsResult() bool { return p.FunctionResponse != nil }
