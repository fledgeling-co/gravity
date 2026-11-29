// Package termsafe is Gravity's single terminal-escape sanitizer (SEC-3).
//
// internal/tui (sanitize.go) and its subpackages (firstrun, splash) route every
// untrusted string through Sanitize before styling and printing it.
package termsafe

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Terminal-escape hygiene (SEC-3). Tool output, tool arguments, todo and topic
// text, diff lines, backend error messages, plugin/MCP metadata and model text
// all originate outside Gravity — a file being read, a command's output, a
// remote server, or a model that may have been prompt-injected — so every
// escape sequence and control character is removed before anything is styled
// and printed. Otherwise a crafted string could move the cursor, rewrite the
// screen, write the clipboard (OSC 52) or fake a prompt.
//
// This file is the package's single terminal sanitizer. Every surface — the
// transcript, markdown, pickers, panels, toasts, notifications, the status
// line, the diff viewer and screen-reader mode — routes through
// Sanitize so a fix here reaches all of them. It removes:
//
//   - complete and unterminated 7-bit escape sequences: CSI (ESC [), OSC
//     (ESC ]), DCS/SOS/PM/APC (ESC P, X, ^, _) terminated by BEL (OSC only),
//     ST (ESC \ or 8-bit 0x9c), and nF/Fp/Fe/Fs two-or-more byte escapes;
//   - the same sequences introduced by 8-bit C1 controls, whether raw bytes
//     (0x80..0x9f) or UTF-8 encoded (U+0080..U+009F);
//   - remaining C0 controls, DEL and C1 controls;
//   - Unicode bidi embedding/override/isolate controls and the BOM, which can
//     visually reorder text (Trojan Source).
//
// An unterminated string sequence (OSC/DCS/SOS/PM/APC) is consumed up to the
// next newline, so a stray introducer in streamed model text hides at most the
// rest of that line, never the rest of the reply; the introducer itself is
// always removed, so nothing that follows can be interpreted by the terminal.

// Opts selects how Sanitize treats whitespace and text that is
// safe but not plain.
type Opts struct {
	// Newline replaces '\n'. "\n" keeps line structure; " " flattens.
	Newline string
	// CR replaces '\r'. "" drops it.
	CR string
	// Tab replaces '\t'.
	Tab string
	// Collapse folds every run of whitespace into one space and trims the
	// ends (newline/cr/tab replacements are ignored when set).
	Collapse bool
	// KeepInvalid writes U+FFFD for invalid UTF-8 bytes instead of dropping
	// them, so lossy text stays legible.
	KeepInvalid bool
	// PrintableOnly drops runes that are neither printable nor whitespace.
	PrintableOnly bool
	// MaxRunes caps the output at that many runes, appending ellipsis when
	// truncated. 0 means no cap.
	MaxRunes int
	// Ellipsis is appended when MaxRunes truncates.
	Ellipsis string
}

var (
	// MultiLine keeps newlines and expands tabs (transcript text).
	MultiLine = Opts{Newline: "\n", Tab: "    ", KeepInvalid: true}
	// SingleLine flattens newlines and expands tabs (one-line fields).
	SingleLine = Opts{Newline: " ", CR: " ", Tab: "    ", KeepInvalid: true}
	// Collapsed folds all whitespace into single spaces and trims (metadata,
	// labels, titles).
	Collapsed = Opts{Collapse: true}
)

// Sanitize strips every terminal escape sequence and unsafe control
// rune from s according to o. It is the one audited scanner for Gravity's
// terminal UI.
func Sanitize(s string, o Opts) string {
	if s == "" {
		return ""
	}
	if !o.Collapse && o.MaxRunes == 0 && !needsSanitize(s, o) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	runes := 0
	truncated := false
	lastSpace := true
	write := func(str string) bool {
		if o.MaxRunes > 0 {
			n := utf8.RuneCountInString(str)
			if runes+n > o.MaxRunes {
				truncated = true
				return false
			}
			runes += n
		}
		b.WriteString(str)
		return true
	}
	writeRune := func(r rune) bool {
		if o.MaxRunes > 0 {
			if runes+1 > o.MaxRunes {
				truncated = true
				return false
			}
			runes++
		}
		b.WriteRune(r)
		return true
	}
loop:
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			i = skip7BitEscape(s, i)
			continue
		}
		if c1, w, ok := peekC1(s, i); ok {
			i = skip8BitEscape(s, i, c1, w)
			continue
		}
		r, sz := utf8.DecodeRuneInString(s[i:])
		i += sz
		if r == utf8.RuneError && sz == 1 {
			if o.KeepInvalid && !o.Collapse {
				if !writeRune(utf8.RuneError) {
					break loop
				}
			}
			continue
		}
		if o.Collapse && (r == '\r' || r == '\n' || r == '\t' || unicode.IsSpace(r)) {
			if !lastSpace {
				if !writeRune(' ') {
					break loop
				}
				lastSpace = true
			}
			continue
		}
		var ok bool
		switch {
		case r == '\n':
			ok = write(o.Newline)
		case r == '\r':
			ok = write(o.CR)
		case r == '\t':
			ok = write(o.Tab)
		case isControlRune(r) || isBidiControl(r):
			continue
		case o.PrintableOnly && !unicode.IsPrint(r) && !unicode.IsSpace(r):
			continue
		default:
			ok = writeRune(r)
			lastSpace = false
		}
		if !ok {
			break loop
		}
	}
	out := b.String()
	if o.Collapse {
		out = strings.TrimSpace(out)
	}
	if truncated {
		out += o.Ellipsis
	}
	return out
}

// needsSanitize reports whether s contains anything Sanitize would
// change under o; it keeps the hot transcript path allocation-free for plain
// text.
func needsSanitize(s string, o Opts) bool {
	for i := 0; i < len(s); {
		c := s[i]
		if c < utf8.RuneSelf {
			switch {
			case c == '\n':
				if o.Newline != "\n" {
					return true
				}
			case c < 0x20 || c == 0x7f:
				return true
			}
			i++
			continue
		}
		r, sz := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError || isControlRune(r) || isBidiControl(r) {
			return true
		}
		if o.PrintableOnly && !unicode.IsPrint(r) && !unicode.IsSpace(r) {
			return true
		}
		i += sz
	}
	return false
}

func isControlRune(r rune) bool {
	return r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f)
}

// isBidiControl reports Unicode bidi embedding/override/isolate controls,
// directional marks and the BOM.
func isBidiControl(r rune) bool {
	return (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) ||
		r == 0x200e || r == 0x200f || r == 0x061c || r == 0xfeff
}

// peekC1 reports an 8-bit C1 control at s[i], either a raw byte 0x80..0x9f or
// its UTF-8 encoding (0xc2 0x80..0x9f), returning the C1 value and its width.
func peekC1(s string, i int) (byte, int, bool) {
	b := s[i]
	if b >= 0x80 && b <= 0x9f {
		return b, 1, true
	}
	if b == 0xc2 && i+1 < len(s) && s[i+1] >= 0x80 && s[i+1] <= 0x9f {
		return s[i+1], 2, true
	}
	return 0, 0, false
}

// skip7BitEscape returns the index just past the escape sequence whose ESC is
// at s[i].
func skip7BitEscape(s string, i int) int {
	i++
	if i >= len(s) {
		return i
	}
	switch s[i] {
	case '[':
		return skipCSI(s, i+1)
	case ']':
		return skipStringSeq(s, i+1, true)
	case 'P', 'X', '^', '_':
		return skipStringSeq(s, i+1, false)
	default:
		if s[i] >= 0x20 && s[i] <= 0x2f { // nF: intermediates then a final byte
			for i < len(s) && s[i] >= 0x20 && s[i] <= 0x2f {
				i++
			}
			if i < len(s) && s[i] >= 0x30 && s[i] <= 0x7e {
				i++
			}
			return i
		}
		if s[i] >= 0x30 && s[i] <= 0x7e { // Fp/Fe/Fs two-byte escape
			return i + 1
		}
		return i
	}
}

// skip8BitEscape returns the index just past the sequence introduced by the C1
// control c1 (of encoded width) at s[i].
func skip8BitEscape(s string, i int, c1 byte, width int) int {
	i += width
	switch c1 {
	case 0x9b: // CSI
		return skipCSI(s, i)
	case 0x9d: // OSC
		return skipStringSeq(s, i, true)
	case 0x90, 0x98, 0x9e, 0x9f: // DCS, SOS, PM, APC
		return skipStringSeq(s, i, false)
	default:
		return i
	}
}

// skipCSI consumes CSI parameter, intermediate and final bytes. A malformed or
// truncated sequence stops at the first byte outside those ranges.
func skipCSI(s string, i int) int {
	for i < len(s) && s[i] >= 0x30 && s[i] <= 0x3f {
		i++
	}
	for i < len(s) && s[i] >= 0x20 && s[i] <= 0x2f {
		i++
	}
	if i < len(s) && s[i] >= 0x40 && s[i] <= 0x7e {
		i++
	}
	return i
}

// skipStringSeq consumes an OSC/DCS/SOS/PM/APC payload through its terminator
// (ST as ESC \ or 0x9c, or BEL when allowBEL). An unterminated payload ends at
// the next newline or ESC, which is left in place.
func skipStringSeq(s string, i int, allowBEL bool) int {
	for i < len(s) {
		switch {
		case s[i] == '\n':
			return i
		case allowBEL && s[i] == 0x07:
			return i + 1
		case s[i] == 0x1b:
			if i+1 < len(s) && s[i+1] == '\\' {
				return i + 2
			}
			// A new ESC aborts the string (as terminals do); the caller
			// scans it as the start of the next sequence.
			return i
		}
		if c1, w, ok := peekC1(s, i); ok && c1 == 0x9c {
			return i + w
		}
		i++
	}
	return i
}

// Inline sanitizes a one-line label or metadata field, folding whitespace
// into single spaces and trimming the ends.
func Inline(s string) string { return Sanitize(s, Collapsed) }
