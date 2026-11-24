package protocol

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestEmitOnePerLine(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	if err := w.TurnStart(1); err != nil {
		t.Fatal(err)
	}
	if err := w.ModelDelta(1, "hello"); err != nil {
		t.Fatal(err)
	}
	if err := w.Outcome(1, "done", 0, ""); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(buf.String(), "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("want 3 lines, got %d:\n%s", len(lines), buf.String())
	}
	var first Event
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatal(err)
	}
	if first.Schema != SchemaVersion || first.Type != TurnStart || first.Turn != 1 {
		t.Errorf("first event = %+v", first)
	}
}

func TestEmitRejectsUnknownType(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	if err := w.Emit(Event{Type: "bogus", Turn: 1}); err == nil {
		t.Error("an unknown event type must be refused")
	}
	if buf.Len() != 0 {
		t.Error("a rejected event must not be written")
	}
}

func TestAllTypesValid(t *testing.T) {
	for _, ty := range AllTypes {
		if !ty.Valid() {
			t.Errorf("%s should be valid", ty)
		}
	}
	if EventType("nope").Valid() {
		t.Error("unknown type reported valid")
	}
}

func TestEveryEventCarriesSchema(t *testing.T) {
	var buf bytes.Buffer
	w := NewWriter(&buf)
	w.ToolCall(2, "run_command", map[string]any{"cmd": "go test"})
	w.ToolResult(2, "run_command", true, 1024, "")
	w.Usage(2, 100, 70, 20, 5, 0.01)
	for _, line := range strings.Split(strings.TrimRight(buf.String(), "\n"), "\n") {
		var e Event
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatal(err)
		}
		if e.Schema != SchemaVersion {
			t.Errorf("event %s missing schema", e.Type)
		}
	}
}
