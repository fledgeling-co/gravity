// Package firstrun renders Gravity's first-run header (PRD main-empty, design of
// record docs/design/tui/specs/main-empty.json): the wordmark, a context line, a
// rule, a starter hint and the command hints. The launch animation, when it is
// playing, renders above it; the input, palette and keybar are the app's shared
// footer.
package firstrun

import (
	"os"
	"strings"

	"github.com/fledgeling-co/gravity/internal/theme"
	"github.com/fledgeling-co/gravity/internal/tui/termsafe"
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
	// Model, thinking level and directory come from config, flags and the
	// filesystem (a cloned repo's path can embed escapes): strip every escape
	// sequence and control rune before styling (SEC-3).
	c.Model, c.Thinking, c.Dir = termsafe.Inline(c.Model), termsafe.Inline(c.Thinking), termsafe.Inline(c.Dir)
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
	// The context line is one row: when it would wrap, cut the directory in the
	// middle so both its root and its leaf stay readable.
	prefix := "a coding agent for gemini  ·  " + model + "  ·  "
	if width > 0 {
		if room := width - len([]rune(prefix)); room < len([]rune(dir)) {
			dir = middleCut(dir, room)
		}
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
		st.Dim.Render(prefix+dir),
		st.Dim.Render(strings.Repeat("─", rule)),
		"",
		st.Text.Render("ask it to build, fix or explain something — for example"),
		st.Strong.Render("  add a rate limiter to the login route and test it"),
		"",
		st.Dim.Render("/help  commands    ·    /model  choose a model    ·    /usage  credits"),
	)
	return strings.Join(lines, "\n")
}

// middleCut shortens s to n runes by replacing its middle with "…".
func middleCut(s string, n int) string {
	r := []rune(s)
	if n <= 1 || len(r) <= n {
		if n <= 1 {
			return "…"
		}
		return s
	}
	head := (n - 1) / 2
	tail := n - 1 - head
	return string(r[:head]) + "…" + string(r[len(r)-tail:])
}
