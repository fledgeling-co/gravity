// Package tui is Gravity's Bubble Tea application (PRD §16, design of record
// docs/design/tui/). It plays the launch sequence (TUI-19), shows the first-run
// header (main-empty), and drives live turns: the user types a prompt, the loop
// runs, and the streamed reply, tool receipts, approvals and the outcome render
// in the transcript. The loop is injected as a Runner, so the TUI drives a
// scripted fake in tests and the real runtime loop in the binary (§5.3).
//
// Rendering is inline (no alt-screen): finished transcript entries are printed
// into the terminal's own scrollback with tea.Println, so nothing is lost when it
// scrolls off and the terminal's selection and copy work; the current turn stays
// live in the view so its tool calls can expand. The header sits at the top and
// the input at the bottom, with the gap between them shrinking as history fills
// the screen.
package tui

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	gctx "github.com/fledgeling-co/gravity/internal/ctx"
	"github.com/fledgeling-co/gravity/internal/theme"
	"github.com/fledgeling-co/gravity/internal/tui/firstrun"
	"github.com/fledgeling-co/gravity/internal/tui/splash"
)

const (
	splashW = 72
	splashH = 9 // the launch animation plays in the header rows (TUI-19)
	fps     = 30
)

type phase int

const (
	phaseFirstRun phase = iota
	phasePlugins
)

type tickMsg struct{}

// secTickMsg drives the running status line's clock.
type secTickMsg struct{}

// turnClosedMsg fires if a runner closes its event channel without emitting a
// terminal EvDone or EvErr, so the TUI ends the turn instead of wedging.
type turnClosedMsg struct{}

// Runner starts a turn for a prompt and returns a channel of events; it closes
// the channel after an EvDone or EvErr. ctx cancellation interrupts the turn.
type Runner func(ctx context.Context, prompt string) <-chan SessionEvent

// approvalState is an approval being asked (TUI-10): the request and the scope
// options with a cursor.
type approvalState struct {
	ev   EvApproval
	opts []ApprovalDecision
	idx  int
	at   time.Time // when it appeared; keys inside approvalGrace are ignored
}

// approvalGrace swallows keystrokes that were already in flight when an approval
// appeared — the user typing their next prompt — so a stray Enter, digit or y is
// never taken as consent.
const approvalGrace = 400 * time.Millisecond

// Model is the root application model. It is copied on every update, so all
// mutable buffers it shares across copies are held by pointer.
type Model struct {
	caps     theme.Caps
	st       theme.Styles
	w, h     int
	phase    phase
	anim     *splash.Anim
	frame    int
	noSplash bool
	md       *mdCache

	// session wiring
	runner       Runner
	keySink      func(key string) (Runner, error)      // api-key capture: first run and /login (AUTH-7)
	info         func(name, arg string) (string, bool) // data-backed slash commands (TUI-14)
	mdCommands   map[string]MarkdownCommand            // Markdown slash commands (EXT-8)
	resumeNote   string                                // a startup offer to resume the previous session (TUI-15)
	authStatus   string
	capturingKey bool
	modeSet      func(string)
	rewind       func() (string, error)
	clear        func() error
	cwd, model   string
	mode, think  string
	models       []ModelChoice
	modelSet     func(string)
	thinkSet     func(string)
	thinkLevels  func(string) []string
	picker       *picker

	// input
	ta         textarea.Model
	history    []string
	histIdx    int
	histDraft  string
	palette    []string
	paletteIdx int
	escAt      time.Time // first Esc on a non-empty input; a second within EscClearTimeout clears it
	pastes     []string  // text pasted into the input this prompt, wrapped for the model (CTX-9)

	// transcript
	entries       []entry
	committed     int // entries[:committed] are printed to the terminal's scrollback
	printedLines  int // display lines printed so far, for the header-to-input gap
	headerPrinted bool
	cur           *strings.Builder // the reply streaming in this turn

	// the running turn
	running   bool
	cancel    context.CancelFunc
	evCh      <-chan SessionEvent
	turnStart time.Time
	step      string
	turnUsage bool
	approval  *approvalState
	// autoApprove is "yes, and don't ask again this session" — never for a
	// destructive command, and cleared on any mode change.
	autoApprove bool

	// usage shelves (TUI-7)
	sessionTokens int
	sessionCost   float64
	priced        bool
	contextPct    int

	// extension management panel (§15.2)
	ext       ExtensionManager
	extSnap   ExtensionSnapshot
	extStatus string
}

// Option configures the model.
type Option func(*Model)

// WithRunner wires the loop runner that a turn is dispatched to.
func WithRunner(r Runner) Option { return func(m *Model) { m.runner = r } }

// WithContext sets the header data (model, mode, working directory).
func WithContext(model, mode, dir string) Option {
	return func(m *Model) { m.model, m.mode, m.cwd = model, mode, dir }
}

// WithKeyEntry wires api-key capture: on a first run with no credential the
// screen asks for a Gemini key, and /login asks at any time; the sink stores it
// in the keychain and returns a wired runner.
func WithKeyEntry(sink func(key string) (Runner, error)) Option {
	return func(m *Model) { m.keySink = sink }
}

func (m Model) needKey() bool      { return m.runner == nil && m.keySink != nil }
func (m Model) showKeyEntry() bool { return m.needKey() || m.capturingKey }

// WithCommandInfo wires the provider that answers data-backed slash commands
// (/usage, /cost, /account, /mcp, /policy) with text to show.
func WithCommandInfo(info func(name, arg string) (string, bool)) Option {
	return func(m *Model) { m.info = info }
}

// MarkdownCommand is a user- or plugin-defined slash command whose body is sent
// to the model when the command is run (EXT-8).
type MarkdownCommand struct {
	Description string
	Body        string
}

// WithCommands registers Markdown slash commands, keyed by their name including
// the leading slash (EXT-8). Running one sends its body to the model.
func WithCommands(cmds map[string]MarkdownCommand) Option {
	return func(m *Model) { m.mdCommands = cmds }
}

// WithResume sets the startup offer shown when a resumable session exists for
// this directory (TUI-15); "" shows nothing. Running /resume continues it.
func WithResume(note string) Option {
	return func(m *Model) { m.resumeNote = note }
}

// WithThemeMode selects the light or dark palette (TUI-3: auto|light|dark).
// Uses zero-latency COLORFGBG detection for auto so PERF-2 launch stays fast.
func WithThemeMode(mode theme.Mode) Option {
	return func(m *Model) {
		resolved := theme.ResolveMode(mode)
		lipgloss.SetHasDarkBackground(resolved != theme.ModeLight)
		m.st = theme.NewStylesForMode(m.caps, resolved)
		m.ta = newInput(m.st)
	}
}

// modeCycle is the order shift+tab and /mode step through (TUI-11).
var modeCycle = []string{"ask", "accept-edits", "auto", "plan"}

// WithModeControl wires permission-mode switching.
func WithModeControl(cur string, set func(string)) Option {
	return func(m *Model) {
		if cur != "" {
			m.mode = cur
		}
		m.modeSet = set
	}
}

// setMode applies a permission mode (TUI-11) and clears any "don't ask again"
// grant, so a mode change re-establishes the gate.
func (m Model) setMode(mode string) Model {
	m.mode = mode
	m.autoApprove = false
	if m.modeSet != nil {
		m.modeSet(mode)
	}
	return m // the chip on the input's border shows the mode
}

func (m Model) cycleMode() Model {
	i := 0
	for j, md := range modeCycle {
		if md == m.mode {
			i = j
			break
		}
	}
	return m.setMode(modeCycle[(i+1)%len(modeCycle)])
}

func validMode(s string) bool {
	for _, md := range modeCycle {
		if md == s {
			return true
		}
	}
	return false
}

// WithRewind wires /rewind (EDIT-10, SESS-3).
func WithRewind(fn func() (string, error)) Option {
	return func(m *Model) { m.rewind = fn }
}

// WithClear wires /clear so it resets conversation history, rewind marks,
// edit tracker, plan, and session state cleanly (SESS-7).
func WithClear(fn func() error) Option {
	return func(m *Model) { m.clear = fn }
}

// ModelChoice is a model offered by the /model picker.
type ModelChoice struct {
	ID     string
	Detail string
}

// WithModelControl wires /model.
func WithModelControl(choices []ModelChoice, set func(string)) Option {
	return func(m *Model) { m.models, m.modelSet = choices, set }
}

// WithThinkControl wires /think.
func WithThinkControl(levels func(model string) []string, set func(string)) Option {
	return func(m *Model) { m.thinkLevels, m.thinkSet = levels, set }
}

func (m Model) setModel(id string) Model {
	m.model = id
	if m.modelSet != nil {
		m.modelSet(id)
	}
	m.note("model: " + id)
	return m
}

func (m Model) setThink(level string) Model {
	m.think = level
	if m.thinkSet != nil {
		m.thinkSet(level)
	}
	if level == "" {
		m.note("thinking: the model's default")
	} else {
		m.note("thinking: " + level)
	}
	return m
}

// New builds the root model. The launch animation is skipped when asked, or when
// the terminal has no colour (the glow needs colour to read).
func New(noSplash bool, opts ...Option) Model {
	// Gravity uses explicit sRGB palette colours (theme.go) and overrides all
	// textarea adaptive styles; declare dark background up front so lipgloss /
	// termenv does not stall ~130 ms probing OSC 11 before the first frame (PERF-1).
	lipgloss.SetHasDarkBackground(true)
	caps := theme.Detect()
	st := theme.NewStyles(caps)
	skipSplash := noSplash || caps.NoColor
	var anim *splash.Anim
	if !skipSplash {
		anim = splash.New(splashW, splashH)
	}
	m := Model{
		caps:     caps,
		st:       st,
		noSplash: skipSplash,
		anim:     anim,
		md:       newMDCache(),
		cur:      &strings.Builder{},
		ta:       newInput(st),
		phase:    phaseFirstRun,
	}
	for _, o := range opts {
		o(&m)
	}
	if m.resumeNote != "" {
		m.note(m.resumeNote) // TUI-15: the resume offer sits above the input on launch
	}
	m.layoutInput()
	return m
}

func (m Model) Init() tea.Cmd {
	if !m.noSplash {
		return tick()
	}
	return nil
}

func tick() tea.Cmd {
	return tea.Tick(time.Second/fps, func(time.Time) tea.Msg { return tickMsg{} })
}

func secTick() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return secTickMsg{} })
}

// note appends a dim informational line to the transcript.
func (m *Model) note(s string) {
	m.entries = append(m.entries, entry{kind: entNote, text: s, block: strings.Contains(s, "\n")})
}

// layoutInput sizes the textarea to the box's inner width and the rows its
// value needs.
func (m *Model) layoutInput() {
	inner := m.width() - 4
	if inner < 8 {
		inner = 8
	}
	m.ta.SetWidth(inner)
	m.ta.SetHeight(inputRows(m.ta.Value(), inner))
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		widthChanged := m.w != 0 && msg.Width != m.w
		m.w, m.h = msg.Width, msg.Height
		m.layoutInput()
		var cmd tea.Cmd
		if widthChanged && m.headerPrinted {
			cmd = m.reflow()
		}
		return m.flush(cmd)
	case tea.KeyMsg:
		mm, cmd := m.handleKey(msg)
		mm.layoutInput()
		return mm.flush(cmd)
	case tickMsg:
		if m.noSplash || m.anim.Done(m.frame) {
			return m, nil
		}
		m.frame++
		return m, tick()
	case secTickMsg:
		if m.running {
			return m, secTick()
		}
		return m, nil
	case SessionEvent:
		mm, cmd := m.handleEvent(msg)
		return mm.flush(cmd)
	case turnClosedMsg:
		if m.running {
			m.finishText()
			m.endTurn()
		}
		return m.flush(nil)
	}
	return m, nil
}

func (m Model) handleKey(msg tea.KeyMsg) (Model, tea.Cmd) {
	if msg.Type == tea.KeyCtrlC {
		resume := false
		if m.approval != nil {
			m.approval.ev.Reply <- Decline
			m.approval = nil
			resume = true
		}
		switch {
		case m.running && m.cancel != nil: // ctrl+c stops a running turn
			m.cancel()
			if resume {
				return m, waitForEvent(m.evCh)
			}
			return m, nil
		case m.ta.Value() != "": // then clears the input
			m.ta.Reset()
			m.palette = nil
			return m, nil
		}
		return m, tea.Quit // and on an empty idle input, quits
	}
	if m.approval != nil {
		return m.handleApprovalKey(msg)
	}
	if m.phase == phasePlugins {
		mm, cmd := m.handlePluginsKey(msg)
		return mm.(Model), cmd
	}
	if m.picker != nil {
		mm, cmd := m.handlePickerKey(msg)
		return mm.(Model), cmd
	}
	switch msg.Type {
	case tea.KeyShiftTab:
		if !m.running {
			return m.cycleMode(), nil
		}
		return m, nil
	case tea.KeyEsc:
		switch {
		case m.capturingKey && !m.needKey():
			m.capturingKey = false
			m.authStatus = ""
			m.ta.Reset()
		case len(m.palette) > 0:
			m.ta.Reset()
			m.palette = nil
		case m.running && m.cancel != nil:
			m.cancel() // interrupt; the session stays resumable (TUI-11)
		case m.ta.Value() != "":
			if !m.escAt.IsZero() && time.Since(m.escAt) <= EscClearTimeout {
				m.ta.Reset()
				m.escAt = time.Time{}
			} else {
				m.escAt = time.Now()
			}
		}
		return m, nil
	case tea.KeyCtrlO:
		m.toggleExpand()
		return m, nil
	case tea.KeyEnter:
		if len(m.palette) > 0 {
			mm, cmd := m.runCommand(m.palette[m.paletteIdx])
			return mm.(Model), cmd
		}
		return m.send()
	case tea.KeyTab:
		if len(m.palette) > 0 {
			if p := commonPrefix(m.palette); len(p) > len(m.ta.Value()) {
				m.ta.SetValue(p)
			} else {
				m.ta.SetValue(m.palette[m.paletteIdx])
			}
			m.ta.CursorEnd()
			m.refreshPalette()
		}
		return m, nil
	case tea.KeyUp, tea.KeyDown:
		if n := len(m.palette); n > 0 {
			if msg.Type == tea.KeyUp {
				m.paletteIdx = (m.paletteIdx - 1 + n) % n
			} else {
				m.paletteIdx = (m.paletteIdx + 1) % n
			}
			return m, nil
		}
		if m.ta.LineCount() <= 1 {
			if msg.Type == tea.KeyUp {
				m.recallHistory(-1)
			} else {
				m.recallHistory(1)
			}
			return m, nil
		}
	case tea.KeyRunes:
		if !msg.Paste && string(msg.Runes) == "?" && m.ta.Value() == "" && !m.showKeyEntry() {
			return m.openPicker(m.keysPicker()), nil
		}
	}
	m.escAt = time.Time{}
	if msg.Paste && len(msg.Runes) > 0 {
		m.pastes = append(m.pastes, string(msg.Runes))
	}
	if msg.Type == tea.KeySpace && len(msg.Runes) == 0 {
		msg.Runes = []rune{' '} // some sources send the space key without its rune
	}
	// Give the textarea its full height while it takes the key, so a multi-line
	// paste is not scrolled out of view before the box grows to fit it.
	m.ta.SetHeight(maxInputRows)
	var cmd tea.Cmd
	m.ta, cmd = m.ta.Update(msg)
	m.refreshPalette()
	return m, cmd
}

// toggleExpand expands or collapses the most recent expandable tool call still
// in the live transcript (ctrl+o, TUI-8).
func (m *Model) toggleExpand() {
	for i := len(m.entries) - 1; i >= m.committed; i-- {
		if e := m.entries[i]; e.kind == entTool && e.tool.expandable() {
			e.tool.expanded = !e.tool.expanded
			return
		}
	}
}

// send dispatches the submitted input: a slash command to an action, a typed key
// to the key sink, otherwise a prompt to the model.
func (m Model) send() (Model, tea.Cmd) {
	text := strings.TrimSpace(m.ta.Value())
	if text == "" {
		return m, nil
	}
	if m.showKeyEntry() {
		runner, err := m.keySink(text)
		m.ta.Reset()
		if err != nil {
			m.authStatus = "could not save the key: " + err.Error()
			return m, nil
		}
		m.runner = runner
		m.capturingKey = false
		m.authStatus = ""
		m.note("API key saved. Ask it to build, fix or explain something.")
		return m, nil
	}
	if strings.HasPrefix(text, "/") {
		m.pushHistory(text)
		mm, cmd := m.runCommand(text)
		return mm.(Model), cmd
	}
	m.pushHistory(text)
	return m.runPrompt(text)
}

// runPrompt dispatches a prompt to the model: the typed text, or a Markdown
// slash command's body (EXT-8). It commits the previous turn to scrollback,
// wraps any pasted text (CTX-9), and starts the turn.
func (m Model) runPrompt(text string) (Model, tea.Cmd) {
	if m.running {
		return m, nil // the next prompt waits for this turn; it stays in the input
	}
	if m.runner == nil {
		m.note("no model is connected — run /login to add a Gemini API key")
		return m, nil
	}
	commit := m.commitThrough(len(m.entries)) // the previous turn goes to scrollback
	m.entries = append(m.entries, entry{kind: entUser, text: text})
	m.ta.Reset()
	m.palette = nil
	m.running = true
	m.turnUsage = false
	m.cur.Reset()
	m.turnStart = time.Now()
	m.step = "thinking"
	// CTX-9: pasted text reaches the model inside <pasted_content id="…"> with a
	// random id, so a pasted document cannot pose as the user's own instruction.
	forModel := text
	for _, p := range m.pastes {
		if strings.TrimSpace(p) == "" || !strings.Contains(forModel, p) {
			continue
		}
		if wrapped, err := gctx.WrapPasted(p); err == nil {
			forModel = strings.Replace(forModel, p, wrapped, 1)
		}
	}
	m.pastes = nil
	runCtx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.evCh = m.runner(runCtx, forModel)
	return m, tea.Batch(commit, waitForEvent(m.evCh), secTick())
}

// finishText moves the streamed reply into the transcript as a text entry.
func (m *Model) finishText() {
	if m.cur.Len() > 0 {
		m.entries = append(m.entries, entry{kind: entText, text: m.cur.String()})
		m.cur.Reset()
	}
}

// stepLabel is the running status line's description of a tool call.
func stepLabel(name string, args map[string]any) string {
	return cleanLine(rawStepLabel(name, args))
}

func rawStepLabel(name string, args map[string]any) string {
	switch name {
	case "run_command":
		return "running " + argStr(args, "command")
	case "view_file", "view_file_outline":
		return "reading " + argStr(args, "path")
	case "edit", "write_to_file":
		return "editing " + argStr(args, "path")
	case "grep_search", "find_by_name", "tool_search":
		return "searching"
	case "delegate":
		return "running a subagent"
	}
	return displayName(name)
}

func isCanceled(err error) bool {
	return err != nil && (errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "context canceled"))
}

func (m Model) handleEvent(ev SessionEvent) (Model, tea.Cmd) {
	switch e := ev.(type) {
	case EvText:
		m.cur.WriteString(e.Text)
		m.step = "writing"
		return m, waitForEvent(m.evCh)
	case EvToolStart:
		m.finishText()
		m.entries = append(m.entries, entry{kind: entTool, tool: &toolEntry{name: e.Name, args: e.Args, running: true}})
		m.step = stepLabel(e.Name, e.Args)
		return m, waitForEvent(m.evCh)
	case EvTool:
		m.finishText()
		if e.Name == "update_topic" && !e.IsError {
			m.dropRunning(e.Name)
			m.entries = append(m.entries, entry{kind: entTopic, text: argStr(e.Args, "title"), sub: argStr(e.Args, "summary")})
		} else if t := m.runningTool(e.Name); t != nil {
			t.running, t.isErr, t.output, t.dur, t.diff, t.args = false, e.IsError, e.Output, e.Dur, e.Diff, e.Args
		} else {
			m.entries = append(m.entries, entry{kind: entTool, tool: &toolEntry{name: e.Name, args: e.Args,
				isErr: e.IsError, output: e.Output, dur: e.Dur, diff: e.Diff}})
		}
		m.step = "thinking"
		return m, waitForEvent(m.evCh)
	case EvUsage:
		m.turnUsage = true
		m.sessionTokens += e.Tokens
		m.contextPct = e.ContextPct
		if e.Priced {
			m.sessionCost += e.Cost
			m.priced = true
		}
		return m, waitForEvent(m.evCh)
	case EvRetry:
		// Say why the turn paused, in the transcript, so a slow turn is explained
		// rather than looking hung (MODEL-8).
		m.finishText()
		what := "the model is busy"
		if e.Status == 429 {
			what = "rate limited"
		}
		note := fmt.Sprintf("%s (%d) — retry %d of %d in %s", what, e.Status, e.Attempt, e.Max, e.Delay.Round(100*time.Millisecond))
		m.note(note)
		m.step = "waiting to retry"
		return m, waitForEvent(m.evCh)
	case EvApproval:
		if m.autoApprove && !e.Destructive {
			e.Reply <- ApproveOnce
			return m, waitForEvent(m.evCh)
		}
		m.finishText()
		opts := []ApprovalDecision{ApproveOnce, ApproveSession}
		if e.Rule != "" {
			opts = append(opts, ApproveAndRule) // only when the rule it writes is narrow
		}
		opts = append(opts, Decline)
		if e.Destructive {
			opts = []ApprovalDecision{ApproveOnce, Decline}
		}
		// The cursor starts on No (design main-approval): approving is a deliberate
		// move, never the default.
		m.approval = &approvalState{ev: e, opts: opts, idx: len(opts) - 1, at: time.Now()}
		m.step = "waiting for your approval"
		return m, nil // the pump resumes once the user answers
	case EvDone:
		if m.cur.Len() == 0 && e.Text != "" && !m.turnHasText() {
			m.cur.WriteString(e.Text)
		}
		m.finishText()
		if !m.turnUsage {
			m.sessionTokens += e.Tokens
		}
		switch {
		case e.Outcome == "error" && strings.Contains(e.Reason, "context canceled"):
			m.entries = append(m.entries, entry{kind: entInterrupted})
		case e.Outcome != "done" || e.Files > 0 || e.Verified != "":
			d := e
			m.entries = append(m.entries, entry{kind: entOutcome, out: &d})
		}
		m.endTurn()
		return m, nil
	case EvErr:
		m.finishText()
		if isCanceled(e.Err) {
			m.entries = append(m.entries, entry{kind: entInterrupted})
		} else {
			m.entries = append(m.entries, entry{kind: entError, errv: errViewOf(e.Err)})
		}
		m.endTurn()
		return m, nil
	}
	return m, nil
}

func (m *Model) endTurn() {
	m.running = false
	m.cancel = nil
	m.evCh = nil
	m.approval = nil
	m.step = ""
}

// turnHasText reports whether this turn already rendered model text.
func (m Model) turnHasText() bool {
	for i := len(m.entries) - 1; i >= 0; i-- {
		switch m.entries[i].kind {
		case entText:
			return true
		case entUser:
			return false
		}
	}
	return false
}

// runningTool finds the in-flight receipt for a tool name.
func (m Model) runningTool(name string) *toolEntry {
	for i := len(m.entries) - 1; i >= m.committed; i-- {
		if e := m.entries[i]; e.kind == entTool && e.tool.running && e.tool.name == name {
			return e.tool
		}
	}
	return nil
}

func (m *Model) dropRunning(name string) {
	for i := len(m.entries) - 1; i >= m.committed; i-- {
		if e := m.entries[i]; e.kind == entTool && e.tool.running && e.tool.name == name {
			m.entries = append(m.entries[:i], m.entries[i+1:]...)
			return
		}
	}
}

// handleApprovalKey takes the user's answer to a pending approval (TUI-10):
// ↑/↓ and Enter, or the option's number; Esc declines.
func (m Model) handleApprovalKey(msg tea.KeyMsg) (Model, tea.Cmd) {
	a := m.approval
	if !a.at.IsZero() && time.Since(a.at) < approvalGrace {
		return m, nil // typed before the question was on screen
	}
	choose := func(i int) (Model, tea.Cmd) {
		d := a.opts[i]
		a.ev.Reply <- d
		m.approval = nil
		m.step = "thinking"
		switch d {
		case ApproveSession:
			m.autoApprove = true // never reached for a destructive action
			m.note("approved — not asking again this session")
		case ApproveAndRule:
			m.note("approved — allow rule added to your policy")
		case Decline:
			m.note("declined — tell gravity what to do instead")
		default:
			m.note("approved")
		}
		return m, waitForEvent(m.evCh)
	}
	switch msg.Type {
	case tea.KeyUp:
		a.idx = (a.idx - 1 + len(a.opts)) % len(a.opts)
	case tea.KeyDown:
		a.idx = (a.idx + 1) % len(a.opts)
	case tea.KeyEnter:
		return choose(a.idx)
	case tea.KeyEsc:
		return choose(len(a.opts) - 1) // the last option is always Decline
	case tea.KeyRunes:
		if len(msg.Runes) == 1 {
			r := msg.Runes[0]
			if r >= '1' && int(r-'1') < len(a.opts) {
				return choose(int(r - '1'))
			}
			switch r {
			case 'y', 'Y':
				return choose(0)
			case 'n', 'N':
				return choose(len(a.opts) - 1)
			}
		}
	}
	return m, nil
}

// approvalLabel is an option's text in the approval list (POL-6 scopes); the
// policy option names the exact rule it would write.
func approvalLabel(d ApprovalDecision, rule string) string {
	switch d {
	case ApproveSession:
		return "Yes, and don't ask again this session"
	case ApproveAndRule:
		return "Yes, and add an allow rule to policy: " + rule
	case Decline:
		return "No, tell gravity what to do differently"
	}
	return "Yes"
}

// approvalBlock renders the pending approval inline (design main-approval): the
// exact command or the edit's diff, what is known about it, the question, and
// the scopes with a cursor.
func (m Model) approvalBlock(w int) []string {
	a := m.approval
	var lines []string
	subject := cleanLine(a.ev.Subject)
	if a.ev.Tool == "run_command" {
		lines = append(lines, "  "+m.st.Strong.Render(subject))
	} else {
		lines = append(lines, m.st.Accent.Render("● "+displayName(a.ev.Tool)+"("+subject+")"))
		if len(a.ev.Preview) > 0 {
			lines = append(lines, m.renderDiff(a.ev.Preview, w, 12)...)
		}
	}
	if a.ev.Detail != "" {
		lines = append(lines, m.st.Dim.Render("  "+cleanLine(a.ev.Detail)))
	}
	q := "Do you want to run this command?"
	switch a.ev.Tool {
	case "edit", "write_to_file":
		q = "Do you want to make this edit?"
	case "run_command":
	default:
		q = "Do you want to allow " + displayName(a.ev.Tool) + "?"
	}
	if a.ev.Destructive {
		q = m.warnStyle().Render("⚠ destructive  ") + m.st.Text.Render(q)
	} else {
		q = m.st.Text.Render(q)
	}
	lines = append(lines, "", q)
	for i, d := range a.opts {
		label := fmt.Sprintf("%d. %s", i+1, approvalLabel(d, cleanLine(a.ev.Rule)))
		if i == a.idx {
			lines = append(lines, m.st.Accent.Render("❯ "+label))
		} else {
			lines = append(lines, "  "+m.st.Text.Render(label))
		}
	}
	lines = append(lines, m.st.Dim.Render("  ↑↓ choose · enter select · esc no"))
	for i := range lines {
		lines[i] = ansiTruncate(lines[i], w)
	}
	return lines
}

// waitForEvent reads the next event from the turn's channel. A closed channel
// yields turnClosedMsg so the model cleanly exits the running state even if a
// runner closes the channel without sending EvDone or EvErr.
func waitForEvent(ch <-chan SessionEvent) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return turnClosedMsg{}
		}
		return ev
	}
}

// --- scrollback ------------------------------------------------------------------

// headerLines is the first-run header (with the animation while it plays).
func (m Model) headerLines(withAnim bool) []string {
	anim := ""
	if withAnim {
		anim = m.animFrame()
	}
	h := firstrun.View(m.st, m.width(), firstrun.Context{
		Model: m.model, Thinking: m.think, Dir: m.cwd, Anim: anim})
	return strings.Split(h, "\n")
}

// commitThrough prints entries[committed:k] — and the header, the first time —
// into the terminal's scrollback, and returns the print command.
func (m *Model) commitThrough(k int) tea.Cmd {
	if k > len(m.entries) {
		k = len(m.entries)
	}
	if k <= m.committed && m.headerPrinted {
		return nil
	}
	w := m.width()
	var lines []string
	if !m.headerPrinted {
		lines = append(lines, m.headerLines(false)...)
		m.headerPrinted = true
	}
	var prev *entry
	if m.committed > 0 {
		prev = &m.entries[m.committed-1]
	}
	body := m.renderEntries(m.entries[m.committed:k], prev, w)
	if prev == nil && len(body) > 0 && len(lines) > 0 {
		lines = append(lines, "")
	}
	lines = append(lines, body...)
	m.committed = k
	if len(lines) == 0 {
		return nil
	}
	m.printedLines += len(lines)
	return tea.Println(strings.Join(lines, "\n"))
}

// reflow repaints after a width change. The terminal re-wraps what is already
// on screen at the new width, which would leave the old frame above the new
// one, so the visible screen is cleared and the tail of the history that fits
// is printed again at the new width. Earlier scrollback is left untouched.
func (m *Model) reflow() tea.Cmd {
	w := m.width()
	all := m.headerLines(false)
	if body := m.renderEntries(m.entries[:m.committed], nil, w); len(body) > 0 {
		all = append(append(all, ""), body...)
	}
	room := m.h - len(m.footerLines()) - len(m.liveLines())
	if room < 0 {
		room = 0
	}
	if len(all) > room {
		all = all[len(all)-room:]
	}
	m.printedLines = len(all)
	if len(all) == 0 {
		return tea.ClearScreen
	}
	return tea.Sequence(tea.ClearScreen, tea.Println(strings.Join(all, "\n")))
}

// flush prints finished entries to scrollback when the live view would no
// longer fit the screen, so nothing is cropped away. A tool call still running
// stays live so its result can land on it.
func (m Model) flush(cmd tea.Cmd) (Model, tea.Cmd) {
	if m.h <= 0 {
		return m, cmd
	}
	for m.committed < len(m.entries) {
		if len(m.liveLines())+len(m.footerLines()) <= m.h {
			break
		}
		if e := m.entries[m.committed]; e.kind == entTool && e.tool.running {
			break
		}
		cmd = tea.Batch(cmd, m.commitThrough(m.committed+1))
	}
	return m, cmd
}

// liveLines renders what is above the footer and not yet in scrollback: the
// header until it is printed, the live entries, and the reply streaming in.
func (m Model) liveLines() []string {
	w := m.width()
	var top []string
	if !m.headerPrinted {
		top = append(top, m.headerLines(true)...)
	}
	var prev *entry
	if m.committed > 0 {
		prev = &m.entries[m.committed-1]
	}
	live := m.renderEntries(m.entries[m.committed:], prev, w)
	if len(top) > 0 && len(live) > 0 {
		top = append(top, "")
	}
	top = append(top, live...)
	if m.cur.Len() > 0 {
		if len(top) > 0 {
			top = append(top, "")
		}
		top = append(top, strings.Split(m.md.render(clean(m.cur.String()), w, m.caps.NoColor), "\n")...)
	}
	// A pending approval sits inline after the transcript, at the command it asks
	// about (design main-approval).
	if m.approval != nil {
		if len(top) > 0 {
			top = append(top, "")
		}
		top = append(top, m.approvalBlock(w)...)
	}
	return top
}

func (m Model) View() string {
	top := m.liveLines()
	footer := m.footerLines()
	if m.h > 0 {
		room := m.h - len(footer)
		if room < 0 {
			room = 0
		}
		if len(top) > room {
			top = top[len(top)-room:]
		}
		// The gap between the content and the input: the screen rows not taken by
		// the live content or by scrollback lines still visible above the view.
		for pad := room - len(top) - m.printedLines; pad > 0; pad-- {
			top = append(top, "")
		}
	}
	return strings.Join(append(top, footer...), "\n")
}

// animFrame renders the launch animation's current frame while it plays; once it
// settles it resolves to the static header (TUI-19).
func (m Model) animFrame() string {
	if m.noSplash || m.anim.Done(m.frame) {
		return ""
	}
	return m.anim.RenderANSI(m.frame, m.caps)
}

// footerLines is the region pinned to the bottom: a pending approval, an open
// picker or the palette, the running status line, the input box and the keybar.
func (m Model) footerLines() []string {
	var parts []string
	switch {
	case m.phase == phasePlugins:
		parts = append(parts, strings.Split(m.viewPlugins(), "\n")...)
	case m.picker != nil:
		parts = append(parts, strings.Split(m.viewPicker(), "\n")...)
	case len(m.palette) > 0:
		parts = append(parts, strings.Split(m.viewPalette(), "\n")...)
	}
	if m.running && m.approval == nil {
		parts = append(parts, m.statusLine())
	}
	if m.showKeyEntry() {
		parts = append(parts, m.st.Text.Render("Paste your Gemini API key and press enter — create one at https://aistudio.google.com/apikey"))
		parts = append(parts, strings.Split(m.inputBox([]string{m.st.Accent.Render("› ") + m.st.Text.Render(strings.Repeat("•", len([]rune(m.ta.Value()))))}), "\n")...)
		if m.authStatus != "" {
			parts = append(parts, m.st.Dim.Render(m.authStatus))
		}
	} else {
		parts = append(parts, strings.Split(m.inputBox(strings.Split(m.ta.View(), "\n")), "\n")...)
	}
	parts = append(parts, m.keybar())
	return parts
}

// statusLine is the live line above the input while a turn runs (TUI-6): the
// current step and how long the turn has run.
func (m Model) statusLine() string {
	step := m.step
	if step == "" {
		step = "thinking"
	}
	el := time.Since(m.turnStart).Truncate(time.Second)
	clock := fmt.Sprintf("%ds", int(el.Seconds()))
	if el >= time.Minute {
		clock = fmt.Sprintf("%dm%02ds", int(el.Minutes()), int(el.Seconds())%60)
	}
	return m.st.Accent.Render("● "+truncate(step, m.width()-40)+" … "+clock) +
		m.st.Dim.Render("   ·   esc to interrupt")
}

func truncate(s string, n int) string {
	if n < 8 {
		n = 8
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

var ansiStrip = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]`)

// transcriptText is the whole transcript as plain text (for tests and the
// screen-reader mode's parity).
func (m Model) transcriptText() string {
	return ansiStrip.ReplaceAllString(strings.Join(m.renderEntries(m.entries, nil, 100), "\n"), "")
}

// ansiTruncate cuts a styled line to width cells.
func ansiTruncate(s string, w int) string {
	if lipgloss.Width(s) <= w {
		return s
	}
	return ansi.Truncate(s, w-1, "…")
}
