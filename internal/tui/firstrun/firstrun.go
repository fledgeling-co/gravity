// Package firstrun renders Gravity's first-run header (PRD main-empty): the
// launch animation, the wordmark, a context line and a starter hint. The input,
// the command palette and the status line are rendered by the app's shared footer
// so they sit directly above the prompt in every state.
package firstrun

import (
	"strings"

	"github.com/lprhodes/gravity/internal/theme"
)

// Context is the live header data the first-run screen shows.
type Context struct {
	Model string
	Mode  string
	Dir   string
	Anim  string // the current launch-animation frame, rendered above the wordmark
}

// View renders the first-run header. width is the usable content width.
func View(st theme.Styles, width int, c Context) string {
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

	var lines []string
	if strings.TrimSpace(c.Anim) != "" {
		lines = append(lines, c.Anim)
	}
	lines = append(lines,
		st.Accent.Render("gravity"),
		st.Dim.Render(header),
		"",
		st.Text.Render("ask it to build, fix or explain something — for example"),
		st.Dim.Render("  add a rate limiter to the login route and test it"),
		st.Dim.Render("  type / to see commands"),
	)
	return strings.Join(lines, "\n")
}
