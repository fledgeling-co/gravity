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

// stripControl removes ANSI escape sequences and other control characters except
// tab, so nothing in the output moves the cursor or repaints (TUI-13).
func stripControl(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	runes := []rune(s)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if r == 0x1b { // ESC: skip a CSI/OSC sequence
			i = skipEscape(runes, i)
			continue
		}
		if r == '\n' || r == '\t' {
			b.WriteRune(r)
			continue
		}
		if r < 0x20 || r == 0x7f {
			continue // other control characters are dropped
		}
		b.WriteRune(r)
	}
	return b.String()
}

// skipEscape advances past an ANSI escape sequence beginning at i (the ESC), and
// returns the index of its last consumed rune.
func skipEscape(runes []rune, i int) int {
	if i+1 >= len(runes) {
		return i
	}
	switch runes[i+1] {
	case '[': // CSI: ESC [ ... final-byte in @-~
		j := i + 2
		for j < len(runes) && !(runes[j] >= 0x40 && runes[j] <= 0x7e) {
			j++
		}
		return j
	case ']': // OSC: ESC ] ... BEL or ST
		j := i + 2
		for j < len(runes) && runes[j] != 0x07 && runes[j] != 0x1b {
			j++
		}
		return j
	default:
		return i + 1
	}
}
