package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// Interactive pickers (TUI-14). /help, /model, /mode and /think open a modal
// cursor list above the input instead of printing text: typing filters it, ↑/↓
// move the cursor, Enter picks, Esc closes. The pick is applied by onPick.

// pickItem is one row of a picker.
type pickItem struct {
	Label  string // shown, and matched against the filter
	Detail string // dim description beside the label
	Value  string // what onPick receives
}

// picker is the open modal list.
type picker struct {
	title   string
	items   []pickItem
	idx     int
	current string // the value in effect now, marked with •
	onPick  func(m Model, value string) (Model, tea.Cmd)
}

// pickerWindow is how many rows a picker shows at once; it scrolls past that.
const pickerWindow = 6

// filtered returns the items whose label or detail contains every word of the
// filter, case-insensitively.
func (p *picker) filtered(filter string) []pickItem {
	words := strings.Fields(strings.ToLower(filter))
	if len(words) == 0 {
		return p.items
	}
	var out []pickItem
	for _, it := range p.items {
		hay := strings.ToLower(it.Label + " " + it.Detail)
		ok := true
		for _, w := range words {
			if !strings.Contains(hay, w) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, it)
		}
	}
	return out
}

// openPicker shows a picker, with the cursor on the current value.
func (m Model) openPicker(p *picker) Model {
	for i, it := range p.items {
		if it.Value == p.current {
			p.idx = i
			break
		}
	}
	m.picker = p
	m.input = ""
	m.palette = nil
	return m
}

// handlePickerKey drives an open picker.
func (m Model) handlePickerKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	p := m.picker
	items := p.filtered(m.input)
	switch msg.Type {
	case tea.KeyEsc:
		m.picker = nil
		m.input = ""
		return m, nil
	case tea.KeyUp:
		if n := len(items); n > 0 {
			p.idx = (p.idx - 1 + n) % n
		}
		return m, nil
	case tea.KeyDown:
		if n := len(items); n > 0 {
			p.idx = (p.idx + 1) % n
		}
		return m, nil
	case tea.KeyEnter:
		if len(items) == 0 {
			return m, nil
		}
		if p.idx >= len(items) {
			p.idx = 0
		}
		value := items[p.idx].Value
		m.picker = nil
		m.input = ""
		return p.onPick(m, value)
	case tea.KeyBackspace, tea.KeyDelete:
		if r := []rune(m.input); len(r) > 0 {
			m.input = string(r[:len(r)-1])
		}
		p.idx = 0
		return m, nil
	case tea.KeySpace:
		m.input += " "
		p.idx = 0
		return m, nil
	case tea.KeyRunes:
		m.input += string(msg.Runes)
		p.idx = 0
		return m, nil
	}
	return m, nil
}

// viewPicker renders the open picker: a title, a scrolling window of rows with
// the cursor and the current value marked, and the key hints.
func (m Model) viewPicker() string {
	p := m.picker
	items := p.filtered(m.input)
	var b strings.Builder
	b.WriteString(m.st.Accent.Render(p.title))
	if m.input != "" {
		b.WriteString(m.st.Dim.Render("  filter: " + m.input))
	}
	b.WriteByte('\n')
	if len(items) == 0 {
		b.WriteString(m.st.Dim.Render("  nothing matches — backspace to widen the filter"))
		return b.String()
	}
	if p.idx >= len(items) {
		p.idx = 0
	}
	start := 0
	if p.idx >= pickerWindow {
		start = p.idx - pickerWindow + 1
	}
	end := start + pickerWindow
	if end > len(items) {
		end = len(items)
	}
	for i := start; i < end; i++ {
		it := items[i]
		mark := "  "
		if it.Value == p.current {
			mark = "• "
		}
		row := pad(it.Label, 22) + it.Detail
		if i == p.idx {
			b.WriteString(m.st.Accent.Render("› ") + m.st.Text.Render(mark+row))
		} else {
			b.WriteString("  " + m.st.Dim.Render(mark+row))
		}
		b.WriteByte('\n')
	}
	hint := "↑↓ choose · enter select · esc cancel · type to filter"
	if len(items) > pickerWindow {
		hint = fmt.Sprintf("%d/%d  ", p.idx+1, len(items)) + hint
	}
	b.WriteString(m.st.Dim.Render("  " + hint))
	return b.String()
}

// --- the pickers ------------------------------------------------------------

// helpPicker lists every command; picking one runs it.
func (m Model) helpPicker() *picker {
	items := make([]pickItem, 0, len(allCommands))
	for _, c := range allCommands {
		items = append(items, pickItem{Label: c, Detail: commandHelp[c], Value: c})
	}
	return &picker{title: "commands", items: items,
		onPick: func(m Model, v string) (Model, tea.Cmd) {
			mm, cmd := m.runCommand(v)
			return mm.(Model), cmd
		}}
}

// modeHelp describes each permission mode in the /mode picker.
var modeHelp = map[string]string{
	"ask":          "ask before every edit and command",
	"accept-edits": "make edits; ask before commands",
	"auto":         "edits and commands run (still sandboxed)",
	"plan":         "read only — no edits or commands",
}

func (m Model) modePicker() *picker {
	items := make([]pickItem, 0, len(modeCycle))
	for _, md := range modeCycle {
		items = append(items, pickItem{Label: md, Detail: modeHelp[md], Value: md})
	}
	return &picker{title: "permission mode", items: items, current: m.mode,
		onPick: func(m Model, v string) (Model, tea.Cmd) { return m.setMode(v), nil }}
}

func (m Model) modelPicker() *picker {
	items := make([]pickItem, 0, len(m.models)+1)
	seen := map[string]bool{}
	for _, c := range m.models {
		items = append(items, pickItem{Label: c.ID, Detail: c.Detail, Value: c.ID})
		seen[c.ID] = true
	}
	if m.model != "" && !seen[m.model] {
		items = append([]pickItem{{Label: m.model, Detail: "current", Value: m.model}}, items...)
	}
	return &picker{title: "model", items: items, current: m.model,
		onPick: func(m Model, v string) (Model, tea.Cmd) { return m.setModel(v), nil }}
}

func (m Model) thinkPicker() *picker {
	items := []pickItem{{Label: "default", Detail: "let the model decide", Value: ""}}
	var levels []string
	if m.thinkLevels != nil {
		levels = m.thinkLevels(m.model)
	}
	for _, l := range levels {
		items = append(items, pickItem{Label: l, Detail: thinkHelp[l], Value: l})
	}
	return &picker{title: "thinking level · " + m.model, items: items, current: m.think,
		onPick: func(m Model, v string) (Model, tea.Cmd) { return m.setThink(v), nil }}
}

var thinkHelp = map[string]string{
	"low":    "fewest tokens, lowest latency",
	"medium": "faster responses, interactive coding",
	"high":   "deeper reasoning for complex tasks",
	"xhigh":  "deepest reasoning, most tokens",
}
