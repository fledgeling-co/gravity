// Package tui is Gravity's Bubble Tea application. This first slice wires the
// one-off launch sequence (PRD TUI-19) to the static first-run screen (TUI-6);
// the agent loop, input and model backend arrive in M1.
package tui

import (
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
)

type tickMsg struct{}

// Model is the root application model.
type Model struct {
	caps     theme.Caps
	st       theme.Styles
	w, h     int
	phase    phase
	anim     *splash.Anim
	frame    int
	noSplash bool
}

// New builds the root model. The splash is skipped when asked, or when the
// terminal has no colour (the glow and fades need colour to read).
func New(noSplash bool) Model {
	caps := theme.Detect()
	skip := noSplash || caps.NoColor
	m := Model{
		caps:     caps,
		st:       theme.NewStyles(caps),
		noSplash: skip,
		anim:     splash.New(splashW, splashH),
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
		switch msg.String() {
		case "ctrl+c", "q":
			return m, tea.Quit
		default:
			if m.phase == phaseSplash { // any key skips the splash
				m.phase = phaseFirstRun
			}
			return m, nil
		}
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
	}
	return m, nil
}

func (m Model) View() string {
	switch m.phase {
	case phaseSplash:
		return center(m.anim.RenderANSI(m.frame, m.caps), splashW, splashH, m.w, m.h)
	default:
		cw := m.w - 2
		if cw < 20 {
			cw = 78
		}
		return "\n" + firstrun.View(m.st, cw) + "\n"
	}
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
