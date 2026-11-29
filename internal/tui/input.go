package tui

import (
	"strings"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fledgeling-co/gravity/internal/theme"
	tuistrings "github.com/fledgeling-co/gravity/internal/tui/strings"
)

// The prompt input (TUI-6): a Bubbles textarea, so it has a visible cursor,
// ←/→, home/end (ctrl+a/e), word moves (alt+←/→), ctrl+u/k/w deletion, multi-line
// input (ctrl+j inserts a newline; Enter sends) and bracketed paste. ↑/↓ recall
// earlier prompts when the input is a single line.

// maxInputRows caps how tall the input grows before it scrolls.
const maxInputRows = 8

func newInput(st theme.Styles) textarea.Model {
	ta := textarea.New()
	ta.ShowLineNumbers = false
	ta.CharLimit = 0
	ta.MaxHeight = 0
	ta.EndOfBufferCharacter = ' '
	ta.Placeholder = tuistrings.InputPlaceholder
	ta.SetPromptFunc(2, func(line int) string {
		if line == 0 {
			return "› "
		}
		return "  "
	})
	plain := lipgloss.NewStyle()
	style := textarea.Style{
		Base:             plain,
		CursorLine:       plain,
		CursorLineNumber: plain,
		EndOfBuffer:      plain,
		LineNumber:       plain,
		Placeholder:      st.Dim,
		Prompt:           st.Accent,
		Text:             st.Text,
	}
	ta.FocusedStyle, ta.BlurredStyle = style, style
	ta.KeyMap.InsertNewline.SetKeys("ctrl+j", "alt+enter")
	ta.Cursor.SetMode(cursor.CursorStatic)
	ta.Focus()
	ta.SetHeight(1)
	return ta
}

// inputRows is how many display rows the current value needs at width (the
// textarea soft-wraps long lines), capped at maxInputRows.
func inputRows(value string, width int) int {
	w := width - 2 // the prompt column
	if w < 4 {
		w = 4
	}
	rows := 0
	for _, l := range strings.Split(value, "\n") {
		n := (lipgloss.Width(l) + w) / w
		if n < 1 {
			n = 1
		}
		rows += n
	}
	if rows < 1 {
		rows = 1
	}
	if rows > maxInputRows {
		rows = maxInputRows
	}
	return rows
}

// pushHistory records a sent prompt for ↑ recall, skipping an immediate repeat,
// and persists it redacted to prompt_history.jsonl when configured (TUI-23).
func (m *Model) pushHistory(p string) {
	if n := len(m.history); n == 0 || m.history[n-1] != p {
		m.history = append(m.history, p)
	}
	m.histIdx = len(m.history)
	m.histDraft = ""
	if m.promptHistory != nil {
		_ = m.promptHistory.Add(p, m.cwd)
	}
}

// recallHistory moves through earlier prompts: dir -1 is older, +1 newer. The
// unsent draft is kept and restored past the newest entry.
func (m *Model) recallHistory(dir int) {
	if m.promptHistory != nil && m.promptHistory.Len() > 0 {
		if dir < 0 {
			if prev, ok := m.promptHistory.Prev(m.ta.Value()); ok {
				m.ta.SetValue(prev)
				m.ta.CursorEnd()
			}
			return
		}
		if next, ok := m.promptHistory.Next(); ok {
			m.ta.SetValue(next)
			m.ta.CursorEnd()
		}
		return
	}
	if len(m.history) == 0 {
		return
	}
	if m.histIdx == len(m.history) {
		m.histDraft = m.ta.Value()
	}
	next := m.histIdx + dir
	if next < 0 || next > len(m.history) {
		return
	}
	m.histIdx = next
	if next == len(m.history) {
		m.ta.SetValue(m.histDraft)
	} else {
		m.ta.SetValue(m.history[next])
	}
	m.ta.CursorEnd()
}
