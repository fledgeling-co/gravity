// Package tui is Gravity's Bubble Tea application. It plays the launch sequence
// (TUI-19), shows the first-run screen (TUI-6), and drives a live turn: the user
// types a prompt, the loop runs, and the streamed reply and tool receipts render
// in the transcript. The loop is injected as a Runner, so the TUI drives a
// scripted fake in tests and the real runtime loop in the binary — the same event
// stream the headless printer renders (§5.3).
package tui

import (
	"context"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/lprhodes/gravity/internal/theme"
	"github.com/lprhodes/gravity/internal/tui/firstrun"
	"github.com/lprhodes/gravity/internal/tui/splash"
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

// SessionEvent is one thing the loop reports to the TUI during a turn.
type SessionEvent interface{ sessionEvent() }

// EvText is a streamed fragment of the model's reply.
type EvText struct{ Text string }

// EvTool is a tool call's outcome, rendered as a receipt.
type EvTool struct {
	Name string
	OK   bool
}

// EvDone ends a turn with its §7.2 outcome, final text, and the turn's token use.
type EvDone struct {
	Outcome string
	Text    string
	Tokens  int
}

// EvErr ends a turn with an error.
type EvErr struct{ Err error }

// EvApproval asks the user to approve a tool call (TUI-10). The loop goroutine
// blocks on Reply until the UI sends the decision, so a headless-style auto-deny
// never happens in the TUI — the user is actually asked. Destructive marks a
// POL-4 destructive command, which is always asked, never auto-approved.
type EvApproval struct {
	Prompt      string
	Destructive bool
	Reply       chan bool
}

func (EvText) sessionEvent()     {}
func (EvTool) sessionEvent()     {}
func (EvDone) sessionEvent()     {}
func (EvErr) sessionEvent()      {}
func (EvApproval) sessionEvent() {}

// Runner starts a turn for a prompt and returns a channel of events; it closes
// the channel after an EvDone or EvErr. ctx cancellation interrupts the turn
// (TUI: Esc).
type Runner func(ctx context.Context, prompt string) <-chan SessionEvent

// Model is the root application model.
type Model struct {
	caps     theme.Caps
	st       theme.Styles
	w, h     int
	phase    phase
	anim     *splash.Anim
	frame    int
	noSplash bool

	// session
	runner           Runner
	keySink          func(key string) (Runner, error)      // first-run api-key capture (AUTH-7)
	info             func(name, arg string) (string, bool) // data-backed slash commands (TUI-14)
	authStatus       string                                // status/error under the key prompt
	capturingKey     bool                                  // /login asked to (re)enter a key
	modeSet          func(string)                          // apply a permission-mode change to the runner
	rewind           func() (string, error)                // undo the last turn (EDIT-10, SESS-3)
	approving        bool                                  // a tool call awaits the user's decision (TUI-10)
	approvalText     string                                // what is being approved
	approvalDestruct bool                                  // the pending call is destructive (always asked)
	approvalReply    chan bool                             // the loop goroutine blocks on this
	autoApprove      bool                                  // "yes, and don't ask again this session" (non-destructive only)
	cwd, model, mode string
	think            string                // thinking level; "" = the model's default (MODEL-5)
	models           []ModelChoice         // offered by the /model picker
	modelSet         func(string)          // apply a model change to the runner
	thinkSet         func(string)          // apply a thinking-level change to the runner
	thinkLevels      func(string) []string // the levels a model supports, for /think
	picker           *picker               // an open /help, /model, /mode or /think list
	input            string
	palette          []string // command-palette matches for the current input (TUI-14)
	paletteIdx       int
	transcript       []string
	cur              strings.Builder // the model's in-progress reply this turn
	sessionTokens    int             // accumulated tokens across the session (TUI-7)
	running          bool
	cancel           context.CancelFunc
	evCh             <-chan SessionEvent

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

// WithKeyEntry wires first-run api-key capture. When no runner is available (no
// credential configured), the first-run screen asks for a Gemini API key; on
// submit the sink stores it in the keychain and returns a wired runner, so a
// first run is authenticated without leaving the TUI.
func WithKeyEntry(sink func(key string) (Runner, error)) Option {
	return func(m *Model) { m.keySink = sink }
}

// needKey reports whether the first-run screen should ask for an api key: there
// is no runner yet, but a sink that can create one from a key is wired.
func (m Model) needKey() bool { return m.runner == nil && m.keySink != nil }

// showKeyEntry reports whether the key-entry prompt should be shown: on first run
// with no runner, or when /login asked to (re)enter a key.
func (m Model) showKeyEntry() bool { return m.needKey() || m.capturingKey }

// WithCommandInfo wires the provider that answers data-backed slash commands
// (/usage, /model, /policy, /account, …) with text to display, so the TUI need
// not import the cmd layer. It returns (text, true) when it handled the command.
func WithCommandInfo(info func(name, arg string) (string, bool)) Option {
	return func(m *Model) { m.info = info }
}

// modeCycle is the order shift+tab and /mode step through (TUI-11).
var modeCycle = []string{"ask", "accept-edits", "auto", "plan"}

// WithModeControl wires permission-mode switching: cur is the mode shown in the
// header at start, and set applies a change to the runner for the next turn.
func WithModeControl(cur string, set func(string)) Option {
	return func(m *Model) {
		if cur != "" {
			m.mode = cur
		}
		m.modeSet = set
	}
}

// setMode applies a permission mode (TUI-11): updates the header and the runner,
// and clears any "don't ask again" grant, so a mode change re-establishes the gate.
func (m Model) setMode(mode string) Model {
	m.mode = mode
	m.autoApprove = false
	if m.modeSet != nil {
		m.modeSet(mode)
	}
	m.note("permission mode: " + mode)
	return m
}

// cycleMode advances to the next permission mode (shift+tab, TUI-11).
func (m Model) cycleMode() Model {
	i := 0
	for j, mode := range modeCycle {
		if mode == m.mode {
			i = j
			break
		}
	}
	return m.setMode(modeCycle[(i+1)%len(modeCycle)])
}

func validMode(s string) bool {
	for _, mode := range modeCycle {
		if mode == s {
			return true
		}
	}
	return false
}

// WithRewind wires /rewind: undo the last turn's file edits and drop it from the
// conversation (EDIT-10, SESS-3). It returns a status line to show.
func WithRewind(fn func() (string, error)) Option {
	return func(m *Model) { m.rewind = fn }
}

// ModelChoice is a model offered by the /model picker.
type ModelChoice struct {
	ID     string
	Detail string
}

// WithModelControl wires /model: the models offered and the function that applies
// a pick to the runner for the next turn.
func WithModelControl(choices []ModelChoice, set func(string)) Option {
	return func(m *Model) { m.models, m.modelSet = choices, set }
}

// WithThinkControl wires /think: levels reports what a model supports, and set
// applies a pick ("" = the model's default) to the runner for the next turn.
func WithThinkControl(levels func(model string) []string, set func(string)) Option {
	return func(m *Model) { m.thinkLevels, m.thinkSet = levels, set }
}

// setModel switches the model for the next turn.
func (m Model) setModel(id string) Model {
	m.model = id
	if m.modelSet != nil {
		m.modelSet(id)
	}
	m.note("model: " + id)
	return m
}

// setThink sets the thinking level for the next turn ("" = the model's default).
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

// New builds the root model. The splash is skipped when asked, or when the
// terminal has no colour (the glow and fades need colour to read).
func New(noSplash bool, opts ...Option) Model {
	caps := theme.Detect()
	skip := noSplash || caps.NoColor
	m := Model{
		caps:     caps,
		st:       theme.NewStyles(caps),
		noSplash: skip,
		anim:     splash.New(splashW, splashH),
	}
	for _, o := range opts {
		o(&m)
	}
	m.phase = phaseFirstRun // the launch animation renders as a header, not a separate screen
	return m
}

func (m Model) Init() tea.Cmd {
	if !m.noSplash {
		return tick() // animate the launch header
	}
	return nil
}

func tick() tea.Cmd {
	return tea.Tick(time.Second/fps, func(time.Time) tea.Msg { return tickMsg{} })
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.w, m.h = msg.Width, msg.Height
		return m, nil
	case tea.KeyMsg:
		return m.handleKey(msg)
	case tickMsg:
		if m.noSplash || m.anim.Done(m.frame) {
			return m, nil // animation finished (or disabled): hold the last frame
		}
		m.frame++
		return m, tick()
	case SessionEvent:
		return m.handleEvent(msg)
	}
	return m, nil
}

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.Type == tea.KeyCtrlC {
		resume := false
		if m.approvalReply != nil {
			select {
			case m.approvalReply <- false: // decline a pending approval
			default:
			}
			m.approving, m.approvalReply = false, nil
			resume = true // the event pump paused for the approval; restart it
		}
		// ctrl+c stops a running turn (the keybar's "ctrl+c stop"); idle, it quits.
		if m.running && m.cancel != nil {
			m.cancel()
			if resume {
				return m, waitForEvent(m.evCh)
			}
			return m, nil
		}
		return m, tea.Quit
	}
	// A pending approval takes the next key (TUI-10), even while a turn runs.
	if m.approving {
		return m.handleApprovalKey(msg)
	}
	if m.phase == phasePlugins {
		return m.handlePluginsKey(msg)
	}
	if m.picker != nil {
		return m.handlePickerKey(msg)
	}
	// shift+tab cycles the permission mode (TUI-11), idle only.
	if msg.Type == tea.KeyShiftTab && !m.running {
		return m.cycleMode(), nil
	}
	// Esc: interrupt a running turn, else clear the input and close the palette.
	if msg.Type == tea.KeyEsc {
		if m.running && m.cancel != nil {
			m.cancel()
			return m, nil
		}
		m.input = ""
		m.palette = nil
		return m, nil
	}
	if m.running {
		return m, nil // keystrokes are ignored while a turn runs, except Esc/ctrl+c
	}

	switch msg.Type {
	case tea.KeyEnter:
		return m.send()
	case tea.KeyTab:
		// Complete the command as far as is unambiguous, then to the selection.
		if len(m.palette) > 0 {
			if p := commonPrefix(m.palette); len(p) > len(m.input) {
				m.input = p
			} else {
				m.input = m.palette[m.paletteIdx]
			}
			m.refreshPalette()
		}
		return m, nil
	case tea.KeyUp:
		if n := len(m.palette); n > 0 {
			m.paletteIdx = (m.paletteIdx - 1 + n) % n
		}
		return m, nil
	case tea.KeyDown:
		if n := len(m.palette); n > 0 {
			m.paletteIdx = (m.paletteIdx + 1) % n
		}
		return m, nil
	case tea.KeyBackspace, tea.KeyDelete:
		if n := len(m.input); n > 0 {
			r := []rune(m.input)
			m.input = string(r[:len(r)-1])
		}
		m.refreshPalette()
		return m, nil
	case tea.KeySpace:
		m.input += " "
		m.refreshPalette()
		return m, nil
	case tea.KeyRunes:
		m.input += string(msg.Runes)
		m.refreshPalette()
		return m, nil
	}
	return m, nil
}

// send dispatches the submitted input: a slash command to an action, a typed key
// to the key sink, otherwise a prompt to the model.
func (m Model) send() (tea.Model, tea.Cmd) {
	// With the palette open, Enter runs the highlighted command (cursor-driven).
	if len(m.palette) > 0 {
		return m.runCommand(m.palette[m.paletteIdx])
	}
	prompt := strings.TrimSpace(m.input)
	if prompt == "" {
		return m, nil
	}
	// A slash command dispatches to an action, never to the model (TUI-14).
	if strings.HasPrefix(prompt, "/") {
		return m.runCommand(prompt)
	}
	// Key capture: with no runner yet (or after /login), the typed value is the key.
	if m.showKeyEntry() {
		runner, err := m.keySink(prompt)
		m.input = ""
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
	if m.runner == nil {
		return m, nil
	}
	m.transcript = append(m.transcript, m.st.Accent.Render("› ")+prompt)
	m.input = ""
	m.palette = nil
	m.running = true
	m.cur.Reset()

	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.evCh = m.runner(ctx, prompt)
	return m, waitForEvent(m.evCh)
}

func (m Model) handleEvent(ev SessionEvent) (tea.Model, tea.Cmd) {
	switch e := ev.(type) {
	case EvText:
		m.cur.WriteString(e.Text)
		return m, waitForEvent(m.evCh)
	case EvTool:
		mark := m.st.Dim.Render("⎿")
		if !e.OK {
			mark = m.st.Strong.Render("⎿")
		}
		m.transcript = append(m.transcript, m.st.Dim.Render("⏺ ")+e.Name+" "+mark)
		return m, waitForEvent(m.evCh)
	case EvDone:
		if t := m.cur.String(); t != "" {
			m.transcript = append(m.transcript, m.st.Text.Render(t))
		} else if e.Text != "" {
			m.transcript = append(m.transcript, m.st.Text.Render(e.Text))
		}
		m.sessionTokens += e.Tokens
		m.transcript = append(m.transcript, m.st.Dim.Render("· "+e.Outcome))
		m.running = false
		m.cancel = nil
		m.evCh = nil
		return m, nil
	case EvErr:
		m.transcript = append(m.transcript, m.st.Strong.Render("error: "+e.Err.Error()))
		m.running = false
		m.cancel = nil
		m.evCh = nil
		return m, nil
	case EvApproval:
		// Auto-approve only non-destructive calls when the user chose "don't ask
		// again"; a destructive (POL-4) call is always surfaced (TUI-10).
		if m.autoApprove && !e.Destructive {
			e.Reply <- true
			return m, waitForEvent(m.evCh)
		}
		m.approving = true
		m.approvalText = e.Prompt
		m.approvalDestruct = e.Destructive
		m.approvalReply = e.Reply
		return m, nil
	}
	return m, nil
}

// handleApprovalKey takes the user's decision on a pending tool-call approval
// (TUI-10): 1/y/enter approve, 2/a approve and stop asking this session, 3/n/esc
// decline. The decision is sent back to the blocked loop goroutine.
func (m Model) handleApprovalKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	decide := func(yes, remember bool) (tea.Model, tea.Cmd) {
		if m.approvalReply != nil {
			m.approvalReply <- yes
		}
		if remember && !m.approvalDestruct {
			m.autoApprove = true // never remember a destructive approval
		}
		m.approving = false
		m.approvalReply = nil
		m.approvalText = ""
		m.approvalDestruct = false
		if yes {
			m.note("approved")
		} else {
			m.note("declined")
		}
		return m, waitForEvent(m.evCh)
	}
	switch {
	case msg.Type == tea.KeyEnter:
		return decide(true, false)
	case msg.Type == tea.KeyEsc:
		return decide(false, false)
	case msg.Type == tea.KeyRunes && len(msg.Runes) == 1:
		switch msg.Runes[0] {
		case '1', 'y', 'Y':
			return decide(true, false)
		case '2', 'a', 'A':
			return decide(true, true)
		case '3', 'n', 'N':
			return decide(false, false)
		}
	}
	return m, nil
}

// approvalDialog renders the inline approval prompt (TUI-10). A destructive
// action is marked and cannot be remembered — it is always asked (POL-4).
func (m Model) approvalDialog() string {
	if m.approvalDestruct {
		return m.st.Strong.Render("approve DESTRUCTIVE action? ") + m.st.Text.Render(m.approvalText) + "\n" +
			m.st.Dim.Render("  1 yes   3 no   (enter = yes, esc = no)")
	}
	return m.st.Strong.Render("approve? ") + m.st.Text.Render(m.approvalText) + "\n" +
		m.st.Dim.Render("  1 yes   2 yes, don't ask again   3 no   (enter = yes, esc = no)")
}

// waitForEvent reads the next event from the turn's channel. A closed channel
// yields nil (no further command), ending the pump.
func waitForEvent(ch <-chan SessionEvent) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return nil
		}
		return ev
	}
}

func (m Model) View() string {
	if m.phase == phasePlugins {
		return m.viewPlugins()
	}
	w := m.width()
	// The top region: the first-run header (with the launch animation above it
	// while it plays) when the conversation is empty, otherwise the transcript and
	// the reply streaming in. Lines are wrapped to the width so the height
	// arithmetic matches what the terminal draws.
	var top []string
	if len(m.transcript) == 0 && !m.running {
		header := firstrun.View(m.st, w, firstrun.Context{
			Model: m.model, Thinking: m.think, Dir: m.cwd, Anim: m.animFrame()})
		top = strings.Split(header, "\n")
	} else {
		entries := m.transcript
		if m.running && m.cur.Len() > 0 {
			entries = append(append([]string{}, entries...), m.st.Text.Render(m.cur.String()))
		}
		top = m.wrapLines(entries)
	}
	footer := strings.Split(m.renderFooter(), "\n")

	// Inline renderer: the header sits at the top and the input at the bottom with
	// empty space between (design of record main-empty), all in the normal buffer
	// so it can be selected and copied. When the top does not fit, its oldest lines
	// (the animation first) drop off; the view never exceeds the terminal height.
	if m.h > 0 {
		room := m.h - len(footer)
		if room < 0 {
			room = 0
		}
		if len(top) > room {
			top = top[len(top)-room:]
		}
		for len(top) < room {
			top = append(top, "")
		}
	}
	return strings.Join(append(top, footer...), "\n")
}

// animFrame renders the launch animation's current frame while it plays; once it
// settles it resolves to the static header (TUI-19), so the wordmark appears once.
func (m Model) animFrame() string {
	if m.noSplash || m.anim.Done(m.frame) {
		return ""
	}
	return m.anim.RenderANSI(m.frame, m.caps)
}

// renderFooter renders the region pinned to the bottom: an open picker or the
// command palette, the running/approval status line (while a turn runs), the
// api-key prompt or the full-width input with its shelves, and the keybar.
func (m Model) renderFooter() string {
	var parts []string
	switch {
	case m.picker != nil:
		parts = append(parts, m.viewPicker())
	case len(m.palette) > 0:
		parts = append(parts, m.viewPalette())
	}
	if m.running {
		if m.approving {
			parts = append(parts, m.approvalDialog())
		} else {
			parts = append(parts, m.st.Dim.Render("⏺ running…  esc or ctrl+c to stop"))
		}
	}
	if m.showKeyEntry() {
		parts = append(parts, m.st.Text.Render("Paste your Gemini API key and press enter — create one at https://aistudio.google.com/apikey"))
		parts = append(parts, m.inputBox(strings.Repeat("•", len([]rune(m.input)))))
		if m.authStatus != "" {
			parts = append(parts, m.st.Dim.Render(m.authStatus))
		}
	} else {
		parts = append(parts, m.inputBox(m.input))
	}
	parts = append(parts, m.keybar())
	return strings.Join(parts, "\n")
}
