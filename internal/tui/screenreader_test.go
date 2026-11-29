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

// Regression b6-001: strip 8-bit C1 CSI/OSC (raw & UTF-8), ST-terminated OSC
// without leaking trailing '\', DCS/APC/PM/SOS sequences, and BiDi overrides,
// while preserving newlines and tabs.
func TestScreenReaderStripsC1STOSCAndDCSAPC(t *testing.T) {
	var b strings.Builder
	sr := NewScreenReader(&b)
	poison := "ok1\u009b2J\u009b31m" +
		"ok2\x9b1m" +
		"ok3\u009d52;c;ZXY=\u009c" +
		"ok4\x1b]0;st-title\x1b\\" +
		"ok5\x1bPdcs-payload\x1b\\" +
		"ok6\x1b_apc-payload\x1b\\" +
		"ok7\x1b^pm-payload\x1b\\" +
		"ok8\x1bXsos-payload\x1b\\" +
		"ok9\u202e\u2066\tkept\nnext"
	sr.Line("gravity", poison)
	out := b.String()
	want := "gravity: ok1ok2ok3ok4ok5ok6ok7ok8ok9\tkept\nnext\n"
	if out != want {
		t.Fatalf("screenreader output mismatch:\ngot:  %q\nwant: %q", out, want)
	}
	for _, r := range out {
		if (r < 0x20 && r != '\n' && r != '\t') || r == 0x7f || (r >= 0x80 && r <= 0x9f) || r == 0x202e || r == 0x2066 {
			t.Fatalf("forbidden control/bidi rune U+%04X leaked: %q", r, out)
		}
	}
}
