package tui

import "github.com/fledgeling-co/gravity/internal/tui/termsafe"

// Terminal-escape hygiene (SEC-3). Tool output, tool arguments, todo and topic
// text, diff lines, backend error messages, plugin/MCP metadata and model text
// all originate outside Gravity, so every escape sequence and control
// character is removed before anything is styled and printed. Every surface in
// this package — the transcript, markdown, pickers, panels, toasts,
// notifications, the status line, the diff viewer and screen-reader mode —
// routes through sanitizeTerminal, which is the single audited scanner in
// internal/tui/termsafe (shared with the firstrun subpackage), so one fix
// reaches all of them.

type sanitizeOpts = termsafe.Opts

var (
	multiLineOpts  = termsafe.MultiLine
	singleLineOpts = termsafe.SingleLine
	collapsedOpts  = termsafe.Collapsed
)

func sanitizeTerminal(s string, o sanitizeOpts) string { return termsafe.Sanitize(s, o) }

// clean sanitizes multi-line text: escape sequences and controls are removed,
// newlines kept and tabs turned into spaces.
func clean(s string) string { return sanitizeTerminal(s, multiLineOpts) }

// cleanLine is clean for a single-line field: newlines become spaces.
func cleanLine(s string) string { return sanitizeTerminal(s, singleLineOpts) }

// sanitizeInline sanitizes a one-line label or metadata field, folding all
// whitespace into single spaces and trimming the ends.
func sanitizeInline(s string) string { return sanitizeTerminal(s, collapsedOpts) }

// sanitizeInlineMax is sanitizeInline capped at max runes, appending ellipsis
// when truncated (0 = no cap).
func sanitizeInlineMax(s string, max int, ellipsis string) string {
	o := collapsedOpts
	o.MaxRunes = max
	o.Ellipsis = ellipsis
	return sanitizeTerminal(s, o)
}
