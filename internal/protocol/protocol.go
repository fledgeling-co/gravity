// Package protocol is Gravity's stream-json event schema (CLI-6). A headless run
// with --output-format=stream-json emits exactly one JSON object per event, each
// carrying a schema version so a consumer can pin to it. The event set is fixed:
// turn start, model delta, tool call, tool result, plan update, topic update,
// usage, and the terminal outcome. The schema is documented in docs/protocol.md.
package protocol

import (
	"encoding/json"
	"fmt"
	"io"
	"sync"
)

// SchemaVersion is the stream-json schema version, bumped on any breaking change.
// It rides every event so a consumer can pin (CLI-6, SESS-6).
const SchemaVersion = 1

// EventType names a stream-json event. The set is closed.
type EventType string

const (
	TurnStart   EventType = "turn_start"
	ModelDelta  EventType = "model_delta"
	ToolCall    EventType = "tool_call"
	ToolResult  EventType = "tool_result"
	PlanUpdate  EventType = "plan_update"
	TopicUpdate EventType = "topic_update"
	Usage       EventType = "usage"
	Outcome     EventType = "outcome"
)

// AllTypes is every event type, for validation and tests.
var AllTypes = []EventType{
	TurnStart, ModelDelta, ToolCall, ToolResult, PlanUpdate, TopicUpdate, Usage, Outcome,
}

// Valid reports whether t is a known event type.
func (t EventType) Valid() bool {
	for _, k := range AllTypes {
		if k == t {
			return true
		}
	}
	return false
}

// Event is one stream-json line. Schema and Type are always set; Turn is the
// 1-based turn index; Data carries the type-specific payload.
type Event struct {
	Schema int            `json:"schema"`
	Type   EventType      `json:"type"`
	Turn   int            `json:"turn"`
	Data   map[string]any `json:"data,omitempty"`
}

// Writer serialises events as newline-delimited JSON to an output stream. It is
// safe for concurrent use so tool goroutines can emit without interleaving a
// half-written line.
type Writer struct {
	mu  sync.Mutex
	enc *json.Encoder
}

// NewWriter builds a Writer over w. json.Encoder writes a trailing newline per
// Encode, giving one object per line.
func NewWriter(w io.Writer) *Writer {
	return &Writer{enc: json.NewEncoder(w)}
}

// Emit writes one event, filling Schema. An unknown type is a programmer error
// and is reported rather than written, so a malformed stream never ships.
func (w *Writer) Emit(ev Event) error {
	if !ev.Type.Valid() {
		return fmt.Errorf("protocol: unknown event type %q", ev.Type)
	}
	ev.Schema = SchemaVersion
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.enc.Encode(ev)
}

// Helpers for the common events, so call sites cannot misspell a type.

func (w *Writer) TurnStart(turn int) error {
	return w.Emit(Event{Type: TurnStart, Turn: turn})
}

func (w *Writer) ModelDelta(turn int, text string) error {
	return w.Emit(Event{Type: ModelDelta, Turn: turn, Data: map[string]any{"text": text}})
}

func (w *Writer) ToolCall(turn int, name string, args map[string]any) error {
	return w.Emit(Event{Type: ToolCall, Turn: turn, Data: map[string]any{"name": name, "args": args}})
}

func (w *Writer) ToolResult(turn int, name string, ok bool, bytes int, artifact string) error {
	d := map[string]any{"name": name, "ok": ok, "bytes": bytes}
	if artifact != "" {
		d["artifact"] = artifact
	}
	return w.Emit(Event{Type: ToolResult, Turn: turn, Data: d})
}

func (w *Writer) Usage(turn, input, cached, output, thought int, dollars float64) error {
	return w.Emit(Event{Type: Usage, Turn: turn, Data: map[string]any{
		"input": input, "cached": cached, "output": output, "thought": thought, "dollars": dollars,
	}})
}

// PlanUpdate reports the plan after update_plan changed it: each item's id,
// text and status.
func (w *Writer) PlanUpdate(turn int, items []map[string]any) error {
	return w.Emit(Event{Type: PlanUpdate, Turn: turn, Data: map[string]any{"items": items}})
}

// TopicUpdate reports the session's topic after update_topic set it.
func (w *Writer) TopicUpdate(turn int, title, summary string) error {
	d := map[string]any{"title": title}
	if summary != "" {
		d["summary"] = summary
	}
	return w.Emit(Event{Type: TopicUpdate, Turn: turn, Data: d})
}

// Outcome ends the stream with the run's outcome, its exit code, and the reason
// when the outcome carries one (a blocker, the budget that ran out).
func (w *Writer) Outcome(turn int, outcome string, exitCode int, reason string) error {
	d := map[string]any{"outcome": outcome, "exit_code": exitCode}
	if reason != "" {
		d["reason"] = reason
	}
	return w.Emit(Event{Type: Outcome, Turn: turn, Data: d})
}
