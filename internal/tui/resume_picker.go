package tui

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/fledgeling-co/gravity/internal/theme"
)

// Interactive searchable `/resume` session picker and `/fork --pick` turn
// picker (SESS-8, SESS-9, SESS-10, TUI-3, TUI-12, TUI-17, TUI-18).
//
// Both components implement tea.Model so they can be embedded inside the root
// TUI model (Wave 1 Integration) or run standalone in `tea.NewProgram` (e.g.
// `gty -r` / `gty sessions resume` in an interactive TTY). They depend only on
// Phase 0 contracts (SessionManager, SessionSummary) and internal/theme.

// sanitizePickerText strips all 7-bit and 8-bit (raw or UTF-8) ANSI/OSC/CSI/
// DCS/SOS/PM/APC escape sequences, BEL, C0/C1 controls, DEL, and bidi override
// runes from untrusted session metadata before rendering into the TUI or
// emitting a window title (SEC-3, SESS-8).
func sanitizePickerText(s string) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	lastSpace := true
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			i = pickerSkip7BitEscape(s, i)
			continue
		}
		if c1, w, ok := pickerPeekC1(s, i); ok {
			i = pickerSkip8BitEscape(s, i, c1, w)
			continue
		}
		r, sz := utf8.DecodeRuneInString(s[i:])
		i += sz
		if r == utf8.RuneError && sz == 1 {
			continue
		}
		switch {
		case r == '\r' || r == '\n' || r == '\t' || unicode.IsSpace(r):
			if !lastSpace {
				b.WriteByte(' ')
				lastSpace = true
			}
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
			continue
		case (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) || r == 0x200e || r == 0x200f || r == 0xfeff:
			continue
		default:
			b.WriteRune(r)
			lastSpace = false
		}
	}
	return strings.TrimSpace(b.String())
}

func pickerPeekC1(s string, i int) (byte, int, bool) {
	b := s[i]
	if b >= 0x80 && b <= 0x9f {
		return b, 1, true
	}
	if b == 0xc2 && i+1 < len(s) && s[i+1] >= 0x80 && s[i+1] <= 0x9f {
		return s[i+1], 2, true
	}
	return 0, 0, false
}

func pickerSkip7BitEscape(s string, i int) int {
	i++
	if i >= len(s) {
		return i
	}
	switch s[i] {
	case '[':
		return pickerSkipCSI(s, i+1)
	case ']':
		return pickerSkipStrTerm(s, i+1, true)
	case 'P', 'X', '^', '_':
		return pickerSkipStrTerm(s, i+1, false)
	default:
		if s[i] >= 0x20 && s[i] <= 0x2f {
			for i < len(s) && s[i] >= 0x20 && s[i] <= 0x2f {
				i++
			}
			if i < len(s) && s[i] >= 0x30 && s[i] <= 0x7e {
				i++
			}
			return i
		}
		if s[i] >= 0x30 && s[i] <= 0x7e {
			return i + 1
		}
		return i
	}
}

func pickerSkip8BitEscape(s string, i int, c1 byte, width int) int {
	i += width
	switch c1 {
	case 0x9b:
		return pickerSkipCSI(s, i)
	case 0x9d:
		return pickerSkipStrTerm(s, i, true)
	case 0x90, 0x98, 0x9e, 0x9f:
		return pickerSkipStrTerm(s, i, false)
	default:
		return i
	}
}

func pickerSkipCSI(s string, i int) int {
	for i < len(s) && s[i] >= 0x30 && s[i] <= 0x3f {
		i++
	}
	for i < len(s) && s[i] >= 0x20 && s[i] <= 0x2f {
		i++
	}
	if i < len(s) && s[i] >= 0x40 && s[i] <= 0x7e {
		i++
	}
	return i
}

func pickerSkipStrTerm(s string, i int, allowBEL bool) int {
	for i < len(s) {
		if allowBEL && s[i] == 0x07 {
			return i + 1
		}
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '\\' {
			return i + 2
		}
		if c1, w, ok := pickerPeekC1(s, i); ok && c1 == 0x9c {
			return i + w
		}
		i++
	}
	return i
}

// WindowTitleCmd returns a Bubble Tea command that updates the terminal window
// title via OSC 0/2 when enabled (SESS-8, `ui.set_window_title`). Both title
// and repo are stripped of escape sequences and control characters.
func WindowTitleCmd(enabled bool, title, repo string) tea.Cmd {
	if !enabled {
		return nil
	}
	t := sanitizePickerText(title)
	r := sanitizePickerText(repo)
	var formatted string
	switch {
	case t != "" && r != "" && t != r:
		formatted = "gty — " + t + " · " + r
	case t != "":
		formatted = "gty — " + t
	case r != "":
		formatted = "gty — " + r
	default:
		formatted = "gty"
	}
	if runes := []rune(formatted); len(runes) > 120 {
		formatted = strings.TrimSpace(string(runes[:119])) + "…"
	}
	return tea.SetWindowTitle(formatted)
}

// ClearWindowTitleCmd resets the terminal window title cleanly on exit when
// `ui.set_window_title` is enabled (SESS-8).
func ClearWindowTitleCmd(enabled bool) tea.Cmd {
	if !enabled {
		return nil
	}
	return tea.SetWindowTitle("")
}

// ResumePickedMsg is emitted when the user selects a session in ResumePicker.
type ResumePickedMsg struct {
	Session SessionSummary
}

// ResumeCancelledMsg is emitted when the user cancels ResumePicker with Esc/q.
type ResumeCancelledMsg struct{}

// ForkTurnItem describes one turn offered by ForkTurnPicker (`/fork --pick`, SESS-10).
type ForkTurnItem struct {
	Turn      int
	Prompt    string
	ToolCalls int
	Outcome   string
	Time      time.Time
}

// ForkTurnPickedMsg is emitted when the user selects a turn in ForkTurnPicker.
type ForkTurnPickedMsg struct {
	Turn ForkTurnItem
}

// ForkTurnCancelledMsg is emitted when the user cancels ForkTurnPicker with Esc/q.
type ForkTurnCancelledMsg struct{}

// ResumePickerOption configures ResumePicker and ForkTurnPicker.
type ResumePickerOption func(*pickerConfig)

type pickerConfig struct {
	caps    theme.Caps
	mode    theme.Mode
	hasCaps bool
	width   int
	height  int
	cwd     string
	ascii   bool
	now     func() time.Time
	initial []SessionSummary
	hasInit bool
}

// WithPickerTheme sets explicit terminal colour capabilities and light/dark
// theme mode (TUI-3, TUI-17).
func WithPickerTheme(caps theme.Caps, mode theme.Mode) ResumePickerOption {
	return func(c *pickerConfig) {
		c.caps = caps
		c.mode = mode
		c.hasCaps = true
	}
}

// WithPickerSize sets the initial viewport width and height in terminal cells.
func WithPickerSize(width, height int) ResumePickerOption {
	return func(c *pickerConfig) {
		c.width = width
		c.height = height
	}
}

// WithPickerWorkspace sets the active workspace directory so sessions from the
// current workspace sort first when "all workspaces" is toggled on (SESS-9).
func WithPickerWorkspace(cwd string) ResumePickerOption {
	return func(c *pickerConfig) { c.cwd = cwd }
}

// WithPickerASCII enables ASCII-only glyphs for terminals without Unicode support (TUI-12).
func WithPickerASCII(ascii bool) ResumePickerOption {
	return func(c *pickerConfig) { c.ascii = ascii }
}

// WithPickerNow overrides the clock for deterministic relative timestamps in tests.
func WithPickerNow(now func() time.Time) ResumePickerOption {
	return func(c *pickerConfig) { c.now = now }
}

// WithPickerSessions seeds the picker with an explicit slice of sessions instead
// of querying a SessionManager.
func WithPickerSessions(sessions []SessionSummary) ResumePickerOption {
	return func(c *pickerConfig) {
		c.initial = append([]SessionSummary(nil), sessions...)
		c.hasInit = true
	}
}

func resolvePickerConfig(opts []ResumePickerOption) pickerConfig {
	cfg := pickerConfig{
		mode:   theme.ModeAuto,
		width:  80,
		height: 24,
		now:    time.Now,
	}
	for _, o := range opts {
		if o != nil {
			o(&cfg)
		}
	}
	if !cfg.hasCaps {
		cfg.caps = theme.Detect()
	}
	if cfg.now == nil {
		cfg.now = time.Now
	}
	return cfg
}

// ResumePicker is an interactive, keyboard-only searchable Bubble Tea session
// picker backing `/resume` and `gty -r` (SESS-9, TUI-18).
//
// Keys:
//   - ↑/↓ or k/j, PgUp/PgDn, Home/End: move selection
//   - /: enter live search filter mode (any runes filter live; Ctrl+A toggles scope; Esc exits search)
//   - a (or Ctrl+A): toggle between current workspace and all workspaces
//   - Enter: select highlighted session (emits ResumePickedMsg)
//   - Esc / q / Ctrl+C: cancel (emits ResumeCancelledMsg)
type ResumePicker struct {
	mgr   SessionManager
	caps  theme.Caps
	mode  theme.Mode
	st    theme.Styles
	w, h  int
	cwd   string
	ascii bool
	now   func() time.Time

	allSessions   []SessionSummary // backing store when mgr == nil
	items         []SessionSummary // currently visible rows after scope & search filter
	idx           int
	allWorkspaces bool
	searchFocused bool
	filter        string
	loadErr       string

	picked    SessionSummary
	hasPicked bool
	cancelled bool
}

// NewResumePicker builds a ResumePicker backed by mgr (or seeded via
// WithPickerSessions) and loads the initial session list immediately.
func NewResumePicker(mgr SessionManager, opts ...ResumePickerOption) ResumePicker {
	cfg := resolvePickerConfig(opts)
	p := ResumePicker{
		mgr:         mgr,
		caps:        cfg.caps,
		mode:        cfg.mode,
		st:          theme.NewStylesForMode(cfg.caps, cfg.mode),
		w:           cfg.width,
		h:           cfg.height,
		cwd:         cfg.cwd,
		ascii:       cfg.ascii,
		now:         cfg.now,
		allSessions: cfg.initial,
	}
	p.reload()
	return p
}

// Init implements tea.Model.
func (p ResumePicker) Init() tea.Cmd { return nil }

// AllWorkspaces reports whether sessions from all workspaces are shown.
func (p ResumePicker) AllWorkspaces() bool { return p.allWorkspaces }

// SearchFocused reports whether the live search input currently has focus.
func (p ResumePicker) SearchFocused() bool { return p.searchFocused }

// Filter returns the active live search query.
func (p ResumePicker) Filter() string { return p.filter }

// Items returns the currently filtered and ordered session rows.
func (p ResumePicker) Items() []SessionSummary {
	out := make([]SessionSummary, len(p.items))
	copy(out, p.items)
	return out
}

// Selected returns the session picked with Enter, if any.
func (p ResumePicker) Selected() (SessionSummary, bool) { return p.picked, p.hasPicked }

// Cancelled reports whether the user dismissed the picker without selecting.
func (p ResumePicker) Cancelled() bool { return p.cancelled }

// Done reports whether the picker has terminated via selection or cancellation.
func (p ResumePicker) Done() bool { return p.hasPicked || p.cancelled }

// SetFilter programmatically updates the search filter and refreshes rows.
func (p *ResumePicker) SetFilter(q string) {
	p.filter = sanitizePickerText(q)
	p.idx = 0
	p.reload()
}

// ToggleAllWorkspaces flips workspace scope and refreshes rows.
func (p *ResumePicker) ToggleAllWorkspaces() {
	p.allWorkspaces = !p.allWorkspaces
	p.idx = 0
	p.reload()
}

// Update implements tea.Model.
func (p ResumePicker) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		if m.Width > 0 {
			p.w = m.Width
		}
		if m.Height > 0 {
			p.h = m.Height
		}
		return p, nil
	case tea.KeyMsg:
		return p.handleKey(m)
	}
	return p, nil
}

func (p ResumePicker) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if p.searchFocused {
		return p.handleSearchKey(msg)
	}
	switch msg.Type {
	case tea.KeyEsc, tea.KeyCtrlC:
		p.cancelled = true
		return p, func() tea.Msg { return ResumeCancelledMsg{} }
	case tea.KeyCtrlA:
		p.ToggleAllWorkspaces()
		return p, nil
	case tea.KeyUp:
		p.move(-1)
		return p, nil
	case tea.KeyDown:
		p.move(1)
		return p, nil
	case tea.KeyPgUp:
		p.page(-1)
		return p, nil
	case tea.KeyPgDown:
		p.page(1)
		return p, nil
	case tea.KeyHome:
		p.idx = 0
		return p, nil
	case tea.KeyEnd:
		if len(p.items) > 0 {
			p.idx = len(p.items) - 1
		}
		return p, nil
	case tea.KeyEnter:
		if len(p.items) == 0 {
			return p, nil
		}
		p.clampIndex()
		sel := p.items[p.idx]
		p.picked = sel
		p.hasPicked = true
		return p, func() tea.Msg { return ResumePickedMsg{Session: sel} }
	case tea.KeyBackspace, tea.KeyDelete:
		if r := []rune(p.filter); len(r) > 0 {
			p.filter = string(r[:len(r)-1])
			p.searchFocused = true
			p.idx = 0
			p.reload()
		}
		return p, nil
	case tea.KeyRunes:
		if len(msg.Runes) == 1 {
			switch msg.Runes[0] {
			case 'q':
				p.cancelled = true
				return p, func() tea.Msg { return ResumeCancelledMsg{} }
			case 'a', 'A':
				p.ToggleAllWorkspaces()
				return p, nil
			case '/':
				p.searchFocused = true
				return p, nil
			case 'k':
				p.move(-1)
				return p, nil
			case 'j':
				p.move(1)
				return p, nil
			}
		}
	}
	return p, nil
}

func (p ResumePicker) handleSearchKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyCtrlC:
		p.cancelled = true
		return p, func() tea.Msg { return ResumeCancelledMsg{} }
	case tea.KeyEsc:
		if p.filter != "" {
			p.filter = ""
			p.idx = 0
			p.reload()
		}
		p.searchFocused = false
		return p, nil
	case tea.KeyCtrlA, tea.KeyTab:
		p.ToggleAllWorkspaces()
		return p, nil
	case tea.KeyCtrlU:
		p.filter = ""
		p.idx = 0
		p.reload()
		return p, nil
	case tea.KeyUp:
		p.move(-1)
		return p, nil
	case tea.KeyDown:
		p.move(1)
		return p, nil
	case tea.KeyPgUp:
		p.page(-1)
		return p, nil
	case tea.KeyPgDown:
		p.page(1)
		return p, nil
	case tea.KeyEnter:
		if len(p.items) == 0 {
			return p, nil
		}
		p.clampIndex()
		sel := p.items[p.idx]
		p.picked = sel
		p.hasPicked = true
		return p, func() tea.Msg { return ResumePickedMsg{Session: sel} }
	case tea.KeyBackspace, tea.KeyDelete:
		if r := []rune(p.filter); len(r) > 0 {
			p.filter = string(r[:len(r)-1])
			p.idx = 0
			p.reload()
		}
		return p, nil
	case tea.KeySpace:
		p.filter += " "
		p.idx = 0
		p.reload()
		return p, nil
	case tea.KeyRunes:
		cleaned := sanitizePickerText(string(msg.Runes))
		if cleaned != "" {
			p.filter += cleaned
			p.idx = 0
			p.reload()
		}
		return p, nil
	}
	return p, nil
}

func (p *ResumePicker) move(delta int) {
	n := len(p.items)
	if n == 0 {
		p.idx = 0
		return
	}
	p.idx = (p.idx + delta + n) % n
}

func (p *ResumePicker) page(dir int) {
	n := len(p.items)
	if n == 0 {
		p.idx = 0
		return
	}
	step := p.viewportRows()
	if step < 1 {
		step = 1
	}
	p.idx += dir * step
	if p.idx < 0 {
		p.idx = 0
	}
	if p.idx >= n {
		p.idx = n - 1
	}
}

func (p *ResumePicker) clampIndex() {
	if len(p.items) == 0 {
		p.idx = 0
		return
	}
	if p.idx < 0 {
		p.idx = 0
	}
	if p.idx >= len(p.items) {
		p.idx = len(p.items) - 1
	}
}

func (p *ResumePicker) reload() {
	p.loadErr = ""
	var raw []SessionSummary
	if p.mgr != nil {
		list, err := p.mgr.List(!p.allWorkspaces, strings.TrimSpace(p.filter))
		if err != nil {
			p.loadErr = sanitizePickerText(err.Error())
			p.items = nil
			p.idx = 0
			return
		}
		raw = list
		// Omit a freshly opened empty (0-turn) current session from the resume
		// picker so the user's real previous session sits at row 0 ready to resume.
		if curID := p.mgr.CurrentID(); curID != "" {
			filtered := make([]SessionSummary, 0, len(raw))
			for _, s := range raw {
				if s.ID == curID && s.Turns == 0 {
					continue
				}
				filtered = append(filtered, s)
			}
			raw = filtered
		}
	} else {
		raw = p.filterLocal(p.allSessions)
	}
	p.items = p.orderCurrentFirst(raw)
	p.clampIndex()
}

// canonicalPickerDir resolves symlinks (falling back to filepath.Clean) so
// workspace comparisons match across macOS /tmp -> /private/tmp or symlinked repos.
func canonicalPickerDir(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return ""
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		return filepath.Clean(real)
	}
	return filepath.Clean(dir)
}

func (p ResumePicker) filterLocal(src []SessionSummary) []SessionSummary {
	words := strings.Fields(strings.ToLower(p.filter))
	cwdClean := canonicalPickerDir(p.cwd)
	out := make([]SessionSummary, 0, len(src))
	for _, s := range src {
		if s.Archived {
			continue
		}
		if !p.allWorkspaces && cwdClean != "" && canonicalPickerDir(s.WorkDir) != cwdClean {
			continue
		}
		if len(words) > 0 {
			hay := strings.ToLower(strings.Join([]string{s.ID, s.Title, s.Branch, s.WorkDir, s.Outcome}, " "))
			ok := true
			for _, w := range words {
				if !strings.Contains(hay, w) {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
		}
		out = append(out, s)
	}
	return out
}

// orderCurrentFirst sorts sessions from the current workspace first when
// allWorkspaces is active, then newest UpdatedAt first within each group (SESS-9).
func (p ResumePicker) orderCurrentFirst(src []SessionSummary) []SessionSummary {
	out := make([]SessionSummary, len(src))
	copy(out, src)
	cwdClean := canonicalPickerDir(p.cwd)
	sort.SliceStable(out, func(i, j int) bool {
		if cwdClean != "" {
			inI := out[i].WorkDir != "" && canonicalPickerDir(out[i].WorkDir) == cwdClean
			inJ := out[j].WorkDir != "" && canonicalPickerDir(out[j].WorkDir) == cwdClean
			if inI != inJ {
				return inI
			}
		}
		if !out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return out[i].UpdatedAt.After(out[j].UpdatedAt)
		}
		return out[i].ID > out[j].ID
	})
	return out
}

func (p ResumePicker) panelWidth() int {
	if p.w < 40 {
		return 80
	}
	return p.w
}

func (p ResumePicker) viewportRows() int {
	h := p.h
	if h <= 0 {
		h = 24
	}
	// Panel chrome uses: top border (1) + search bar (1) + divider/header (1) + bottom border (1) = 4 lines.
	rows := h - 4
	if rows < 3 {
		rows = 3
	}
	if rows > 16 {
		rows = 16
	}
	return rows
}

// View implements tea.Model, rendering a bordered WCAG-AA light/dark & NO_COLOR
// safe session picker whose lines fit strictly within the terminal width.
func (p ResumePicker) View() string {
	w := p.panelWidth()
	inner := w - 4
	scopeLabel := "this workspace"
	if p.allWorkspaces {
		scopeLabel = "all workspaces"
	}

	var rows []string
	// Search & scope bar (row 0).
	if p.searchFocused {
		cursor := "▌"
		if p.ascii {
			cursor = "_"
		}
		rows = append(rows, p.st.Accent.Render("search: ")+p.st.Strong.Render(sanitizePickerText(p.filter)+cursor)+p.st.Dim.Render("  ["+scopeLabel+"]"))
	} else if p.filter != "" {
		rows = append(rows, p.st.Dim.Render("filter: ")+p.st.Text.Render(sanitizePickerText(p.filter))+p.st.Dim.Render("  ["+scopeLabel+"]"))
	} else {
		rows = append(rows, p.st.Dim.Render("scope: ")+p.st.Text.Render(scopeLabel)+p.st.Dim.Render("  (/ search · a toggle scope)"))
	}

	if p.loadErr != "" {
		rows = append(rows, p.st.Text.Render("error: "+p.loadErr))
		return renderPanelBox(w, p.st, "resume session", scopeLabel, "a scope · esc cancel", rows)
	}

	if len(p.items) == 0 {
		empty := "no sessions in this workspace — press a for all workspaces"
		if p.allWorkspaces {
			empty = "no matching sessions"
		}
		if p.filter != "" {
			empty = "no sessions match filter — press esc to clear"
		}
		rows = append(rows, p.st.Dim.Render(empty))
		return renderPanelBox(w, p.st, "resume session", scopeLabel, "/ search · a scope · esc cancel", rows)
	}

	// Column header for accessibility & clarity (TUI-18).
	rows = append(rows, p.st.Dim.Render(p.formatHeader(inner)))

	p.clampIndex()
	win := p.viewportRows() - 1 // reserve 1 row for column header
	if win < 1 {
		win = 1
	}
	start := 0
	if p.idx >= win {
		start = p.idx - win + 1
	}
	end := start + win
	if end > len(p.items) {
		end = len(p.items)
	}
	now := p.now()
	for i := start; i < end; i++ {
		rows = append(rows, p.formatRow(p.items[i], i == p.idx, inner, now))
	}

	bottom := "↑↓ move · / search · a all · enter resume · esc cancel"
	if p.searchFocused {
		bottom = "type to filter · ↑↓ move · ctrl+a scope · enter resume · esc back"
	} else if w < 90 {
		bottom = "↑↓ · / search · a all · enter · esc"
	}
	if len(p.items) > win {
		bottom = fmt.Sprintf("%d/%d · ", p.idx+1, len(p.items)) + bottom
	}
	return renderPanelBox(w, p.st, "resume session", scopeLabel, bottom, rows)
}

type pickerColumns struct {
	titleW  int
	wsW     int
	branchW int
	turnsW  int
	statusW int
	ageW    int
	wide    bool
	showWS  bool
}

func (p ResumePicker) columns(inner int) pickerColumns {
	wide := inner >= 100
	showWS := wide && p.allWorkspaces
	c := pickerColumns{
		wide:    wide,
		showWS:  showWS,
		statusW: 10, // fits "[ok] done" and "[x] error" without truncation
		ageW:    8,  // fits "just now", "12h ago"
	}
	var metaW int
	if showWS {
		c.wsW = 15
		c.branchW = 18
		c.turnsW = 8
		// 2-space gaps between columns: title | ws | branch | turns | status | age
		metaW = 2 + c.wsW + 2 + c.branchW + 2 + c.turnsW + 2 + c.statusW + 2 + c.ageW
	} else if wide {
		c.branchW = 22
		c.turnsW = 8
		metaW = 2 + c.branchW + 2 + c.turnsW + 2 + c.statusW + 2 + c.ageW
	} else {
		c.branchW = 11
		c.turnsW = 4
		// Compact single/double gaps for 80-col terminals.
		metaW = 2 + c.branchW + 1 + c.turnsW + 1 + c.statusW + 1 + c.ageW
	}
	c.titleW = inner - 2 - metaW
	if c.titleW < 10 {
		c.titleW = 10
	}
	return c
}

func (p ResumePicker) formatHeader(inner int) string {
	c := p.columns(inner)
	title := padPlain("SESSION", c.titleW)
	if c.showWS {
		return "  " + title +
			"  " + padPlain("WORKSPACE", c.wsW) +
			"  " + padPlain("BRANCH", c.branchW) +
			"  " + padPlain("TURNS", c.turnsW) +
			"  " + padPlain("STATUS", c.statusW) +
			"  " + padPlain("UPDATED", c.ageW)
	}
	if c.wide {
		return "  " + title +
			"  " + padPlain("BRANCH", c.branchW) +
			"  " + padPlain("TURNS", c.turnsW) +
			"  " + padPlain("STATUS", c.statusW) +
			"  " + padPlain("UPDATED", c.ageW)
	}
	return "  " + title +
		"  " + padPlain("BRANCH", c.branchW) +
		" " + padPlain("TURN", c.turnsW) +
		" " + padPlain("STATUS", c.statusW) +
		" " + padPlain("UPDATED", c.ageW)
}

func (p ResumePicker) formatRow(s SessionSummary, selected bool, inner int, now time.Time) string {
	c := p.columns(inner)
	cursor := "  "
	if selected {
		if p.ascii {
			cursor = "> "
		} else {
			cursor = "❯ "
		}
	}

	title := sanitizePickerText(s.Title)
	if title == "" {
		title = sanitizePickerText(s.ID)
	}
	branch := sanitizePickerText(s.Branch)
	if branch == "" {
		branch = "-"
	}
	turns := fmt.Sprintf("%dt", s.Turns)
	if c.wide {
		if s.Turns == 1 {
			turns = "1 turn"
		} else {
			turns = fmt.Sprintf("%d turns", s.Turns)
		}
	}
	status := formatOutcomeCell(s.Outcome, p.ascii)
	age := formatRelativeTime(now, s.UpdatedAt)

	titleCell := padPlain(truncatePlain(title, c.titleW), c.titleW)
	branchCell := padPlain(truncatePlain(branch, c.branchW), c.branchW)
	turnsCell := padPlain(truncatePlain(turns, c.turnsW), c.turnsW)
	statusCell := padPlain(truncatePlain(status, c.statusW), c.statusW)
	ageCell := padPlain(truncatePlain(age, c.ageW), c.ageW)

	var meta string
	if c.showWS {
		wsCell := padPlain(truncatePlain(sanitizePickerText(shortWorkspace(s.WorkDir)), c.wsW), c.wsW)
		meta = "  " + wsCell + "  " + branchCell + "  " + turnsCell + "  " + statusCell + "  " + ageCell
	} else if c.wide {
		meta = "  " + branchCell + "  " + turnsCell + "  " + statusCell + "  " + ageCell
	} else {
		meta = "  " + branchCell + " " + turnsCell + " " + statusCell + " " + ageCell
	}

	if selected {
		return p.st.Accent.Render(cursor) + p.st.Strong.Render(titleCell) + p.st.Text.Render(meta)
	}
	return cursor + p.st.Text.Render(titleCell) + p.st.Dim.Render(meta)
}

func formatOutcomeCell(outcome string, ascii bool) string {
	o := strings.ToLower(strings.TrimSpace(sanitizePickerText(outcome)))
	switch o {
	case "done":
		return G("ok", ascii) + " done"
	case "done_unverified":
		return G("ok", ascii) + " unv"
	case "error", "failed", "stalled":
		return G("fail", ascii) + " " + o
	case "interrupted", "cancelled", "canceled":
		return G("inactive", ascii) + " stop"
	case "":
		return G("inactive", ascii) + " open"
	default:
		return G("active", ascii) + " " + o
	}
}

func shortWorkspace(dir string) string {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return "-"
	}
	base := filepath.Base(dir)
	if base == "" || base == "." || base == "/" {
		return dir
	}
	return base
}

func formatRelativeTime(now, t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	d := now.Sub(t)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	default:
		return t.UTC().Format("Jan 2")
	}
}

// ForkTurnPicker is an interactive, keyboard-only turn picker for `/fork --pick`
// letting the user choose any earlier turn to branch from (SESS-10, TUI-18).
type ForkTurnPicker struct {
	caps  theme.Caps
	mode  theme.Mode
	st    theme.Styles
	w, h  int
	ascii bool
	now   func() time.Time

	allTurns      []ForkTurnItem
	items         []ForkTurnItem
	idx           int
	searchFocused bool
	filter        string

	picked    ForkTurnItem
	hasPicked bool
	cancelled bool
}

// NewForkTurnPicker builds a ForkTurnPicker for turns (typically ordered oldest
// to newest turn 1..N, defaulting cursor to the latest turn).
func NewForkTurnPicker(turns []ForkTurnItem, opts ...ResumePickerOption) ForkTurnPicker {
	cfg := resolvePickerConfig(opts)
	p := ForkTurnPicker{
		caps:     cfg.caps,
		mode:     cfg.mode,
		st:       theme.NewStylesForMode(cfg.caps, cfg.mode),
		w:        cfg.width,
		h:        cfg.height,
		ascii:    cfg.ascii,
		now:      cfg.now,
		allTurns: append([]ForkTurnItem(nil), turns...),
	}
	p.applyFilter()
	if len(p.items) > 0 {
		p.idx = len(p.items) - 1
	}
	return p
}

// Init implements tea.Model.
func (p ForkTurnPicker) Init() tea.Cmd { return nil }

// Selected returns the chosen turn, if any.
func (p ForkTurnPicker) Selected() (ForkTurnItem, bool) { return p.picked, p.hasPicked }

// Cancelled reports whether the picker was dismissed.
func (p ForkTurnPicker) Cancelled() bool { return p.cancelled }

// Done reports whether the picker finished via selection or cancellation.
func (p ForkTurnPicker) Done() bool { return p.hasPicked || p.cancelled }

// Items returns the currently visible filtered turns.
func (p ForkTurnPicker) Items() []ForkTurnItem {
	out := make([]ForkTurnItem, len(p.items))
	copy(out, p.items)
	return out
}

// Update implements tea.Model.
func (p ForkTurnPicker) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		if m.Width > 0 {
			p.w = m.Width
		}
		if m.Height > 0 {
			p.h = m.Height
		}
		return p, nil
	case tea.KeyMsg:
		return p.handleKey(m)
	}
	return p, nil
}

func (p ForkTurnPicker) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if p.searchFocused {
		switch msg.Type {
		case tea.KeyCtrlC:
			p.cancelled = true
			return p, func() tea.Msg { return ForkTurnCancelledMsg{} }
		case tea.KeyEsc:
			if p.filter != "" {
				p.filter = ""
				p.applyFilter()
			}
			p.searchFocused = false
			return p, nil
		case tea.KeyCtrlU:
			p.filter = ""
			p.applyFilter()
			return p, nil
		case tea.KeyUp:
			p.move(-1)
			return p, nil
		case tea.KeyDown:
			p.move(1)
			return p, nil
		case tea.KeyEnter:
			return p.selectCurrent()
		case tea.KeyBackspace, tea.KeyDelete:
			if r := []rune(p.filter); len(r) > 0 {
				p.filter = string(r[:len(r)-1])
				p.applyFilter()
			}
			return p, nil
		case tea.KeySpace:
			p.filter += " "
			p.applyFilter()
			return p, nil
		case tea.KeyRunes:
			if c := sanitizePickerText(string(msg.Runes)); c != "" {
				p.filter += c
				p.applyFilter()
			}
			return p, nil
		}
		return p, nil
	}

	switch msg.Type {
	case tea.KeyEsc, tea.KeyCtrlC:
		p.cancelled = true
		return p, func() tea.Msg { return ForkTurnCancelledMsg{} }
	case tea.KeyUp:
		p.move(-1)
		return p, nil
	case tea.KeyDown:
		p.move(1)
		return p, nil
	case tea.KeyHome:
		p.idx = 0
		return p, nil
	case tea.KeyEnd:
		if len(p.items) > 0 {
			p.idx = len(p.items) - 1
		}
		return p, nil
	case tea.KeyEnter:
		return p.selectCurrent()
	case tea.KeyRunes:
		if len(msg.Runes) == 1 {
			switch msg.Runes[0] {
			case 'q':
				p.cancelled = true
				return p, func() tea.Msg { return ForkTurnCancelledMsg{} }
			case '/':
				p.searchFocused = true
				return p, nil
			case 'k':
				p.move(-1)
				return p, nil
			case 'j':
				p.move(1)
				return p, nil
			}
		}
	}
	return p, nil
}

func (p ForkTurnPicker) selectCurrent() (tea.Model, tea.Cmd) {
	if len(p.items) == 0 {
		return p, nil
	}
	if p.idx < 0 || p.idx >= len(p.items) {
		p.idx = 0
	}
	sel := p.items[p.idx]
	p.picked = sel
	p.hasPicked = true
	return p, func() tea.Msg { return ForkTurnPickedMsg{Turn: sel} }
}

func (p *ForkTurnPicker) move(delta int) {
	n := len(p.items)
	if n == 0 {
		p.idx = 0
		return
	}
	p.idx = (p.idx + delta + n) % n
}

func (p *ForkTurnPicker) applyFilter() {
	words := strings.Fields(strings.ToLower(p.filter))
	if len(words) == 0 {
		p.items = append([]ForkTurnItem(nil), p.allTurns...)
	} else {
		var out []ForkTurnItem
		for _, it := range p.allTurns {
			hay := strings.ToLower(fmt.Sprintf("turn %d #%d %s %s", it.Turn, it.Turn, it.Prompt, it.Outcome))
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
		p.items = out
	}
	if p.idx >= len(p.items) {
		p.idx = max0(len(p.items) - 1)
	}
}

// View implements tea.Model for ForkTurnPicker.
func (p ForkTurnPicker) View() string {
	w := p.w
	if w < 40 {
		w = 80
	}
	inner := w - 4
	h := p.h
	if h <= 0 {
		h = 24
	}
	win := h - 4
	if win < 3 {
		win = 3
	}
	if win > 14 {
		win = 14
	}

	var rows []string
	if p.searchFocused {
		cursor := "▌"
		if p.ascii {
			cursor = "_"
		}
		rows = append(rows, p.st.Accent.Render("search turn: ")+p.st.Strong.Render(sanitizePickerText(p.filter)+cursor))
	} else if p.filter != "" {
		rows = append(rows, p.st.Dim.Render("filter: ")+p.st.Text.Render(sanitizePickerText(p.filter)))
	} else {
		rows = append(rows, p.st.Dim.Render("choose a turn to branch from (/ search · enter fork)"))
	}

	if len(p.items) == 0 {
		rows = append(rows, p.st.Dim.Render("no turns available to fork"))
		return renderPanelBox(w, p.st, "fork at turn", fmt.Sprintf("%d turns", len(p.allTurns)), "esc cancel", rows)
	}

	if p.idx < 0 || p.idx >= len(p.items) {
		p.idx = 0
	}
	start := 0
	if p.idx >= win {
		start = p.idx - win + 1
	}
	end := start + win
	if end > len(p.items) {
		end = len(p.items)
	}
	now := p.now()
	for i := start; i < end; i++ {
		it := p.items[i]
		cursor := "  "
		if i == p.idx {
			if p.ascii {
				cursor = "> "
			} else {
				cursor = "❯ "
			}
		}
		label := fmt.Sprintf("#%-3d ", it.Turn)
		tools := ""
		if it.ToolCalls > 0 {
			tools = fmt.Sprintf("%d tools", it.ToolCalls)
		}
		meta := fmt.Sprintf("  %-8s %-10s %-8s", tools, truncatePlain(formatOutcomeCell(it.Outcome, p.ascii), 10), truncatePlain(formatRelativeTime(now, it.Time), 8))
		promptMax := inner - 2 - lipgloss.Width(label) - lipgloss.Width(meta)
		if promptMax < 12 {
			promptMax = 12
		}
		prompt := sanitizePickerText(it.Prompt)
		if prompt == "" {
			prompt = "(empty prompt)"
		}
		promptCell := padPlain(truncatePlain(prompt, promptMax), promptMax)
		if i == p.idx {
			rows = append(rows, p.st.Accent.Render(cursor)+p.st.Strong.Render(label+promptCell)+p.st.Text.Render(meta))
		} else {
			rows = append(rows, cursor+p.st.Accent.Render(label)+p.st.Text.Render(promptCell)+p.st.Dim.Render(meta))
		}
	}

	bottom := "↑↓ move · / search · enter fork · esc cancel"
	if w < 90 {
		bottom = "↑↓ · / search · enter · esc"
	}
	if len(p.items) > win {
		bottom = fmt.Sprintf("%d/%d · ", p.idx+1, len(p.items)) + bottom
	}
	return renderPanelBox(w, p.st, "fork at turn", fmt.Sprintf("%d turns", len(p.allTurns)), bottom, rows)
}

// renderPanelBox draws a full-width rounded panel matching Gravity's chrome.go
// layout while guaranteeing every line stays strictly <= w display cells.
func renderPanelBox(w int, st theme.Styles, title, right, bottom string, body []string) string {
	inner := w - 4
	border := st.Accent
	t := ""
	if title != "" {
		t = " " + sanitizePickerText(title) + " "
	}
	r := ""
	if right != "" {
		r = " " + sanitizePickerText(right) + " "
	}
	b := ""
	if bottom != "" {
		b = " " + sanitizePickerText(bottom) + " "
	}
	if lipgloss.Width(t) > w-6 {
		t = " " + truncatePlain(sanitizePickerText(title), max0(w-8)) + " "
	}
	topFill := w - 3 - lipgloss.Width(t) - lipgloss.Width(r) - 1
	if topFill < 1 {
		r = ""
		topFill = w - 3 - lipgloss.Width(t) - 1
	}
	out := make([]string, 0, len(body)+2)
	out = append(out, border.Render("╭─")+st.Accent.Render(t)+border.Render(strings.Repeat("─", max0(topFill)))+
		st.Dim.Render(r)+border.Render("─╮"))
	for _, line := range body {
		if lipgloss.Width(line) > inner {
			line = ansi.Truncate(line, inner, "…")
		}
		out = append(out, border.Render("│ ")+line+strings.Repeat(" ", max0(inner-lipgloss.Width(line)))+border.Render(" │"))
	}
	if lipgloss.Width(b) > w-4 {
		b = " " + truncatePlain(sanitizePickerText(bottom), max0(w-6)) + " "
	}
	botFill := w - 2 - lipgloss.Width(b) - 1
	out = append(out, border.Render("╰"+strings.Repeat("─", max0(botFill)))+st.Dim.Render(b)+border.Render("─╯"))
	return strings.Join(out, "\n")
}

func truncatePlain(s string, maxCells int) string {
	if maxCells <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= maxCells {
		return s
	}
	if maxCells == 1 {
		return "…"
	}
	return ansi.Truncate(s, maxCells, "…")
}

func padPlain(s string, width int) string {
	w := lipgloss.Width(s)
	if w >= width {
		return s
	}
	return s + strings.Repeat(" ", width-w)
}
