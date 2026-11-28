// Package ext holds Gravity's extensibility contracts (PRD §15.2): the lifecycle
// hook protocol (EXT-5, EXT-9). A hook is an executable Gravity runs with a JSON
// object on stdin and a bounded timeout; its exit code decides whether an action
// proceeds, and its stdout is treated as untrusted (SEC-3).
package ext

import (
	"encoding/json"
	"time"

	"github.com/fledgeling-co/gravity/internal/untrusted"
)

// HookEvent is a lifecycle event a hook can run on (EXT-5).
type HookEvent string

const (
	PreTool    HookEvent = "pre_tool"
	PostTool   HookEvent = "post_tool"
	UserPrompt HookEvent = "user_prompt"
	Stop       HookEvent = "stop"
)

// Valid reports whether e is a known event.
func (e HookEvent) Valid() bool {
	switch e {
	case PreTool, PostTool, UserPrompt, Stop:
		return true
	}
	return false
}

// HookTimeout is the default bound; a hook that overruns is killed and treated as
// a non-blocking error (EXT-9, the deadlock lesson from reading agy's version call).
const HookTimeout = 10 * time.Second

// HookInput is the JSON object a hook receives on stdin (EXT-9). The exact schema
// is frozen in docs/protocol.md.
type HookInput struct {
	Event     HookEvent       `json:"event"`
	SessionID string          `json:"session_id"`
	Turn      int             `json:"turn"`
	Tool      string          `json:"tool,omitempty"`
	Args      json.RawMessage `json:"args,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	ExitCode  *int            `json:"exit_code,omitempty"` // post_tool only
	Prompt    string          `json:"prompt,omitempty"`    // user_prompt only
	Outcome   string          `json:"outcome,omitempty"`   // stop only
}

// Encode renders the hook input as the JSON line sent to the hook's stdin.
func (h HookInput) Encode() ([]byte, error) { return json.Marshal(h) }

// HookDecision is the result of running a hook (EXT-5).
type HookDecision struct {
	Blocked bool   // a non-zero exit blocks the action
	Output  string // the hook's stdout: added context when allowed, the reason when blocked
}

// Decide maps a hook's exit code and stdout to a decision (EXT-5): exit 0 allows
// (stdout may add context the model sees), a non-zero exit blocks the action and
// returns stdout to the model as the reason.
func Decide(exitCode int, stdout string) HookDecision {
	return HookDecision{Blocked: exitCode != 0, Output: stdout}
}

// WrapUntrusted wraps a hook's stdout for the model as untrusted data (EXT-9,
// SEC-3), neutralising any framing tags so the hook output cannot forge or close
// a trusted block.
func WrapUntrusted(s string) (string, error) {
	return untrusted.Wrap("untrusted_context", s)
}
