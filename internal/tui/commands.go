package tui

import (
	"fmt"

	"github.com/charmbracelet/lipgloss"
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
	"/help":         "every command, searchable",
	"/login":        "add or replace your Gemini API key",
	"/model":        "choose the gemini model",
	"/mode":         "plan · ask · accept-edits · auto",
	"/think":        "set the thinking level",
	"/usage":        "remaining quota and credits",
	"/cost":         "this session's tokens and cost",
	"/account":      "the signed-in account",
	"/mcp":          "MCP servers and their tools",
	"/policy":       "check what policy allows: /policy <command>",
	"/plugins":      "manage plugins",
	"/skills":       "list available skills",
	"/marketplaces": "manage plugin marketplaces",
	"/compact":      "compact the conversation to free context",
	"/jobs":         "background jobs",
	"/agents":       "subagents",
	"/plan":         "the current todo list",
	"/fork":         "fork this session",
	"/rewind":       "undo the last turn's edits and conversation",
	"/resume":       "continue the previous session in this directory",
	"/clear":        "clear the conversation",
	"/quit":         "quit gravity",
	"/research":     "deep research, in the background (needs billing)",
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
// mdCommandNames returns the registered Markdown command names, sorted (EXT-8).
func (m Model) mdCommandNames() []string {
	if len(m.mdCommands) == 0 {
		return nil
	}
	out := make([]string, 0, len(m.mdCommands))
	for n := range m.mdCommands {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// matchCommandsIn returns the built-in and extra command names that start with
// prefix (TUI-14, EXT-8). A prefix that is not a "/..." token matches nothing.
func matchCommandsIn(prefix string, extra []string) []string {
	if !strings.HasPrefix(prefix, "/") || strings.ContainsRune(prefix, ' ') {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, c := range append(append([]string{}, allCommands...), extra...) {
		if !seen[c] && strings.HasPrefix(c, prefix) {
			seen[c] = true
			out = append(out, c)
		}
	}
	sort.Strings(out)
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
	m.palette = matchCommandsIn(m.ta.Value(), m.mdCommandNames())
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
	m.ta.Reset()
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
		if m.running {
			m.note("cannot clear while a turn is running — press esc to stop it first")
			return m, nil
		}
		if m.clear != nil {
			if err := m.clear(); err != nil {
				m.note("clear failed: " + err.Error())
				return m, nil
			}
		}
		m.entries = m.entries[:m.committed]
		m.cur.Reset()
		m.pastes = nil
		m.sessionTokens = 0
		m.sessionCost = 0
		m.priced = false
		m.contextPct = 0
		m.autoApprove = false
		m.turnUsage = false
		m.note("cleared — conversation reset; scrollback above stays intact")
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
	case "/cost":
		// The session's own measured use (TUI-7), not an account balance.
		cost := "price unknown for " + m.model
		if m.priced {
			cost = fmt.Sprintf("$%.4f", m.sessionCost)
		}
		m.note(fmt.Sprintf("this session\n  %d tokens · %s\n  context %d%% of the working-view budget (last request)",
			m.sessionTokens, cost, m.contextPct))
		return m, nil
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
	// A Markdown slash command (EXT-8): send its body to the model as a prompt.
	if cmd, ok := m.mdCommands[name]; ok {
		body := cmd.Body
		if arg != "" {
			body = body + "\n\n" + arg
		}
		return m.runPrompt(body)
	}
	if help, ok := commandHelp[name]; ok {
		m.note(name + " — " + help)
		return m, nil
	}
	m.note("unknown command " + name + " — type /help for the list")
	return m, nil
}

// paletteWindow is how many command rows show at once: three, by the owner's
// direction (the slash frame draws seven); the list scrolls to keep the
// selection visible and the bottom rule shows the position.
const paletteWindow = 3

// viewPalette renders the command palette as the bordered "commands" panel of
// the slash frame: a scrolling window of rows with the selection marked ❯.
// commandDesc is the one-line help for a command, built-in or Markdown (EXT-8).
func (m Model) commandDesc(c string) string {
	if h, ok := commandHelp[c]; ok {
		return h
	}
	if cmd, ok := m.mdCommands[c]; ok {
		return cmd.Description
	}
	return ""
}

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
	}
	var rows []string
	for i := start; i < end; i++ {
		c := m.palette[i]
		if i == m.paletteIdx {
			rows = append(rows, m.st.Accent.Render("❯ ")+m.st.Strong.Render(pad(c, 14))+m.st.Text.Render(m.commandDesc(c)))
		} else {
			rows = append(rows, "  "+m.st.Accent.Render(pad(c, 14))+m.st.Dim.Render(m.commandDesc(c)))
		}
	}
	bottom := ""
	if n > paletteWindow {
		bottom = fmt.Sprintf("%d/%d", m.paletteIdx+1, n)
	}
	return m.panel("commands", "type to filter", bottom, rows)
}

func pad(s string, n int) string {
	w := lipgloss.Width(s) // display cells, not bytes: ↑ ↓ and ❯ are multi-byte
	if w >= n {
		return s + " "
	}
	return s + strings.Repeat(" ", n-w)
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
