// Package firstrun renders Gravity's first-run screen (PRD main-empty): the
// wordmark, a context line, a starter hint, the input with the typed text, and
// the key hints. The context line and the input are real — the model, mode and
// working directory come from the session, and the input shows what the user has
// typed.
package firstrun

import (
	"strings"

	"github.com/lprhodes/gravity/internal/theme"
)

// Context is the live header data (model, mode, working directory) the first-run
// screen shows, so the line is real rather than a placeholder.
type Context struct {
	Model string
	Mode  string
	Dir   string
	Input string // what the user has typed so far
}

// View renders the first-run screen. width is the usable content width.
func View(st theme.Styles, width int, c Context) string {
	boxW := width - 2
	if boxW > 76 {
		boxW = 76
	}
	if boxW < 20 {
		boxW = 20
	}
	model := c.Model
	if model == "" {
		model = "gemini"
	}
	mode := c.Mode
	if mode == "" {
		mode = "ask"
	}
	dir := c.Dir
	if dir == "" {
		dir = "."
	}
	header := "a coding agent for gemini   ·   " + model + " · " + mode + "   ·   " + dir
	input := st.Focus.Width(boxW).Render(st.Accent.Render("› ") + st.Text.Render(c.Input))

	lines := []string{
		st.Accent.Render("gravity"),
		st.Dim.Render(header),
		"",
		st.Text.Render("ask it to build, fix or explain something — for example"),
		st.Dim.Render("  add a rate limiter to the login route and test it"),
		"",
		input,
		st.Dim.Render("/help  commands   ·   /model  choose a model   ·   /usage  credits"),
	}
	return strings.Join(lines, "\n")
}
