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
	splashH = 16
	fps     = 30
)

type phase int

const (
	phaseSplash phase = iota
	phaseFirstRun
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

// EvDone ends a turn with its §7.2 outcome and final text.
type EvDone struct {
	Outcome string
	Text    string
}

// EvErr ends a turn with an error.
type EvErr struct{ Err error }

func (EvText) sessionEvent() {}
func (EvTool) sessionEvent() {}
func (EvDone) sessionEvent() {}
func (EvErr) sessionEvent()  {}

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
	keySink          func(key string) (Runner, error) // first-run api-key capture (AUTH-7)
	authStatus       string                           // status/error under the key prompt
	cwd, model, mode string
	input            string
	transcript       []string
	cur              strings.Builder // the model's in-progress reply this turn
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
	if skip {
		m.phase = phaseFirstRun
	}
	return m
}

func (m Model) Init() tea.Cmd {
	if m.phase == phaseSplash {
		return tick()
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
		if m.phase != phaseSplash {
			return m, nil
		}
		if m.anim.Done(m.frame) {
			m.phase = phaseFirstRun
			return m, nil
		}
		m.frame++
		return m, tick()
	case SessionEvent:
		return m.handleEvent(msg)
	}
	return m, nil
}

func (m Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyCtrlC:
		if m.cancel != nil {
			m.cancel()
		}
		return m, tea.Quit
	case tea.KeyEsc:
		if m.running && m.cancel != nil {
			m.cancel() // interrupt the running turn (TUI)
			return m, nil
		}
		m.input = ""
		return m, nil
	}

	if m.phase == phaseSplash {
		m.phase = phaseFirstRun // any key skips the splash
		return m, nil
	}
	if m.phase == phasePlugins {
		return m.handlePluginsKey(msg)
	}
	if m.running {
		return m, nil // keystrokes are ignored while a turn runs, except Esc/ctrl+c
	}

	switch msg.Type {
	case tea.KeyEnter:
		return m.send()
	case tea.KeyBackspace, tea.KeyDelete:
		if n := len(m.input); n > 0 {
			r := []rune(m.input)
			m.input = string(r[:len(r)-1])
		}
		return m, nil
	case tea.KeySpace:
		m.input += " "
		return m, nil
	case tea.KeyRunes:
		m.input += string(msg.Runes)
		return m, nil
	}
	return m, nil
}

// send dispatches the typed prompt to the runner and begins streaming events.
func (m Model) send() (tea.Model, tea.Cmd) {
	prompt := strings.TrimSpace(m.input)
	if prompt == "" {
		return m, nil
	}
	// A management slash command opens a panel instead of a model turn (§15.2).
	switch prompt {
	case "/plugins", "/skills", "/marketplaces":
		m.input = ""
		return m.enterPlugins()
	}
	// First-run api-key capture: with no runner yet, the typed value is the key.
	// Store it and wire the live runner, so the next prompt is a real task.
	if m.needKey() {
		runner, err := m.keySink(prompt)
		m.input = ""
		if err != nil {
			m.authStatus = "could not save the key: " + err.Error()
			return m, nil
		}
		m.runner = runner
		m.authStatus = ""
		m.transcript = append(m.transcript, m.st.Dim.Render("· API key saved. Ask it to build, fix or explain something."))
		return m, nil
	}
	if m.runner == nil {
		return m, nil
	}
	m.transcript = append(m.transcript, m.st.Accent.Render("› ")+prompt)
	m.input = ""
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
	}
	return m, nil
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
	if m.phase == phaseSplash {
		return center(m.anim.RenderANSI(m.frame, m.caps), splashW, splashH, m.w, m.h)
	}
	if m.phase == phasePlugins {
		return m.viewPlugins()
	}
	cw := m.w - 2
	if cw < 20 {
		cw = 78
	}
	// Empty transcript and idle → the first-run screen with the live header.
	if len(m.transcript) == 0 && !m.running {
		return "\n" + firstrun.View(m.st, cw, firstrun.Context{
			Model: m.model, Mode: m.mode, Dir: m.cwd, Input: m.input,
			NeedKey: m.needKey(), Status: m.authStatus}) + "\n"
	}
	var b strings.Builder
	for _, line := range m.transcript {
		b.WriteString(line)
		b.WriteByte('\n')
	}
	if m.running {
		if t := m.cur.String(); t != "" {
			b.WriteString(m.st.Text.Render(t))
			b.WriteByte('\n')
		}
		b.WriteString(m.st.Dim.Render("⏺ running… (esc to interrupt)"))
	} else {
		b.WriteString(m.st.Accent.Render("› ") + m.st.Text.Render(m.input))
	}
	return "\n" + b.String() + "\n"
}

// center pads a block of blockW×blockH so it sits in the middle of w×h.
func center(block string, blockW, blockH, w, h int) string {
	if w <= 0 || h <= 0 {
		return block
	}
	left := (w - blockW) / 2
	if left < 0 {
		left = 0
	}
	top := (h - blockH) / 2
	if top < 0 {
		top = 0
	}
	pad := strings.Repeat(" ", left)
	var b strings.Builder
	b.WriteString(strings.Repeat("\n", top))
	for i, line := range strings.Split(block, "\n") {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(pad)
		b.WriteString(line)
	}
	return b.String()
}
