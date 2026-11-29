package tui

import (
	"io"
	"strings"
)

// Screen-reader mode (TUI-13). With --screen-reader, Gravity renders a linear,
// append-only transcript: each piece of output is written once, in order, with no
// cursor movement, no alternate screen, no spinners and no in-place repaint — so a
// screen reader reads a stable, growing document rather than a 2D grid that
// rewrites itself. This type replaces the Bubble Tea render loop in that mode.

// ScreenReader is the append-only renderer used in screen-reader mode (TUI-13).
type ScreenReader struct {
	w       io.Writer
	lastEnd bool // whether the last write ended with a newline
}

// NewScreenReader builds a screen-reader renderer over w.
func NewScreenReader(w io.Writer) *ScreenReader {
	return &ScreenReader{w: w, lastEnd: true}
}

// Line appends one labelled line (TUI-13). The label names the source — "you",
// "gravity", "tool", "error" — so the role is spoken rather than conveyed by
// colour or position. Output is plain text with no control sequences.
func (s *ScreenReader) Line(label, text string) {
	s.ensureLineStart()
	out := text
	if label != "" {
		out = label + ": " + text
	}
	io.WriteString(s.w, stripControl(out)+"\n")
	s.lastEnd = true
}

// Stream appends a fragment of streamed model text without a trailing newline, so
// a reply arrives as one growing paragraph rather than one line per token (TUI-13).
// It still emits no cursor movement — the terminal simply advances.
func (s *ScreenReader) Stream(text string) {
	io.WriteString(s.w, stripControl(text))
	s.lastEnd = strings.HasSuffix(text, "\n")
}

// EndStream closes a streamed reply with a newline if one is pending.
func (s *ScreenReader) EndStream() { s.ensureLineStart() }

func (s *ScreenReader) ensureLineStart() {
	if !s.lastEnd {
		io.WriteString(s.w, "\n")
		s.lastEnd = true
	}
}

// stripControl removes every 7-bit and 8-bit escape sequence (CSI, OSC, DCS,
// SOS, PM, APC including ST-terminated strings), C0/C1 control characters and
// bidi controls except newline and tab, so nothing in the output moves the
// cursor, repaints, or writes the clipboard (TUI-13, SEC-3).
func stripControl(s string) string { return sanitizeTerminal(s, screenReaderOpts) }

var screenReaderOpts = sanitizeOpts{Newline: "\n", Tab: "\t", KeepInvalid: true}
