// Package firstrun renders Gravity's first-run header (PRD main-empty, design of
// record docs/design/tui/specs/main-empty.json): the wordmark, a context line, a
// rule, a starter hint and the command hints. The launch animation, when it is
// playing, renders above it; the input, palette and keybar are the app's shared
// footer.
package firstrun

import (
	"os"
	"strings"

	"github.com/lprhodes/gravity/internal/theme"
)

// Context is the live header data the first-run screen shows.
type Context struct {
	Model    string
	Thinking string // "" when the model's default applies
	Dir      string
	Anim     string // the launch-animation frame while it plays, else ""
}

// View renders the first-run header. width is the terminal width.
func View(st theme.Styles, width int, c Context) string {
	model := c.Model
	if model == "" {
		model = "gemini"
	}
	if c.Thinking != "" {
		model += " · " + c.Thinking
	}
	dir := c.Dir
	if dir == "" {
		dir = "."
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" && strings.HasPrefix(dir, home) {
		dir = "~" + strings.TrimPrefix(dir, home)
	}
	rule := 44
	if width > 0 && width < rule {
		rule = width
	}

	var lines []string
	if strings.TrimSpace(c.Anim) != "" {
		lines = append(lines, c.Anim)
	}
	lines = append(lines,
		st.Accent.Render("gravity"),
		st.Dim.Render("a coding agent for gemini  ·  "+model+"  ·  "+dir),
		st.Dim.Render(strings.Repeat("─", rule)),
		"",
		st.Text.Render("ask it to build, fix or explain something — for example"),
		st.Strong.Render("  add a rate limiter to the login route and test it"),
		"",
		st.Dim.Render("/help  commands    ·    /model  choose a model    ·    /usage  credits"),
	)
	return strings.Join(lines, "\n")
}
