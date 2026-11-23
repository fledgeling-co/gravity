package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// Extension management view (§15.2, TUI). The TUI can show the installed plugins,
// the added marketplaces with their auto-update state, and the skills a run would
// see, and act on them: update (pull git marketplaces) and toggle auto-update.
// The TUI stays decoupled from the plugins store — the cmd layer supplies an
// ExtensionManager, so this file holds the view and key handling, not the store.

// ExtRow is one listed extension (a marketplace, plugin or skill).
type ExtRow struct {
	Name   string
	Detail string
}

// ExtensionSnapshot is the current extension state the panel renders.
type ExtensionSnapshot struct {
	Marketplaces []ExtRow
	Plugins      []ExtRow
	Skills       []ExtRow
	AutoUpdate   bool
}

// ExtensionManager is the plugin/marketplace/skill management the panel drives.
// The cmd layer implements it over the plugins store and skill discovery.
type ExtensionManager interface {
	// Snapshot returns the current state to render.
	Snapshot() ExtensionSnapshot
	// UpdateAll pulls every git-backed marketplace; the string is a status line.
	UpdateAll() (string, error)
	// ToggleAutoUpdate flips auto-update-on-start and returns the new state.
	ToggleAutoUpdate() (bool, error)
}

// WithExtensions wires the extension manager that the /plugins panel drives.
func WithExtensions(m ExtensionManager) Option {
	return func(mod *Model) { mod.ext = m }
}

// enterPlugins switches to the management panel, taking a fresh snapshot.
func (m Model) enterPlugins() (tea.Model, tea.Cmd) {
	if m.ext == nil {
		m.transcript = append(m.transcript, m.st.Dim.Render("· plugin management is not available in this session"))
		return m, nil
	}
	m.phase = phasePlugins
	m.extSnap = m.ext.Snapshot()
	m.extStatus = ""
	return m, nil
}

// handlePluginsKey handles keys while the management panel is open: u updates, a
// toggles auto-update, r refreshes, esc/q leaves. The panel is modal, so other
// keys are ignored.
func (m Model) handlePluginsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch {
	case msg.Type == tea.KeyEsc:
		m.phase = phaseFirstRun
		return m, nil
	case msg.Type == tea.KeyRunes && len(msg.Runes) == 1:
		switch msg.Runes[0] {
		case 'q':
			m.phase = phaseFirstRun
			return m, nil
		case 'u':
			status, err := m.ext.UpdateAll()
			if err != nil {
				m.extStatus = "update failed: " + err.Error()
			} else {
				m.extStatus = status
			}
			m.extSnap = m.ext.Snapshot()
			return m, nil
		case 'a':
			on, err := m.ext.ToggleAutoUpdate()
			if err != nil {
				m.extStatus = "could not change auto-update: " + err.Error()
			} else {
				m.extStatus = fmt.Sprintf("auto-update %v", on)
			}
			m.extSnap = m.ext.Snapshot()
			return m, nil
		case 'r':
			m.extSnap = m.ext.Snapshot()
			m.extStatus = "refreshed"
			return m, nil
		}
	}
	return m, nil
}

// viewPlugins renders the management panel.
func (m Model) viewPlugins() string {
	var b strings.Builder
	b.WriteString(m.st.Strong.Render("Extensions"))
	b.WriteByte('\n')
	auto := "off"
	if m.extSnap.AutoUpdate {
		auto = "on"
	}
	b.WriteString(m.st.Dim.Render("auto-update on start: "+auto) + "\n\n")

	section := func(title string, rows []ExtRow, empty string) {
		b.WriteString(m.st.Accent.Render(title) + "\n")
		if len(rows) == 0 {
			b.WriteString(m.st.Dim.Render("  "+empty) + "\n")
		}
		for _, r := range rows {
			line := "  " + sanitizeCell(r.Name, 60)
			if r.Detail != "" {
				line += m.st.Dim.Render("  " + sanitizeCell(r.Detail, 120))
			}
			b.WriteString(line + "\n")
		}
		b.WriteByte('\n')
	}
	section("Marketplaces", m.extSnap.Marketplaces, "none added — gty marketplace add <git-url-or-path>")
	section("Plugins", m.extSnap.Plugins, "none installed — gty plugin install <name>@<marketplace>")
	section("Skills", m.extSnap.Skills, "none found")

	if m.extStatus != "" {
		b.WriteString(m.st.Text.Render(sanitizeCell(m.extStatus, 200)) + "\n\n")
	}
	b.WriteString(m.st.Dim.Render("u update   a auto-update   r refresh   esc back"))
	return "\n" + b.String() + "\n"
}

// sanitizeCell makes one panel field safe to print: a plugin manifest's name and
// description, a marketplace source, and a git error string are all
// attacker-influenceable, so control characters (C0/C1, including ESC) are
// dropped to stop terminal-escape injection, tabs/newlines become spaces, and the
// field is capped.
func sanitizeCell(s string, max int) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\t' || r == '\n' || r == '\r':
			b.WriteByte(' ')
		case r < 0x20 || (r >= 0x7f && r <= 0x9f):
			// drop C0 and C1 control characters, including ESC (0x1b)
		default:
			b.WriteRune(r)
		}
		if b.Len() >= max {
			b.WriteString("…")
			break
		}
	}
	return b.String()
}
