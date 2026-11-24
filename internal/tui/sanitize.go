package tui

import "strings"

// Terminal-escape hygiene (SEC-3). Tool output, tool arguments, todo and topic
// text, diff lines, backend error messages and model text all originate outside
// Gravity — a file being read, a command's output, a remote server, or a model
// that may have been prompt-injected — so control characters (C0 and C1,
// including ESC) are stripped before anything is styled and printed. Otherwise a
// crafted string could move the cursor, rewrite the screen or fake a prompt.

// clean strips control characters, keeping newlines and turning tabs into
// spaces, for multi-line text.
func clean(s string) string {
	if !hasControl(s) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n':
			b.WriteRune(r)
		case r == '\t':
			b.WriteString("    ")
		case r < 0x20 || (r >= 0x7f && r <= 0x9f):
			// dropped: C0, DEL and C1 controls, including ESC
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// cleanLine is clean for a single-line field: newlines become spaces.
func cleanLine(s string) string {
	return strings.ReplaceAll(clean(s), "\n", " ")
}

func hasControl(s string) bool {
	for _, r := range s {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			return true
		}
	}
	return false
}
