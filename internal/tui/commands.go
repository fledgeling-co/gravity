package tui

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fledgeling-co/gravity/internal/redact"
	tuistrings "github.com/fledgeling-co/gravity/internal/tui/strings"
	"github.com/fledgeling-co/gravity/internal/usage"
)

// Slash commands (TUI-14): the palette's command set, its filter, and the
// dispatch from a submitted "/command arg" to an action. The command names come
// from the glyph registry (the single source), plus the commands the TUI owns
// directly. A command either acts in the model here or, for one backed by
// cmd-layer data, is answered by the injected info provider and shown in a
// panel — never sent to the model as a prompt.

// commandHelp is the one-line help shown in the palette and the /help panel.
var commandHelp = map[string]string{
	"/help":         "every command, searchable",
	"/login":        "add or replace your Gemini API key",
	"/model":        "choose the gemini model",
	"/mode":         "plan · ask · accept-edits · auto",
	"/think":        "set the thinking level",
	"/usage":        "remaining quota and credits",
	"/cost":         "this session's tokens and cost",
	"/context":      "inspect working-view token breakdown",
	"/copy":         "copy the last assistant reply",
	"/theme":        "switch between auto, light and dark themes",
	"/account":      "the signed-in account",
	"/mcp":          "manage MCP servers and their tools",
	"/policy":       "check what policy allows: /policy <command>",
	"/permissions":  "inspect active permission rules",
	"/hooks":        "inspect configured lifecycle hooks",
	"/doctor":       "run environment and integration diagnostics",
	"/status":       "show active session, model and sandbox status",
	"/plugins":      "manage plugins",
	"/skills":       "list available skills",
	"/marketplaces": "manage plugin marketplaces",
	"/compact":      "compact the conversation to free context",
	"/jobs":         "background jobs",
	"/agents":       "inspect active and settled sessions and subagents",
	"/plan":         "the current todo list",
	"/rename":       "rename this session and update the window title",
	"/fork":         "fork this session (supports --pick or turn number)",
	"/export":       "export this session to markdown or zip",
	"/rewind":       "undo the last turn's edits and conversation",
	"/resume":       "continue a previous session (opens picker with no arg)",
	"/btw":          "ask a read-only side question without interrupting the active turn",
	"/steer":        "redirect the active turn after the current tool batch",
	"/diff":         "inspect uncommitted git changes in a scrollable diff viewer",
	"/add-dir":      "grant workspace access to an extra companion directory",
	"/memory":       "list, view, add, recall, forget, or toggle persistent memory",
	"/init":         "analyze this repo and preview/write AGENTS.md or GEMINI.md",
	"/fast":         "toggle low-latency fast routing for this session",
	"/zdr":          "toggle zero data retention routing (fail closed)",
	"/voice":        "push-to-talk voice dictation or transcribe an audio file (opt-in)",
	"/vim":          "toggle vim modal composer keybindings (/vim on|off|toggle)",
	"/schedule":     "manage bounded recurring session tasks (list|add|pause|resume|stop)",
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
var ownCommands = []string{
	"/login", "/marketplaces", "/clear", "/quit",
	"/rename", "/export", "/context", "/copy", "/theme",
	"/btw", "/steer", "/doctor", "/status", "/permissions", "/hooks",
	"/diff", "/add-dir", "/memory", "/init", "/fast", "/zdr",
	"/voice", "/vim", "/schedule",
}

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

// isKnownSlashCommand reports whether name (e.g. "/mcp") is a built-in, TUI,
// or Markdown slash command. Used so `/skill-name ...` at position 0 routes to
// prompt submission with `<invoked_skills>` instead of "unknown command" (TUI-20).
func (m Model) isKnownSlashCommand(name string) bool {
	if _, ok := commandHelp[name]; ok {
		return true
	}
	if name == "/key" {
		return true
	}
	if _, ok := m.mdCommands[name]; ok {
		return true
	}
	return false
}

// refreshPalette recomputes the completion popup (when CompletionProvider is
// wired) or the legacy command palette, keeping selection in range.
func (m *Model) refreshPalette() {
	if m.completion != nil && m.popup != nil && !m.showKeyEntry() {
		val := m.ta.Value()
		tok, ok := ExtractCompletionToken(val, m.cursorRune())
		if !ok {
			m.popup.Close()
			m.palette = nil
			m.paletteIdx = 0
			return
		}
		// Do not hijack arguments to a built-in/Markdown slash command (e.g.
		// `/policy rm -rf /` or `/export md /tmp/out.md`) as mid-prompt `/`
		// skill completions.
		if tok.Kind == TriggerSlash && !tok.AtStart {
			trimmed := strings.TrimLeft(val, " \t\n")
			if strings.HasPrefix(trimmed, "/") {
				if sp := strings.IndexAny(trimmed, " \t\n"); sp > 0 && m.isKnownSlashCommand(trimmed[:sp]) {
					m.popup.Close()
					m.palette = nil
					m.paletteIdx = 0
					return
				}
			}
		}
		var items []CompletionItem
		switch tok.Kind {
		case TriggerSlash:
			items = m.completion.CompleteSlash(tok.Prefix, tok.AtStart)
		case TriggerFile:
			items = m.completion.CompleteFile(tok.Prefix, tok.IncludeIgnored)
		}
		m.popup.Open(tok, items)
		if tok.Kind == TriggerSlash && tok.AtStart && !strings.ContainsRune(m.ta.Value(), ' ') {
			m.palette = make([]string, len(items))
			for i, it := range items {
				m.palette[i] = it.Label
			}
			m.paletteIdx = m.popup.Index()
		} else {
			m.palette = nil
			m.paletteIdx = 0
		}
		return
	}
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
	if i := strings.IndexAny(input, " \t\n"); i >= 0 {
		name, arg = input[:i], strings.TrimSpace(input[i+1:])
	}
	m.ta.Reset()
	m.palette = nil
	if m.popup != nil {
		m.popup.Close()
	}

	switch name {
	case "/help":
		return m.openPicker(m.helpPicker()), nil
	case "/login", "/key":
		if m.keySink == nil && m.keyTurnSink == nil {
			m.note("key entry is not available in this session")
			return m, nil
		}
		m.capturingKey = true
		m.authStatus = ""
		return m, nil
	case "/plugins":
		return m.enterPlugins()
	case "/skills":
		return m.enterPluginsTab(tabInstalled)
	case "/marketplaces":
		return m.enterPluginsTab(tabMarketplaces)
	case "/mcp":
		if m.mcpMgr != nil {
			m.mcpPanel = NewMCPPanel(
				m.mcpMgr,
				WithMCPPanelSize(m.width(), m.h),
				WithMCPPanelTheme(m.caps, m.themeMode),
			)
			m.phase = phaseMCP
			return m, m.mcpPanel.Init()
		}
	case "/diff":
		// Run git diff/status asynchronously off Bubble Tea's Update loop so
		// keys, resizes, and streaming updates stay responsive (b6-008).
		return m, loadDiffCmd(m.cwd, m.redactor)
	case "/agents":
		if (strings.TrimSpace(arg) == "" || strings.EqualFold(strings.TrimSpace(arg), "dash")) && (m.agentsStore != nil || m.bgMgr != nil) {
			return m.openAgentsDash()
		}
	case "/voice":
		return m.handleVoiceCommand(arg)
	case "/vim":
		if m.vim == nil {
			m.vim = NewVimController(false)
		}
		keyMode, note, err := m.vim.ApplyCommand(arg)
		if err != nil {
			m.note(err.Error())
			return m, nil
		}
		if m.keyModePersist != nil {
			if perr := m.keyModePersist(keyMode); perr != nil {
				m.note(fmt.Sprintf("%s (could not save ui.key_mode: %v)", note, perr))
				return m, nil
			}
		}
		m.note(note)
		return m, nil
	case "/rename":
		if m.sessions == nil {
			m.note("session rename is not available in this session")
			return m, nil
		}
		if strings.TrimSpace(arg) == "" {
			cur := m.currentSessionTitle()
			if cur == "" {
				m.note("usage: /rename <title>")
			} else {
				m.note("session title: " + cur + " — pass /rename <new title> to change it")
			}
			return m, nil
		}
		if err := m.sessions.Rename(arg); err != nil {
			m.note("rename failed: " + err.Error())
			return m, nil
		}
		m.sessionTitle = m.sessions.Title()
		if m.sessionTitle == "" {
			m.sessionTitle = strings.TrimSpace(arg)
		}
		m.note("renamed session: " + m.sessionTitle)
		return m, WindowTitleCmd(m.setWindowTitle, m.sessionTitle, m.repoName)
	case "/resume":
		if m.sessions != nil {
			if m.running {
				m.note("cannot resume while a turn is running — press esc to stop it first")
				return m, nil
			}
			if arg != "" {
				msg, err := m.sessions.Resume(arg)
				if err != nil {
					m.note("resume failed: " + err.Error())
					return m, nil
				}
				drain := m.resetForSessionSwitch()
				m.sessionTitle = m.sessions.Title()
				m.priced = isModelPriced(m.activeModelForPricing())
				m.note(msg)
				return m, batchNonNil(drain, WindowTitleCmd(m.setWindowTitle, m.sessionTitle, m.repoName))
			}
			p := NewResumePicker(
				m.sessions,
				WithPickerWorkspace(m.cwd),
				WithPickerTheme(m.caps, m.themeMode),
				WithPickerSize(m.width(), m.h),
			)
			m.resumePicker = &p
			m.phase = phaseResumePicker
			return m, m.resumePicker.Init()
		}
	case "/fork":
		if m.sessions != nil {
			fields := strings.Fields(arg)
			pickMode := false
			atTurn := 0
			var nameParts []string
			for _, f := range fields {
				if f == "--pick" || f == "-p" {
					pickMode = true
					continue
				}
				if atTurn == 0 && len(nameParts) == 0 {
					if n, err := strconv.Atoi(f); err == nil && n > 0 {
						atTurn = n
						continue
					}
				}
				nameParts = append(nameParts, f)
			}
			forkName := strings.Join(nameParts, "-")
			if pickMode {
				fp, ok := m.sessions.(ForkTurnProvider)
				if !ok {
					m.note("interactive turn picker is not available in this session")
					return m, nil
				}
				turns, err := fp.Turns()
				if err != nil {
					m.note("fork --pick failed: " + err.Error())
					return m, nil
				}
				if len(turns) == 0 {
					m.note("no turns to pick from yet — send a prompt first")
					return m, nil
				}
				p := NewForkTurnPicker(
					turns,
					WithPickerTheme(m.caps, m.themeMode),
					WithPickerSize(m.width(), m.h),
				)
				m.forkPicker = &p
				m.forkPendingName = forkName
				m.phase = phaseForkPicker
				return m, m.forkPicker.Init()
			}
			msg, err := m.sessions.Fork(atTurn, forkName)
			if err != nil {
				m.note("fork failed: " + err.Error())
			} else {
				m.note(msg)
			}
			return m, nil
		}
	case "/export":
		if m.sessions == nil {
			m.note("session export is not available in this session")
			return m, nil
		}
		format, dest := parseExportArgs(arg)
		written, err := m.sessions.Export(format, dest)
		if err != nil {
			m.note("export failed: " + err.Error())
		} else {
			m.note("exported session → " + written)
		}
		return m, nil
	case "/context":
		if m.sessions != nil {
			stats := m.sessions.ContextBreakdown()
			if stats.ActualPromptTokens == 0 && m.lastInputTokens > 0 {
				stats.ActualPromptTokens = m.lastInputTokens
				if stats.CachedPct == 0 && m.lastCachedTokens > 0 {
					stats.CachedPct = min(100, m.lastCachedTokens*100/m.lastInputTokens)
				}
			}
			s := stats
			m.entries = append(m.entries, entry{kind: entContext, ctxStats: &s})
			return m, nil
		}
		m.note(fmt.Sprintf("context %d%% of the working-view budget (%d tokens this session)", m.contextPct, m.sessionTokens))
		return m, nil
	case "/copy":
		text, ok := m.LastAssistantText()
		if !ok {
			m.note(tuistrings.CopyEmptyNote)
			return m, nil
		}
		// Secrets a reply echoes must never reach the OS clipboard or an OSC 52
		// buffer (SEC-2); the clipboard helper runs off the event loop.
		red := m.redactor
		if red == nil {
			red = redact.New()
		}
		return m, copyCmd(red.Redact(text), m.copyOpts)
	case "/theme":
		if arg == "" {
			cur := m.themeMode
			if cur == "" {
				cur = "auto"
			}
			m.note(fmt.Sprintf("theme: %s — use /theme auto, /theme light, or /theme dark", cur))
			return m, nil
		}
		resolved, err := m.ApplyTheme(arg)
		if err != nil {
			m.note(err.Error())
			return m, nil
		}
		parsed, _ := ParseThemeMode(arg)
		m.themeMode = parsed
		if m.themePersist != nil {
			if perr := m.themePersist(string(parsed)); perr != nil {
				m.note(fmt.Sprintf("theme switched to %s (could not save preference: %v)", resolved, perr))
				return m, nil
			}
		}
		m.note(fmt.Sprintf("theme: %s", resolved))
		return m, nil
	case "/btw":
		return m.startBtw(arg)
	case "/steer":
		return m.steerActiveTurn(arg)
	case "/clear":
		if m.running {
			m.note("cannot clear while a turn is running — press esc to stop it first")
			return m, nil
		}
		clearFn := m.clear
		if clearFn == nil && m.sessions != nil {
			clearFn = m.sessions.Clear
		}
		if clearFn != nil {
			if err := clearFn(); err != nil {
				m.note("clear failed: " + err.Error())
				return m, nil
			}
		}
		m.entries = m.entries[:m.committed]
		m.cur.Reset()
		// One reset for every session boundary: trust, queued notes, usage,
		// attachments, copy context and any in-flight /btw (POL-6, SESS-9).
		drain := m.resetForSessionSwitch()
		m.sessionTitle = ""
		m.priced = isModelPriced(m.activeModelForPricing())
		m.note(tuistrings.ClearDoneNote)
		return m, batchNonNil(drain, WindowTitleCmd(m.setWindowTitle, "", m.repoName))
	case "/quit":
		return m, m.quitCmd()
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
		activeModel := m.activeModelForPricing()
		cost := "price unknown for " + activeModel
		if m.priced {
			if m.sessionTokens == 0 && m.sessionCost == 0 {
				cost = "$0.00"
			} else {
				cost = fmt.Sprintf("$%.4f", m.sessionCost)
			}
		}
		m.note(fmt.Sprintf("this session\n  %d tokens · %s\n  context %d%% of the working-view budget (last request)",
			m.sessionTokens, cost, m.contextPct))
		return m, nil
	case "/rewind":
		if m.running {
			m.note("cannot rewind while a turn is running — press esc to stop it first")
			return m, nil
		}
		if m.rewind == nil {
			m.note("rewind is not available in this session")
			return m, nil
		}
		msg, err := m.rewind()
		if err != nil {
			m.note("rewind failed: " + err.Error())
		} else {
			m.lastInputTokens = 0
			m.lastCachedTokens = 0
			m.note(msg)
		}
		return m, nil
	}

	// AUTH-16a: gate paid-tool slash commands when a usage report indicates a
	// free-tier account without billing enabled.
	if m.usageReport != nil && isPaidToolCommand(name) && !m.usageReport.CanRunPaidTools() {
		billing := m.usageReport.BillingLink
		if billing == "" {
			billing = usage.BillingURL
		}
		m.note(fmt.Sprintf("%s requires billing — enable billing at %s", name, sanitizeInline(billing)))
		return m, nil
	}

	// A command backed by cmd-layer data is answered by the info provider and
	// shown as a transcript note (so it reads with the conversation).
	if m.info != nil {
		if text, ok := m.info(name, arg); ok {
			if name == "/fast" {
				if strings.HasPrefix(text, "fast routing: on") {
					m.fast = true
					m.priced = isModelPriced(m.activeModelForPricing())
				} else if strings.HasPrefix(text, "fast routing: off") {
					m.fast = false
					m.priced = isModelPriced(m.activeModelForPricing())
				}
			}
			m.note(text)
			return m, nil
		}
	}
	if name == "/usage" {
		rep := usage.NewReport()
		if m.usageReport != nil {
			rep = *m.usageReport
		}
		m.note(FormatUsageReport(rep))
		return m, nil
	}
	// A Markdown slash command (EXT-8): send its body to the model as a prompt.
	if cmd, ok := m.mdCommands[name]; ok {
		body := cmd.Body
		if arg != "" {
			body = body + "\n\n" + arg
		}
		// Queue behind a running turn like a typed prompt; runPrompt alone
		// refuses while running and would silently drop the command.
		return m.submitOrQueuePrompt(body)
	}
	if help, ok := commandHelp[name]; ok {
		m.note(name + " — " + help)
		return m, nil
	}
	m.note("unknown command " + name + " — type /help for the list")
	return m, nil
}

func isPaidToolCommand(name string) bool {
	switch name {
	case "/research", "/image", "/tts", "/video", "/analyze", "/transcribe", "/files":
		return true
	}
	return false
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
		// Plugin and project Markdown commands are untrusted (SEC-3).
		return sanitizeInline(cmd.Description)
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
		raw := m.palette[i]
		c := sanitizeInline(raw)
		desc := m.commandDesc(raw)
		if i == m.paletteIdx {
			rows = append(rows, m.st.Accent.Render("❯ ")+m.st.Strong.Render(pad(c, 14))+m.st.Text.Render(desc))
		} else {
			rows = append(rows, "  "+m.st.Accent.Render(pad(c, 14))+m.st.Dim.Render(desc))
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

// parseExportArgs splits `/export [md|zip] [dest]` or `/export <path>`.
func parseExportArgs(arg string) (format, dest string) {
	fields := strings.Fields(arg)
	if len(fields) == 0 {
		return "md", ""
	}
	first := strings.ToLower(fields[0])
	switch first {
	case "md", "markdown", "zip":
		format = first
		if len(fields) > 1 {
			dest = strings.Join(fields[1:], " ")
		}
		return format, dest
	default:
		return "", strings.TrimSpace(arg)
	}
}
