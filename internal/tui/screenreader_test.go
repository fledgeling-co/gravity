package tui

import (
	"strings"
	"testing"
)

// TUI-13: screen-reader mode is linear and append-only with no control sequences.
func TestScreenReaderLinear(t *testing.T) {
	var b strings.Builder
	sr := NewScreenReader(&b)
	sr.Line("you", "fix the bug")
	sr.Stream("I ")
	sr.Stream("changed ")
	sr.Stream("the file")
	sr.EndStream()
	sr.Line("tool", "go test: ok")

	out := b.String()
	if strings.ContainsRune(out, 0x1b) {
		t.Error("screen-reader output must contain no escape sequences")
	}
	if !strings.Contains(out, "you: fix the bug\n") {
		t.Error("labelled line missing")
	}
	if !strings.Contains(out, "I changed the file\n") {
		t.Error("streamed reply should read as one line")
	}
	if !strings.HasSuffix(out, "tool: go test: ok\n") {
		t.Errorf("append-only order broken: %q", out)
	}
}

// Control sequences in model text are stripped, not rendered.
func TestScreenReaderStripsControl(t *testing.T) {
	var b strings.Builder
	sr := NewScreenReader(&b)
	sr.Line("gravity", "done\x1b[2J\x1b[Hmoved\x07 and \x1b]0;title\x07set")
	out := b.String()
	if strings.ContainsAny(out, "\x1b\x07") {
		t.Errorf("control bytes not stripped: %q", out)
	}
	if !strings.Contains(out, "donemoved and set") {
		t.Errorf("visible text lost: %q", out)
	}
}
