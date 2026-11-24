package tui

import (
	"fmt"
	"sort"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// Slash commands (TUI-14): the palette's command set, its filter, and the
// dispatch from a submitted "/command arg" to an action. The command names come
// from the glyph registry (the single source), plus the few the TUI owns
// directly (/login, /marketplaces, /clear, /quit). A command either acts in the
// model here or, for one backed by cmd-layer data, is answered by the injected
// info provider and shown in a panel — never sent to the model as a prompt.

// commandHelp is the one-line help shown in the palette and the /help panel.
var commandHelp = map[string]string{
	"/help":         "show the list of commands",
	"/login":        "add or replace your Gemini API key",
	"/model":        "show or switch the model",
	"/mode":         "switch permission mode (ask/accept-edits/auto/plan)",
	"/think":        "switch the thinking level",
	"/usage":        "show credits and quota",
	"/cost":         "show this session's token cost",
	"/account":      "show the signed-in account",
	"/mcp":          "show MCP servers and tools",
	"/policy":       "show the active permission policy",
	"/plugins":      "manage plugins",
	"/skills":       "list available skills",
	"/marketplaces": "manage plugin marketplaces",
	"/compact":      "compact the conversation to free context",
	"/jobs":         "show background jobs",
	"/agents":       "show subagents",
	"/plan":         "show the current plan",
	"/fork":         "fork this session",
	"/rewind":       "rewind to an earlier turn",
	"/clear":        "clear the screen",
	"/quit":         "quit gravity",
	"/research":     "deep research (needs an api-key account with billing)",
	"/image":        "generate an image (needs billing)",
	"/tts":          "text to speech (needs billing)",
	"/video":        "generate video (needs billing)",
	"/analyze":      "analyze media (needs billing)",
	"/transcribe":   "transcribe audio (needs billing)",
	"/files":        "manage uploaded files (needs billing)",
}

// ownCommands are the commands the TUI dispatches directly (not in the glyph
// registry, which lists the model/session commands).
var ownCommands = []string{"/login", "/marketplaces", "/clear", "/quit"}

// allCommands is the sorted union of the glyph registry and the TUI's own
// commands, computed once.
var allCommands = buildAllCommands()

func buildAllCommands() []string {
	seen := map[string]bool{}
	var out []string
	for _, c := range SlashCommands {
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	for _, c := range ownCommands {
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	sort.Strings(out)
	return out
}

// matchCommands returns the commands that start with prefix (TUI-14), for the
// palette. A prefix that is not a "/..." token matches nothing.
func matchCommands(prefix string) []string {
	if !strings.HasPrefix(prefix, "/") || strings.ContainsRune(prefix, ' ') {
		return nil
	}
	var out []string
	for _, c := range allCommands {
		if strings.HasPrefix(c, prefix) {
			out = append(out, c)
		}
	}
	return out
}

// commonPrefix returns the longest shared prefix of the given commands, used by
// Tab to complete as far as is unambiguous.
func commonPrefix(cmds []string) string {
	if len(cmds) == 0 {
		return ""
	}
	p := cmds[0]
	for _, c := range cmds[1:] {
		for !strings.HasPrefix(c, p) {
			p = p[:len(p)-1]
			if p == "" {
				return ""
			}
		}
	}
	return p
}

// refreshPalette recomputes the command palette and keeps the selection in range.
func (m *Model) refreshPalette() {
	m.palette = matchCommands(m.input)
	if m.paletteIdx >= len(m.palette) {
		m.paletteIdx = 0
	}
}

// runCommand dispatches a submitted "/command arg" (TUI-14). It returns the
// updated model and an optional tea.Cmd. An unknown command is reported rather
// than sent to the model.
func (m Model) runCommand(input string) (tea.Model, tea.Cmd) {
	name, arg := input, ""
	if i := strings.IndexByte(input, ' '); i >= 0 {
		name, arg = input[:i], strings.TrimSpace(input[i+1:])
	}
	m.input = ""
	m.palette = nil

	switch name {
	case "/help":
		return m.openPicker(m.helpPicker()), nil
	case "/login", "/key":
		if m.keySink == nil {
			m.note("key entry is not available in this session")
			return m, nil
		}
		m.capturingKey = true
		m.authStatus = ""
		return m, nil
	case "/plugins", "/skills", "/marketplaces":
		return m.enterPlugins()
	case "/clear":
		m.transcript = nil
		return m, nil
	case "/quit":
		return m, tea.Quit
	case "/mode":
		if arg == "" {
			return m.openPicker(m.modePicker()), nil
		}
		if !validMode(arg) {
			m.note("unknown mode " + arg + " — use ask, accept-edits, auto or plan")
			return m, nil
		}
		return m.setMode(arg), nil
	case "/model":
		if m.modelSet == nil {
			break // no model control wired: fall through to the info provider
		}
		if arg != "" {
			return m.setModel(arg), nil
		}
		return m.openPicker(m.modelPicker()), nil
	case "/think":
		if m.thinkSet == nil {
			break
		}
		if arg != "" {
			level := arg
			if level == "default" {
				level = ""
			}
			if level != "" && !m.supportsThink(level) {
				m.note("thinking level " + arg + " is not supported by " + m.model)
				return m, nil
			}
			return m.setThink(level), nil
		}
		return m.openPicker(m.thinkPicker()), nil
	case "/rewind":
		if m.rewind == nil {
			m.note("rewind is not available in this session")
			return m, nil
		}
		msg, err := m.rewind()
		if err != nil {
			m.note("rewind failed: " + err.Error())
		} else {
			m.note(msg)
		}
		return m, nil
	}

	// A command backed by cmd-layer data is answered by the info provider and
	// shown as a transcript note (so it reads with the conversation).
	if m.info != nil {
		if text, ok := m.info(name, arg); ok {
			m.note(text)
			return m, nil
		}
	}
	if help, ok := commandHelp[name]; ok {
		m.note(name + " — " + help)
		return m, nil
	}
	m.note("unknown command " + name + " — type /help for the list")
	return m, nil
}

// note appends a dim informational line to the transcript.
func (m *Model) note(s string) {
	m.transcript = append(m.transcript, m.st.Dim.Render("· "+s))
}

// viewPalette renders the command palette under the input (TUI-14): the matching
// commands with the selected one marked.
// paletteWindow is how many command rows show at once; the list scrolls to keep
// the selection visible (TUI-14).
const paletteWindow = 3

// viewPalette renders the command palette as a fixed window of rows with the
// selected one marked (TUI-14). It scrolls so the selection stays visible, and
// shows the position when there are more matches than fit.
func (m Model) viewPalette() string {
	n := len(m.palette)
	if n == 0 {
		return ""
	}
	start := 0
	if m.paletteIdx >= paletteWindow {
		start = m.paletteIdx - paletteWindow + 1
	}
	end := start + paletteWindow
	if end > n {
		end = n
		if end-paletteWindow >= 0 {
			start = end - paletteWindow
		}
	}
	var b strings.Builder
	for i := start; i < end; i++ {
		c := m.palette[i]
		row := pad(c, 15) + commandHelp[c]
		if i == m.paletteIdx {
			b.WriteString(m.st.Accent.Render("› ") + m.st.Text.Render(row))
		} else {
			b.WriteString("  " + m.st.Dim.Render(row))
		}
		b.WriteByte('\n')
	}
	if n > paletteWindow {
		b.WriteString(m.st.Dim.Render(fmt.Sprintf("  %d/%d  ↑↓ to choose · tab to complete · enter to run", m.paletteIdx+1, n)))
	} else {
		b.WriteString(m.st.Dim.Render("  ↑↓ to choose · enter to run"))
	}
	return b.String()
}

func pad(s string, n int) string {
	if len(s) >= n {
		return s + " "
	}
	return s + strings.Repeat(" ", n-len(s))
}

// supportsThink reports whether the current model accepts a thinking level.
func (m Model) supportsThink(level string) bool {
	if m.thinkLevels == nil {
		return false
	}
	for _, l := range m.thinkLevels(m.model) {
		if l == level {
			return true
		}
	}
	return false
}
