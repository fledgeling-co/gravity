// Package firstrun renders Gravity's first-run screen (PRD main-empty): the
// wordmark, a context line, a starter hint, the input with the typed text, and
// the key hints. The context line and the input are real — the model, mode and
// working directory come from the session, and the input shows what the user has
// typed. When no credential is configured, it renders the api-key entry variant
// instead, so a first run can be authenticated without leaving the TUI (AUTH-7).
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
	// NeedKey switches the screen to api-key entry: the prompt asks for a key and
	// the input is masked, because the typed value is a credential.
	NeedKey bool
	// Status is an optional line under the input — a stored-key confirmation or an
	// error from the last attempt.
	Status string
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

	if c.NeedKey {
		return renderKeyEntry(st, boxW, header, c)
	}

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

// renderKeyEntry draws the api-key entry variant. The typed value is a secret, so
// it is shown as masked bullets rather than in the clear.
func renderKeyEntry(st theme.Styles, boxW int, header string, c Context) string {
	masked := strings.Repeat("•", len([]rune(c.Input)))
	input := st.Focus.Width(boxW).Render(st.Accent.Render("› ") + st.Text.Render(masked))
	lines := []string{
		st.Accent.Render("gravity"),
		st.Dim.Render(header),
		"",
		st.Text.Render("Paste your Gemini API key and press enter to get started."),
		st.Dim.Render("  create one at https://aistudio.google.com/apikey — billing must be on"),
		"",
		input,
	}
	if c.Status != "" {
		lines = append(lines, st.Dim.Render(c.Status))
	}
	lines = append(lines, st.Dim.Render("the key is stored in your login keychain, never in a file"))
	return strings.Join(lines, "\n")
}
