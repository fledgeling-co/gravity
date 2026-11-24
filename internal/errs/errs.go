// Package errs is Gravity's structured error model (PRD §17). Every error Gravity
// surfaces carries a canonical code, an actionable message, and an AIP-193
// ErrorInfo with a stable reason, the "gravity" domain, and string metadata.
//
// The reason is the stable identifier scripts key on; a given failure always
// uses the same (reason, code) pair (ERR-3), looked up from the catalogue so the
// mapping cannot drift. JSON output follows AIP-193 (ERR-1); the TUI renders the
// same error as what-happened / what-to-do / reason (ERR-4).
package errs

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
)

// Domain is the AIP-193 domain for every Gravity error (ERR-2).
const Domain = "gravity"

// Code is a canonical status, from the google.rpc.Code set AIP-193 uses.
type Code string

const (
	CodeInvalidArgument    Code = "INVALID_ARGUMENT"
	CodeFailedPrecondition Code = "FAILED_PRECONDITION"
	CodeOutOfRange         Code = "OUT_OF_RANGE"
	CodeUnauthenticated    Code = "UNAUTHENTICATED"
	CodePermissionDenied   Code = "PERMISSION_DENIED"
	CodeResourceExhausted  Code = "RESOURCE_EXHAUSTED"
	CodeNotFound           Code = "NOT_FOUND"
	CodeUnavailable        Code = "UNAVAILABLE"
	CodeAborted            Code = "ABORTED"
	CodeInternal           Code = "INTERNAL"
)

// Reason is a stable UPPER_SNAKE_CASE identifier (ERR-2). Reasons are declared
// in the catalogue (catalogue.go); construction validates against it (ERR-3).
type Reason string

// reasonRe is the ERR-2 shape: UPPER_SNAKE_CASE, at most 63 characters.
var reasonRe = regexp.MustCompile(`^[A-Z][A-Z0-9_]+[A-Z0-9]$`)

// metaKeyRe is the ERR-2 metadata-key shape: lowerCamelCase.
var metaKeyRe = regexp.MustCompile(`^[a-z][a-zA-Z0-9]*$`)

// Error is a Gravity error. It implements error and wraps an optional cause.
type Error struct {
	Reason   Reason
	Code     Code
	Message  string
	Metadata map[string]string
	cause    error
}

// New builds an error for a catalogued reason. The code is taken from the
// catalogue so a reason always carries the same code (ERR-3). It panics in tests
// via mustValid only when the reason is not catalogued or the metadata keys are
// malformed — both are programmer errors, caught by the ERR-5 audit test.
func New(reason Reason, message string, metadata map[string]string) *Error {
	entry, ok := catalogue[reason]
	if !ok {
		// An uncatalogued reason is a bug; surface it as INTERNAL rather than
		// inventing a code, and let the audit test (ERR-5) fail the build.
		return &Error{Reason: reason, Code: CodeInternal, Message: message, Metadata: metadata}
	}
	return &Error{Reason: reason, Code: entry.Code, Message: message, Metadata: metadata}
}

// Wrap attaches a cause to an error for Unwrap and %w chains.
func (e *Error) Wrap(cause error) *Error {
	e.cause = cause
	return e
}

// Error renders a one-line form: "message (REASON)".
func (e *Error) Error() string {
	if e.cause != nil {
		return fmt.Sprintf("%s (%s): %v", e.Message, e.Reason, e.cause)
	}
	return fmt.Sprintf("%s (%s)", e.Message, e.Reason)
}

// Unwrap returns the wrapped cause, if any.
func (e *Error) Unwrap() error { return e.cause }

// Fix returns the catalogued remedy sentence for the error's reason (ERR-4).
func (e *Error) Fix() string {
	if entry, ok := catalogue[e.Reason]; ok {
		return entry.Fix
	}
	return ""
}

// Render returns the three parts the TUI shows (ERR-4): what happened, what to
// do, and the reason code. The TUI dims the reason; callers that want a plain
// string use RenderLine.
func (e *Error) Render() (happened, todo string, reason Reason) {
	return e.Message, e.Fix(), e.Reason
}

// RenderLine is the plain-text one-line render: "<message> <fix> <REASON>".
func (e *Error) RenderLine() string {
	if fix := e.Fix(); fix != "" {
		return fmt.Sprintf("%s %s %s", e.Message, fix, e.Reason)
	}
	return fmt.Sprintf("%s %s", e.Message, e.Reason)
}

// aipEnvelope is the AIP-193 JSON shape (ERR-1).
type aipEnvelope struct {
	Error aipError `json:"error"`
}

type aipError struct {
	Code    Code        `json:"code"`
	Message string      `json:"message"`
	Details []aipDetail `json:"details"`
}

type aipDetail struct {
	Type     string            `json:"@type"`
	Reason   Reason            `json:"reason"`
	Domain   string            `json:"domain"`
	Metadata map[string]string `json:"metadata,omitempty"`
}

// MarshalJSON renders the AIP-193 envelope (ERR-1).
func (e *Error) MarshalJSON() ([]byte, error) {
	return json.Marshal(aipEnvelope{Error: aipError{
		Code:    e.Code,
		Message: e.Message,
		Details: []aipDetail{{
			Type:     "type.googleapis.com/google.rpc.ErrorInfo",
			Reason:   e.Reason,
			Domain:   Domain,
			Metadata: e.Metadata,
		}},
	}})
}

// ValidReason reports whether r matches the ERR-2 shape.
func ValidReason(r Reason) bool { return reasonRe.MatchString(string(r)) && len(r) <= 63 }

// ValidMetadataKey reports whether k is lowerCamelCase (ERR-2).
func ValidMetadataKey(k string) bool { return metaKeyRe.MatchString(k) }

// Reasons returns every catalogued reason, sorted, for the ERR-5 audit.
func Reasons() []Reason {
	out := make([]Reason, 0, len(catalogue))
	for r := range catalogue {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// aipErrorIn is the incoming error shape: Gemini carries status as a string
// (e.g. RESOURCE_EXHAUSTED) rather than Code, so Code is accepted loosely.
type aipErrorIn struct {
	Error struct {
		Code    int         `json:"code"`
		Message string      `json:"message"`
		Status  string      `json:"status"`
		Details []aipDetail `json:"details"`
	} `json:"error"`
}

// upstreamReasonMap is the ONLY path by which a backend's own reason string
// becomes a Gravity reason. It maps known upstream reasons to catalogued
// model-backend reasons; anything else becomes ReasonModelBackendError. A
// backend can never spoof a local reason (sandbox, policy, auth, edit) this way,
// which is the point: those reasons mean a local condition and must not be
// settable by a remote party.
var upstreamReasonMap = map[string]Reason{
	"RESOURCE_EXHAUSTED": ReasonModelRateLimited,
	"UNAVAILABLE":        ReasonModelUnavailable, // 503: the model is overloaded or briefly down
	// The subscription endpoint disabling an account for a terms-of-service
	// violation (403 PERMISSION_DENIED, reason TOS_VIOLATION, observed live
	// 2026-11-24). A backend reason, never a local one, so mapping it cannot let a
	// remote party forge a local condition.
	"TOS_VIOLATION": ReasonTOSViolation,
}

// ParseAIP decodes an AIP-193 error body returned by the model backend into an
// *Error (ERR-1, AUTH-11). A body that is not an AIP error returns nil, so the
// caller can fall back to a status-based message.
//
// Trust boundary: the body comes from the remote backend, so its reason string
// is never used directly. The reason is mapped from a small allowlist of known
// upstream reasons, or ReasonModelBackendError otherwise; the raw upstream reason
// is preserved under the namespaced metadata key `upstreamReason`, and metadata
// keys that are not valid lowerCamelCase (ERR-2) are dropped.
func ParseAIP(data []byte) *Error {
	var in aipErrorIn
	if err := json.Unmarshal(data, &in); err != nil || in.Error.Message == "" {
		return nil
	}

	var upstream string
	rawMeta := map[string]string{}
	for _, d := range in.Error.Details {
		if d.Reason != "" {
			upstream = string(d.Reason)
			for k, v := range d.Metadata {
				rawMeta[k] = v
			}
			break
		}
	}
	if upstream == "" {
		upstream = in.Error.Status
	}

	reason := ReasonModelBackendError
	for _, candidate := range []string{upstream, in.Error.Status} {
		if mapped, ok := upstreamReasonMap[candidate]; ok {
			reason = mapped
			break
		}
	}

	meta := map[string]string{}
	for k, v := range rawMeta {
		if ValidMetadataKey(k) {
			meta[k] = v
		}
	}
	if upstream != "" {
		meta["upstreamReason"] = upstream
	}
	return New(reason, in.Error.Message, meta)
}
