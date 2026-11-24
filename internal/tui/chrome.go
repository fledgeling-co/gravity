package tui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Input chrome (TUI-6, design of record docs/design/tui/specs/main-*.json): the
// one bordered element is the full-width input. Its permission-mode chip rides
// the top-left border, the model (and thinking level) the top-right, and context
// and cost the bottom rule; a dim keybar sits below it. The command palette and
// the pickers use the same bordered panel (slash frame).

// narrowWidth is the width below which the chrome uses its short forms
// (main-ideal-80).
const narrowWidth = 90

// width is the usable terminal width, defaulting to 80 before the first size.
func (m Model) width() int {
	if m.w < 24 {
		return 80
	}
	return m.w
}

func modeChip(mode string, narrow bool) string {
	switch mode {
	case "accept-edits":
		if narrow {
			return "accept"
		}
		return "accept edits"
	case "auto", "plan":
		return mode
	default:
		if narrow {
			return "ask"
		}
		return "ask every edit"
	}
}

func (m Model) rightShelf(narrow bool) string {
	model := m.model
	if model == "" {
		model = "gemini"
	}
	if m.think != "" && !narrow {
		return model + " · " + m.think
	}
	return model
}

// bottomShelf is the working view's fill against its budget and the session's
// cost (TUI-7); when the model's price is unknown it shows tokens instead.
func (m Model) bottomShelf(narrow bool) string {
	ctx := fmt.Sprintf("%d%% context", m.contextPct)
	if narrow {
		ctx = fmt.Sprintf("%d%%", m.contextPct)
	}
	if m.priced || m.sessionTokens == 0 {
		return fmt.Sprintf("%s · $%.2f", ctx, m.sessionCost)
	}
	tok := fmt.Sprintf("%d tokens", m.sessionTokens)
	if m.sessionTokens >= 1000 {
		tok = fmt.Sprintf("%.1fk tokens", float64(m.sessionTokens)/1000)
	}
	return ctx + " · " + tok
}

// frame draws a full-width rounded box around body lines, with a title on the
// top-left rule, a shelf on the top-right and one on the bottom-right.
func (m Model) boxed(title, right, bottom string, body []string, titleStyle lipgloss.Style) string {
	w := m.width()
	inner := w - 4
	border := m.st.Accent
	t := ""
	if title != "" {
		t = " " + title + " "
	}
	r := ""
	if right != "" {
		r = " " + right + " "
	}
	b := ""
	if bottom != "" {
		b = " " + bottom + " "
	}
	topFill := w - 3 - lipgloss.Width(t) - lipgloss.Width(r) - 1
	if topFill < 1 {
		r = ""
		topFill = w - 3 - lipgloss.Width(t) - 1
	}
	out := []string{border.Render("╭─") + titleStyle.Render(t) + border.Render(strings.Repeat("─", max0(topFill))) +
		m.st.Dim.Render(r) + border.Render("─╮")}
	for _, line := range body {
		if lipgloss.Width(line) > inner {
			line = ansi.Truncate(line, inner, "…")
		}
		out = append(out, border.Render("│ ")+line+strings.Repeat(" ", max0(inner-lipgloss.Width(line)))+border.Render(" │"))
	}
	botFill := w - 2 - lipgloss.Width(b) - 1
	out = append(out, border.Render("╰"+strings.Repeat("─", max0(botFill)))+m.st.Dim.Render(b)+border.Render("─╯"))
	return strings.Join(out, "\n")
}

// inputBox renders the prompt input inside its frame with the shelves.
func (m Model) inputBox(body []string) string {
	narrow := m.width() < narrowWidth
	return m.boxed(modeChip(m.mode, narrow), m.rightShelf(narrow), m.bottomShelf(narrow), body, m.st.Accent)
}

// keybar is the dim key-hint row under the input; after a first Esc on a
// non-empty input it says how to clear it (TUI-11).
func (m Model) keybar() string {
	if !m.escAt.IsZero() && time.Since(m.escAt) <= EscClearTimeout && m.ta.Value() != "" {
		return m.st.Text.Render("press esc again to clear the input")
	}
	if m.width() < narrowWidth {
		return m.st.Dim.Render("tab accept · shift+tab mode · ? keys · ctrl+c stop")
	}
	return m.st.Dim.Render("tab accept   ·   shift+tab mode   ·   /  commands   ·   ?  keys   ·   ctrl+c stop")
}

// panel renders a list in the bordered panel the palette and pickers share: the
// title and a right shelf on the top rule, the rows (one marked with ❯), and a
// hint on the bottom rule.
func (m Model) panel(title, right, bottom string, rows []string) string {
	return m.boxed(title, right, bottom, rows, m.st.Accent)
}
