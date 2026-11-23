// Package firstrun renders Gravity's static first-run screen (PRD main-empty):
// the wordmark, a context line, a starter hint, the input, and the key hints.
// This first slice is static; input handling and the model backend arrive in M1.
package firstrun

import (
	"strings"

	"github.com/lprhodes/gravity/internal/theme"
)

// View renders the first-run screen. width is the usable content width.
func View(st theme.Styles, width int) string {
	boxW := width - 2
	if boxW > 76 {
		boxW = 76
	}
	if boxW < 20 {
		boxW = 20
	}
	input := st.Focus.Width(boxW).Render(st.Accent.Render("› "))

	lines := []string{
		st.Accent.Render("gravity"),
		st.Dim.Render("a coding agent for gemini   ·   argon · high   ·   ~/dev/acme-api"),
		"",
		st.Text.Render("ask it to build, fix or explain something — for example"),
		st.Dim.Render("  add a rate limiter to the login route and test it"),
		"",
		input,
		st.Dim.Render("/help  commands   ·   /model  choose a model   ·   /usage  credits"),
	}
	return strings.Join(lines, "\n")
}
