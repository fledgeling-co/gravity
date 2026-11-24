package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

// Input chrome (TUI-6, design of record docs/design/tui/specs/main-*.json): the
// one bordered element is the full-width input. Its permission-mode chip rides
// the top-left border, the model (and thinking level) the top-right, and the
// session's token use the bottom rule; a dim keybar sits below it.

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

// modeChip is the mode label on the input's top border.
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

// rightShelf is the model (and thinking level, when set) on the top-right border.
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

// bottomShelf is the session's measured token use on the bottom rule.
func (m Model) bottomShelf() string {
	switch {
	case m.sessionTokens >= 1000:
		return fmt.Sprintf("%.1fk tokens", float64(m.sessionTokens)/1000)
	default:
		return fmt.Sprintf("%d tokens", m.sessionTokens)
	}
}

// inputBox renders the full-width bordered input with its shelves. text is the
// raw input (shown after the › prompt); when it is wider than the box, its tail
// is shown so the cursor end stays visible.
func (m Model) inputBox(text string) string {
	w := m.width()
	narrow := w < narrowWidth
	inner := w - 4 // "│ " + content + " │"
	if inner < 8 {
		inner = 8
	}

	border := m.st.Accent
	chip := " " + modeChip(m.mode, narrow) + " "
	right := " " + m.rightShelf(narrow) + " "
	bottom := " " + m.bottomShelf() + " "

	// top: ╭─ chip ───── right ─╮
	topFill := w - 2 - 1 - lipgloss.Width(chip) - lipgloss.Width(right) - 1
	if topFill < 1 {
		right, topFill = "", w-2-1-lipgloss.Width(chip)-1
	}
	top := border.Render("╭─") + m.st.Text.Render(chip) + border.Render(strings.Repeat("─", max(topFill, 0))) +
		m.st.Dim.Render(right) + border.Render("─╮")

	// middle: │ › text │
	plain := "› " + text
	var content string
	if lipgloss.Width(plain) <= inner {
		content = m.st.Accent.Render("›") + m.st.Text.Render(" "+text)
	} else {
		plain = "…" + ansi.TruncateLeft(plain, lipgloss.Width(plain)-inner+1, "")
		content = m.st.Text.Render(plain)
	}
	gap := inner - lipgloss.Width(plain)
	mid := border.Render("│ ") + content + strings.Repeat(" ", max(gap, 0)) + border.Render(" │")

	// bottom: ╰───── bottom ─╯
	botFill := w - 2 - lipgloss.Width(bottom) - 1
	bot := border.Render("╰"+strings.Repeat("─", max(botFill, 0))) + m.st.Dim.Render(bottom) + border.Render("─╯")

	return top + "\n" + mid + "\n" + bot
}

// keybar is the dim key-hint row under the input.
func (m Model) keybar() string {
	if m.width() < narrowWidth {
		return m.st.Dim.Render("tab accept · shift+tab mode · ctrl+c stop")
	}
	return m.st.Dim.Render("tab accept   ·   shift+tab mode   ·   /  commands   ·   ctrl+c stop")
}

// wrapLines word-wraps each entry to the terminal width (ANSI-aware) and returns
// the display lines, so the view's height arithmetic matches what the terminal
// actually draws — a line longer than the width would otherwise soft-wrap and
// push the input off the screen.
func (m Model) wrapLines(entries []string) []string {
	w := m.width()
	var out []string
	for _, e := range entries {
		out = append(out, strings.Split(ansi.Wrap(e, w, ""), "\n")...)
	}
	return out
}
