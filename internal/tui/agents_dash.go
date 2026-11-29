package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/fledgeling-co/gravity/internal/theme"
)

// Interactive `gty agents` / `←` Active vs Settled Inbox Dashboard with Snooze,
// unified `/` / `Ctrl+K` session/branch/command palette, and Nested Subagent
// Live Thread Inspector (PRD v2 TUI-31, TUI-12, TUI-17, TUI-18, SEC-3).

// SubagentStep is one recorded tool call or output entry inside a subagent
// audit transcript (`t3code#538`, `codex#28058`).
type SubagentStep struct {
	Seq     int
	Time    time.Time
	Tool    string
	Summary string
	Output  string
	IsError bool
}

// SubagentThread represents one nested subagent run attached to a session.
type SubagentThread struct {
	ID        string
	Kind      string // "explore", "review", "worker"
	Prompt    string
	Status    string // "running", "done", "failed", "stopped"
	StartedAt time.Time
	UpdatedAt time.Time
	Steps     []SubagentStep
	Output    string
}

// AgentSessionItem describes one session card in the Active/Settled dashboard,
// covering both opt-in `--bg` detached sessions and persisted sessions.
type AgentSessionItem struct {
	ID            string
	Title         string
	WorkDir       string
	Branch        string
	Status        string // "running", "idle", "needs_approval", "scheduled", "completed", "failed", "stopped", "open"
	Detached      bool
	PID           int
	StartedAt     time.Time
	UpdatedAt     time.Time
	LastLine      string
	NeedsApproval bool
	Unread        bool
	Settled       bool
	SnoozedUntil  time.Time
	Subagents     []SubagentThread
}

// AgentsDashStore backs persistence and live inspection for AgentsDash.
// Implementations live in cmd/gty so internal/tui stays decoupled from daemon
// and session filesystem layers.
type AgentsDashStore interface {
	List(ctx context.Context) ([]AgentSessionItem, error)
	SetSettled(ctx context.Context, id string, settled bool) error
	SetSnoozed(ctx context.Context, id string, until time.Time) error
	Stop(ctx context.Context, id string) error
	SubagentThreads(ctx context.Context, id string) ([]SubagentThread, error)
}

// SnoozePreset names one of the standard Inbox Dashboard snooze horizons.
type SnoozePreset int

const (
	Snooze1Hour SnoozePreset = iota
	SnoozeTomorrow9AM
	SnoozeNextMonday
	SnoozeClear
)

// ComputeSnoozeTime resolves preset relative to now in now's location.
func ComputeSnoozeTime(now time.Time, preset SnoozePreset) time.Time {
	switch preset {
	case Snooze1Hour:
		return now.Add(time.Hour)
	case SnoozeTomorrow9AM:
		y, m, d := now.Date()
		return time.Date(y, m, d+1, 9, 0, 0, 0, now.Location())
	case SnoozeNextMonday:
		y, m, d := now.Date()
		daysUntilMon := (int(time.Monday) - int(now.Weekday()) + 7) % 7
		if daysUntilMon == 0 {
			daysUntilMon = 7
		}
		return time.Date(y, m, d+daysUntilMon, 9, 0, 0, 0, now.Location())
	default:
		return time.Time{}
	}
}

// AgentsDashOpenMsg is emitted when the user presses Enter on a session card to
// open or attach to it.
type AgentsDashOpenMsg struct {
	Item AgentSessionItem
}

// AgentsDashStoppedMsg is emitted after `x` attempts to stop a detached session.
type AgentsDashStoppedMsg struct {
	ID  string
	Err error
}

// AgentsDashClosedMsg is emitted when the user closes the dashboard with Esc/q.
type AgentsDashClosedMsg struct{}

// AgentsDashOption configures an AgentsDash Bubble Tea model.
type AgentsDashOption func(*agentsDashConfig)

type agentsDashConfig struct {
	caps    theme.Caps
	mode    theme.Mode
	hasCaps bool
	width   int
	height  int
	ascii   bool
	now     func() time.Time
	items   []AgentSessionItem
	hasInit bool
	bgMgr   BgSessionManager
}

// WithDashTheme configures terminal color capabilities and light/dark mode.
func WithDashTheme(caps theme.Caps, mode theme.Mode) AgentsDashOption {
	return func(c *agentsDashConfig) {
		c.caps = caps
		c.mode = mode
		c.hasCaps = true
	}
}

// WithDashSize configures initial viewport dimensions in terminal cells.
func WithDashSize(width, height int) AgentsDashOption {
	return func(c *agentsDashConfig) {
		c.width = width
		c.height = height
	}
}

// WithDashASCII enables ASCII-only borders and indicators (TUI-12).
func WithDashASCII(ascii bool) AgentsDashOption {
	return func(c *agentsDashConfig) {
		c.ascii = ascii
	}
}

// WithDashNow overrides the clock for deterministic timestamps and snooze math.
func WithDashNow(now func() time.Time) AgentsDashOption {
	return func(c *agentsDashConfig) {
		c.now = now
	}
}

// WithDashItems seeds the dashboard with explicit items instead of calling store.List.
func WithDashItems(items []AgentSessionItem) AgentsDashOption {
	return func(c *agentsDashConfig) {
		c.items = append([]AgentSessionItem(nil), items...)
		c.hasInit = true
	}
}

// WithDashBgManager connects the frozen BgSessionManager contract for listing
// and stopping detached sessions when no richer AgentsDashStore is provided.
func WithDashBgManager(mgr BgSessionManager) AgentsDashOption {
	return func(c *agentsDashConfig) {
		c.bgMgr = mgr
	}
}

type dashMode int

const (
	dashModeList dashMode = iota
	dashModeFilter
	dashModeSnooze
	dashModeThreads
)

type dashRowKind int

const (
	dashRowActive dashRowKind = iota
	dashRowSettledHeader
	dashRowSettled
	dashRowCommand
)

type dashCommand struct {
	Name string
	Desc string
}

var dashCommands = []dashCommand{
	{Name: ":settle", Desc: "toggle settle/unsettle on selected session"},
	{Name: ":snooze 1h", Desc: "snooze selected session for 1 hour"},
	{Name: ":snooze tomorrow", Desc: "snooze selected session until tomorrow 9:00 AM"},
	{Name: ":snooze monday", Desc: "snooze selected session until next Monday 9:00 AM"},
	{Name: ":clear-snooze", Desc: "clear snooze on selected session"},
	{Name: ":threads", Desc: "open nested subagent live thread inspector"},
	{Name: ":stop", Desc: "stop selected detached background session"},
	{Name: ":settled", Desc: "toggle Settled section expand/collapse"},
	{Name: ":refresh", Desc: "reload sessions from disk and daemon sockets"},
	{Name: ":close", Desc: "close agents dashboard"},
}

type dashRow struct {
	kind dashRowKind
	item AgentSessionItem
	cmd  dashCommand
}

type dashStyles struct {
	base   theme.Styles
	ok     lipgloss.Style
	warn   lipgloss.Style
	danger lipgloss.Style
	badge  lipgloss.Style
}

func newDashStyles(caps theme.Caps, mode theme.Mode) dashStyles {
	base := theme.NewStylesForMode(caps, mode)
	if caps.NoColor {
		plain := lipgloss.NewStyle()
		return dashStyles{
			base:   base,
			ok:     plain,
			warn:   plain,
			danger: plain,
			badge:  plain,
		}
	}
	if theme.ResolveMode(mode) == theme.ModeLight {
		return dashStyles{
			base:   base,
			ok:     lipgloss.NewStyle().Foreground(theme.LightOK.Lip()).Bold(true),
			warn:   lipgloss.NewStyle().Foreground(theme.LightWarn.Lip()).Bold(true),
			danger: lipgloss.NewStyle().Foreground(theme.LightDanger.Lip()).Bold(true),
			badge:  lipgloss.NewStyle().Foreground(theme.LightAccent.Lip()).Bold(true),
		}
	}
	return dashStyles{
		base:   base,
		ok:     lipgloss.NewStyle().Foreground(theme.OK.Lip()).Bold(true),
		warn:   lipgloss.NewStyle().Foreground(theme.Warn.Lip()).Bold(true),
		danger: lipgloss.NewStyle().Foreground(theme.Danger.Lip()).Bold(true),
		badge:  lipgloss.NewStyle().Foreground(theme.Accent.Lip()).Bold(true),
	}
}

// AgentsDash is Gravity's interactive Active/Settled multi-session inbox and
// nested subagent inspector (`gty agents` / `←`, TUI-31).
//
// Keys (all keyboard-only, TUI-18):
//   - ↑/↓ or k/j, PgUp/PgDn, Home/End: move selection
//   - Enter: open/attach selected session (or expand/collapse Settled header)
//   - Tab: toggle Settled section expand/collapse
//   - s: settle / unsettle selected session
//   - z: snooze picker (1h / tomorrow 9am / next Monday / clear)
//   - / or Ctrl+K: unified filter & command palette across titles, branches, commands
//   - x: stop selected detached `--bg` session
//   - t: open nested subagent live thread inspector
//   - r: refresh
//   - Esc / q / Ctrl+C: close dashboard
type AgentsDash struct {
	store AgentsDashStore
	bgMgr BgSessionManager
	caps  theme.Caps
	mode  theme.Mode
	ds    dashStyles
	w, h  int
	ascii bool
	now   func() time.Time

	allItems       []AgentSessionItem
	explicitActive map[string]bool
	rows           []dashRow
	activeCount    int
	settledCount   int

	idx             int
	lastSelectedID  string
	settledExpanded bool
	viewMode        dashMode
	filter          string
	statusNote      string
	errNote         string

	snoozeIdx    int
	snoozeTarget string

	threadParent AgentSessionItem
	threads      []SubagentThread
	threadIdx    int
	threadScroll int

	opened  AgentSessionItem
	hasOpen bool
	closed  bool
}

// NewAgentsDash creates an AgentsDash ready for tea.NewProgram or embedding in
// the root TUI model.
func NewAgentsDash(store AgentsDashStore, opts ...AgentsDashOption) AgentsDash {
	cfg := agentsDashConfig{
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

	d := AgentsDash{
		store:          store,
		bgMgr:          cfg.bgMgr,
		caps:           cfg.caps,
		mode:           cfg.mode,
		ds:             newDashStyles(cfg.caps, cfg.mode),
		w:              cfg.width,
		h:              cfg.height,
		ascii:          cfg.ascii,
		now:            cfg.now,
		explicitActive: map[string]bool{},
	}
	if cfg.hasInit {
		d.allItems = append([]AgentSessionItem(nil), cfg.items...)
		d.rebuildRows()
	} else {
		d.reload()
	}
	return d
}

// Init implements tea.Model.
func (d AgentsDash) Init() tea.Cmd { return nil }

// Opened reports whether the user selected a session to open/attach.
func (d AgentsDash) Opened() (AgentSessionItem, bool) { return d.opened, d.hasOpen }

// Closed reports whether the user dismissed the dashboard.
func (d AgentsDash) Closed() bool { return d.closed }

// Selected returns the currently highlighted session item, if any.
func (d AgentsDash) Selected() (AgentSessionItem, bool) {
	if d.idx < 0 || d.idx >= len(d.rows) {
		return AgentSessionItem{}, false
	}
	r := d.rows[d.idx]
	if r.kind == dashRowActive || r.kind == dashRowSettled {
		return r.item, true
	}
	return AgentSessionItem{}, false
}

// ActiveCount returns the number of items currently partitioned into Active.
func (d AgentsDash) ActiveCount() int { return d.activeCount }

// SettledCount returns the number of items currently partitioned into Settled.
func (d AgentsDash) SettledCount() int { return d.settledCount }

// InThreadInspector reports whether the nested subagent inspector is currently open.
func (d AgentsDash) InThreadInspector() bool { return d.viewMode == dashModeThreads }

// InSnoozePicker reports whether the snooze picker is currently open.
func (d AgentsDash) InSnoozePicker() bool { return d.viewMode == dashModeSnooze }

// InFilterMode reports whether unified `/` / `Ctrl+K` filtering is active.
func (d AgentsDash) InFilterMode() bool { return d.viewMode == dashModeFilter }

// Items returns a copy of all items currently loaded in the dashboard.
func (d AgentsDash) Items() []AgentSessionItem {
	out := make([]AgentSessionItem, len(d.allItems))
	copy(out, d.allItems)
	return out
}

// agentsDashTimeout bounds every AgentsDashStore and BgSessionManager RPC so
// a hung daemon socket can never stall the dashboard indefinitely (b6-008).
const agentsDashTimeout = 5 * time.Second

type agentsDashLoadedMsg struct {
	items []AgentSessionItem
	err   error
	note  string
}

type agentsDashSettledMsg struct {
	id          string
	title       string
	nextSettled bool
	err         error
}

type agentsDashSnoozedMsg struct {
	id     string
	preset SnoozePreset
	until  time.Time
	err    error
}

type agentsDashStopDoneMsg struct {
	id    string
	title string
	err   error
}

type agentsDashThreadsLoadedMsg struct {
	parentID string
	threads  []SubagentThread
	err      error
	note     string
}

func loadDashItems(ctx context.Context, store AgentsDashStore, bgMgr BgSessionManager) ([]AgentSessionItem, error) {
	if store != nil {
		return store.List(ctx)
	}
	if bgMgr != nil {
		bgs, err := bgMgr.List(ctx)
		if err != nil {
			return nil, err
		}
		items := make([]AgentSessionItem, 0, len(bgs))
		for _, b := range bgs {
			items = append(items, AgentSessionItem{
				ID:        b.ID,
				Title:     b.Title,
				WorkDir:   b.WorkDir,
				Status:    b.Status,
				Detached:  true,
				PID:       b.PID,
				StartedAt: b.StartedAt,
				UpdatedAt: b.UpdatedAt,
				LastLine:  b.LastLine,
			})
		}
		return items, nil
	}
	return nil, nil
}

func (d *AgentsDash) reload() {
	d.errNote = ""
	if d.store == nil && d.bgMgr == nil {
		d.rebuildRows()
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), agentsDashTimeout)
	defer cancel()
	items, err := loadDashItems(ctx, d.store, d.bgMgr)
	if err != nil {
		d.errNote = sanitizePickerText(err.Error())
	} else {
		d.allItems = items
	}
	d.rebuildRows()
}

func (d *AgentsDash) reloadCmd(note string) tea.Cmd {
	store, bgMgr := d.store, d.bgMgr
	if store == nil && bgMgr == nil {
		d.errNote = ""
		d.statusNote = note
		d.rebuildRows()
		return nil
	}
	d.statusNote = "refreshing…"
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), agentsDashTimeout)
		defer cancel()
		items, err := loadDashItems(ctx, store, bgMgr)
		return agentsDashLoadedMsg{items: items, err: err, note: note}
	}
}

func (d *AgentsDash) isItemSettled(it AgentSessionItem, now time.Time) bool {
	if !it.SnoozedUntil.IsZero() && it.SnoozedUntil.After(now) {
		return true
	}
	if it.Settled {
		return true
	}
	if d.explicitActive[it.ID] {
		return false
	}
	if it.NeedsApproval || it.Unread {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(it.Status)) {
	case "completed", "done", "failed", "stopped":
		return true
	default:
		return false
	}
}

func (d *AgentsDash) rebuildRows() {
	var selectedID string
	if sel, ok := d.Selected(); ok {
		selectedID = sel.ID
	}

	now := d.now()
	query := strings.TrimSpace(d.filter)
	words := strings.Fields(strings.ToLower(query))

	var active, settled []AgentSessionItem
	for _, it := range d.allItems {
		if len(words) > 0 && !strings.HasPrefix(query, ":") {
			if !matchesDashFilter(it, words) {
				continue
			}
		}
		if d.isItemSettled(it, now) {
			settled = append(settled, it)
		} else {
			active = append(active, it)
		}
	}

	sort.SliceStable(active, func(i, j int) bool {
		if active[i].NeedsApproval != active[j].NeedsApproval {
			return active[i].NeedsApproval
		}
		ri := dashStatusRank(active[i].Status)
		rj := dashStatusRank(active[j].Status)
		if ri != rj {
			return ri < rj
		}
		if active[i].Unread != active[j].Unread {
			return active[i].Unread
		}
		if !active[i].UpdatedAt.Equal(active[j].UpdatedAt) {
			return active[i].UpdatedAt.After(active[j].UpdatedAt)
		}
		return active[i].ID > active[j].ID
	})
	sort.SliceStable(settled, func(i, j int) bool {
		if !settled[i].UpdatedAt.Equal(settled[j].UpdatedAt) {
			return settled[i].UpdatedAt.After(settled[j].UpdatedAt)
		}
		return settled[i].ID > settled[j].ID
	})

	d.activeCount = len(active)
	d.settledCount = len(settled)

	var rows []dashRow
	// Unified Ctrl+K / `/` palette: show matching commands when typing in filter mode.
	if d.viewMode == dashModeFilter && query != "" {
		cmdMatches := matchingDashCommands(query)
		if strings.HasPrefix(query, ":") {
			for _, c := range cmdMatches {
				rows = append(rows, dashRow{kind: dashRowCommand, cmd: c})
			}
			d.rows = rows
			d.clampIdx()
			return
		}
		for _, c := range cmdMatches {
			rows = append(rows, dashRow{kind: dashRowCommand, cmd: c})
		}
	}

	for _, it := range active {
		rows = append(rows, dashRow{kind: dashRowActive, item: it})
	}
	if len(settled) > 0 {
		rows = append(rows, dashRow{kind: dashRowSettledHeader})
		// Auto-expand settled matches when actively filtering so search finds everything.
		if d.settledExpanded || (query != "" && !strings.HasPrefix(query, ":")) {
			for _, it := range settled {
				rows = append(rows, dashRow{kind: dashRowSettled, item: it})
			}
		}
	}

	d.rows = rows
	if selectedID != "" {
		for i, r := range d.rows {
			if (r.kind == dashRowActive || r.kind == dashRowSettled) && r.item.ID == selectedID {
				d.idx = i
				return
			}
		}
	}
	d.clampIdx()
}

func (d *AgentsDash) clampIdx() {
	if len(d.rows) == 0 {
		d.idx = 0
		return
	}
	if d.idx < 0 {
		d.idx = 0
	}
	if d.idx >= len(d.rows) {
		d.idx = len(d.rows) - 1
	}
}

func dashStatusRank(st string) int {
	switch strings.ToLower(strings.TrimSpace(st)) {
	case "needs_approval":
		return 0
	case "running":
		return 1
	case "idle", "open":
		return 2
	case "scheduled":
		return 3
	default:
		return 4
	}
}

func matchesDashFilter(it AgentSessionItem, words []string) bool {
	hay := strings.ToLower(strings.Join([]string{
		it.ID,
		it.Title,
		it.Branch,
		it.WorkDir,
		filepath.Base(it.WorkDir),
		it.Status,
		it.LastLine,
	}, " "))
	for _, w := range words {
		if !strings.Contains(hay, w) {
			return false
		}
	}
	return true
}

func matchingDashCommands(query string) []dashCommand {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil
	}
	var out []dashCommand
	for _, c := range dashCommands {
		if strings.HasPrefix(q, ":") {
			if q == ":" || strings.Contains(strings.ToLower(c.Name), q) || strings.Contains(strings.ToLower(c.Desc), strings.TrimPrefix(q, ":")) {
				out = append(out, c)
			}
		} else {
			nameNoColon := strings.TrimPrefix(strings.ToLower(c.Name), ":")
			if strings.HasPrefix(nameNoColon, q) {
				out = append(out, c)
			}
		}
	}
	return out
}

// Update implements tea.Model.
func (d AgentsDash) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		if m.Width > 0 {
			d.w = m.Width
		}
		if m.Height > 0 {
			d.h = m.Height
		}
		return d, nil
	case agentsDashLoadedMsg:
		if m.err != nil {
			d.errNote = sanitizePickerText(m.err.Error())
		} else {
			d.errNote = ""
			d.allItems = m.items
			if m.note != "" {
				d.statusNote = m.note
			}
		}
		d.rebuildRows()
		return d, nil
	case agentsDashSettledMsg:
		if m.err != nil {
			d.errNote = sanitizePickerText(m.err.Error())
			return d, nil
		}
		d.applySettledLocal(m.id, m.title, m.nextSettled)
		return d, nil
	case agentsDashSnoozedMsg:
		if m.err != nil {
			d.errNote = sanitizePickerText(m.err.Error())
			return d, nil
		}
		d.applySnoozeLocal(m.id, m.preset, m.until)
		return d, nil
	case agentsDashStopDoneMsg:
		if m.err != nil {
			d.errNote = sanitizePickerText(m.err.Error())
			id, err := m.id, m.err
			return d, func() tea.Msg { return AgentsDashStoppedMsg{ID: id, Err: err} }
		}
		d.applyStoppedLocal(m.id, m.title)
		id := m.id
		return d, func() tea.Msg { return AgentsDashStoppedMsg{ID: id} }
	case agentsDashThreadsLoadedMsg:
		if m.err != nil {
			d.errNote = sanitizePickerText(m.err.Error())
		} else if d.threadParent.ID == m.parentID {
			d.errNote = ""
			if len(m.threads) > 0 || len(d.threads) == 0 {
				d.threads = m.threads
			}
			if d.threadIdx >= len(d.threads) {
				d.threadIdx = 0
			}
			if m.note != "" {
				d.statusNote = m.note
			}
		}
		return d, nil
	case tea.KeyMsg:
		switch d.viewMode {
		case dashModeThreads:
			return d.updateThreadsKey(m)
		case dashModeSnooze:
			return d.updateSnoozeKey(m)
		case dashModeFilter:
			return d.updateFilterKey(m)
		default:
			return d.updateListKey(m)
		}
	}
	return d, nil
}

func (d AgentsDash) updateListKey(m tea.KeyMsg) (tea.Model, tea.Cmd) {
	d.statusNote = ""
	switch m.Type {
	case tea.KeyCtrlC, tea.KeyEsc:
		if d.filter != "" {
			d.filter = ""
			d.rebuildRows()
			return d, nil
		}
		d.closed = true
		return d, func() tea.Msg { return AgentsDashClosedMsg{} }
	case tea.KeyCtrlK:
		if sel, ok := d.Selected(); ok {
			d.lastSelectedID = sel.ID
		}
		d.viewMode = dashModeFilter
		d.rebuildRows()
		return d, nil
	case tea.KeyUp:
		d.move(-1)
		return d, nil
	case tea.KeyDown:
		d.move(1)
		return d, nil
	case tea.KeyPgUp:
		d.move(-5)
		return d, nil
	case tea.KeyPgDown:
		d.move(5)
		return d, nil
	case tea.KeyHome:
		d.idx = 0
		return d, nil
	case tea.KeyEnd:
		d.idx = max0(len(d.rows) - 1)
		return d, nil
	case tea.KeyTab:
		if d.settledCount > 0 {
			d.settledExpanded = !d.settledExpanded
			d.rebuildRows()
		}
		return d, nil
	case tea.KeyEnter:
		return d.activateCurrentRow()
	}

	switch m.String() {
	case "q":
		d.closed = true
		return d, func() tea.Msg { return AgentsDashClosedMsg{} }
	case "j":
		d.move(1)
		return d, nil
	case "k":
		d.move(-1)
		return d, nil
	case "/":
		if sel, ok := d.Selected(); ok {
			d.lastSelectedID = sel.ID
		}
		d.viewMode = dashModeFilter
		d.rebuildRows()
		return d, nil
	case " ":
		if d.idx >= 0 && d.idx < len(d.rows) && d.rows[d.idx].kind == dashRowSettledHeader {
			d.settledExpanded = !d.settledExpanded
			d.rebuildRows()
		}
		return d, nil
	case "s":
		return d, d.toggleSettleSelected()
	case "z":
		if sel, ok := d.Selected(); ok {
			d.snoozeTarget = sel.ID
			d.snoozeIdx = 0
			d.viewMode = dashModeSnooze
		}
		return d, nil
	case "x":
		return d.stopSelected()
	case "t":
		return d, d.openThreadsForSelected()
	case "r":
		return d, d.reloadCmd("refreshed")
	}
	return d, nil
}

func (d AgentsDash) updateFilterKey(m tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch m.Type {
	case tea.KeyCtrlC:
		d.closed = true
		return d, func() tea.Msg { return AgentsDashClosedMsg{} }
	case tea.KeyEsc:
		d.viewMode = dashModeList
		d.filter = ""
		d.rebuildRows()
		return d, nil
	case tea.KeyCtrlK:
		d.viewMode = dashModeList
		d.rebuildRows()
		return d, nil
	case tea.KeyUp:
		d.move(-1)
		return d, nil
	case tea.KeyDown:
		d.move(1)
		return d, nil
	case tea.KeyTab:
		if d.settledCount > 0 {
			d.settledExpanded = !d.settledExpanded
			d.rebuildRows()
		}
		return d, nil
	case tea.KeyBackspace:
		if len(d.filter) > 0 {
			runes := []rune(d.filter)
			d.filter = string(runes[:len(runes)-1])
			d.idx = 0
			d.rebuildRows()
		}
		return d, nil
	case tea.KeyEnter:
		return d.activateCurrentRow()
	case tea.KeySpace:
		d.filter += " "
		d.idx = 0
		d.rebuildRows()
		return d, nil
	case tea.KeyRunes:
		d.filter += string(m.Runes)
		d.idx = 0
		d.rebuildRows()
		return d, nil
	}
	return d, nil
}

func (d AgentsDash) updateSnoozeKey(m tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch m.Type {
	case tea.KeyCtrlC, tea.KeyEsc:
		d.viewMode = dashModeList
		d.snoozeTarget = ""
		return d, nil
	case tea.KeyUp:
		if d.snoozeIdx > 0 {
			d.snoozeIdx--
		}
		return d, nil
	case tea.KeyDown:
		if d.snoozeIdx < 3 {
			d.snoozeIdx++
		}
		return d, nil
	case tea.KeyEnter:
		cmd := d.applySnoozePreset(SnoozePreset(d.snoozeIdx))
		d.viewMode = dashModeList
		d.snoozeTarget = ""
		return d, cmd
	}
	switch m.String() {
	case "j":
		if d.snoozeIdx < 3 {
			d.snoozeIdx++
		}
	case "k":
		if d.snoozeIdx > 0 {
			d.snoozeIdx--
		}
	case "1":
		cmd := d.applySnoozePreset(Snooze1Hour)
		d.viewMode = dashModeList
		d.snoozeTarget = ""
		return d, cmd
	case "2":
		cmd := d.applySnoozePreset(SnoozeTomorrow9AM)
		d.viewMode = dashModeList
		d.snoozeTarget = ""
		return d, cmd
	case "3":
		cmd := d.applySnoozePreset(SnoozeNextMonday)
		d.viewMode = dashModeList
		d.snoozeTarget = ""
		return d, cmd
	case "0", "c":
		cmd := d.applySnoozePreset(SnoozeClear)
		d.viewMode = dashModeList
		d.snoozeTarget = ""
		return d, cmd
	}
	return d, nil
}

func (d AgentsDash) updateThreadsKey(m tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch m.Type {
	case tea.KeyCtrlC, tea.KeyEsc, tea.KeyLeft:
		d.viewMode = dashModeList
		return d, nil
	case tea.KeyUp:
		if d.threadScroll > 0 {
			d.threadScroll--
		}
		return d, nil
	case tea.KeyDown:
		d.threadScroll++
		return d, nil
	case tea.KeyPgUp:
		d.threadScroll = max0(d.threadScroll - 8)
		return d, nil
	case tea.KeyPgDown:
		d.threadScroll += 8
		return d, nil
	case tea.KeyTab, tea.KeyRight:
		if len(d.threads) > 1 {
			d.threadIdx = (d.threadIdx + 1) % len(d.threads)
			d.threadScroll = 0
		}
		return d, nil
	}
	switch m.String() {
	case "t", "q":
		d.viewMode = dashModeList
	case "j":
		d.threadScroll++
	case "k":
		if d.threadScroll > 0 {
			d.threadScroll--
		}
	case "n":
		if len(d.threads) > 1 {
			d.threadIdx = (d.threadIdx + 1) % len(d.threads)
			d.threadScroll = 0
		}
	case "p":
		if len(d.threads) > 1 {
			d.threadIdx = (d.threadIdx - 1 + len(d.threads)) % len(d.threads)
			d.threadScroll = 0
		}
	case "r":
		return d, d.refreshCurrentThreadsCmd("threads refreshed")
	}
	return d, nil
}

func (d *AgentsDash) move(delta int) {
	if len(d.rows) == 0 {
		return
	}
	d.idx += delta
	d.clampIdx()
}

func (d AgentsDash) activateCurrentRow() (tea.Model, tea.Cmd) {
	if d.idx < 0 || d.idx >= len(d.rows) {
		return d, nil
	}
	row := d.rows[d.idx]
	switch row.kind {
	case dashRowSettledHeader:
		d.settledExpanded = !d.settledExpanded
		d.rebuildRows()
		return d, nil
	case dashRowCommand:
		return d.executePaletteCommand(row.cmd.Name)
	case dashRowActive, dashRowSettled:
		d.opened = row.item
		d.hasOpen = true
		chosen := row.item
		return d, func() tea.Msg { return AgentsDashOpenMsg{Item: chosen} }
	}
	return d, nil
}

func (d AgentsDash) executePaletteCommand(name string) (tea.Model, tea.Cmd) {
	d.viewMode = dashModeList
	d.filter = ""
	d.rebuildRows()
	if d.lastSelectedID != "" {
		for i, r := range d.rows {
			if (r.kind == dashRowActive || r.kind == dashRowSettled) && r.item.ID == d.lastSelectedID {
				d.idx = i
				break
			}
		}
		d.lastSelectedID = ""
	}
	switch name {
	case ":settle":
		return d, d.toggleSettleSelected()
	case ":snooze 1h":
		if sel, ok := d.Selected(); ok {
			d.snoozeTarget = sel.ID
			cmd := d.applySnoozePreset(Snooze1Hour)
			d.snoozeTarget = ""
			return d, cmd
		}
	case ":snooze tomorrow":
		if sel, ok := d.Selected(); ok {
			d.snoozeTarget = sel.ID
			cmd := d.applySnoozePreset(SnoozeTomorrow9AM)
			d.snoozeTarget = ""
			return d, cmd
		}
	case ":snooze monday":
		if sel, ok := d.Selected(); ok {
			d.snoozeTarget = sel.ID
			cmd := d.applySnoozePreset(SnoozeNextMonday)
			d.snoozeTarget = ""
			return d, cmd
		}
	case ":clear-snooze":
		if sel, ok := d.Selected(); ok {
			d.snoozeTarget = sel.ID
			cmd := d.applySnoozePreset(SnoozeClear)
			d.snoozeTarget = ""
			return d, cmd
		}
	case ":threads":
		return d, d.openThreadsForSelected()
	case ":stop":
		return d.stopSelected()
	case ":settled":
		if d.settledCount > 0 {
			d.settledExpanded = !d.settledExpanded
			d.rebuildRows()
		}
	case ":refresh":
		return d, d.reloadCmd("refreshed")
	case ":close":
		d.closed = true
		return d, func() tea.Msg { return AgentsDashClosedMsg{} }
	}
	return d, nil
}

func (d *AgentsDash) toggleSettleSelected() tea.Cmd {
	sel, ok := d.Selected()
	if !ok {
		return nil
	}
	now := d.now()
	currentlySettled := d.isItemSettled(sel, now)
	nextSettled := !currentlySettled
	title := shortDashTitle(sel)

	if d.store == nil {
		d.applySettledLocal(sel.ID, title, nextSettled)
		return nil
	}
	store := d.store
	id := sel.ID
	clearSnooze := !nextSettled && !sel.SnoozedUntil.IsZero()
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), agentsDashTimeout)
		defer cancel()
		if err := store.SetSettled(ctx, id, nextSettled); err != nil {
			return agentsDashSettledMsg{id: id, title: title, nextSettled: nextSettled, err: err}
		}
		if clearSnooze {
			if err := store.SetSnoozed(ctx, id, time.Time{}); err != nil {
				return agentsDashSettledMsg{id: id, title: title, nextSettled: nextSettled, err: err}
			}
		}
		return agentsDashSettledMsg{id: id, title: title, nextSettled: nextSettled}
	}
}

func (d *AgentsDash) applySettledLocal(id, title string, nextSettled bool) {
	for i := range d.allItems {
		if d.allItems[i].ID == id {
			d.allItems[i].Settled = nextSettled
			if nextSettled {
				d.allItems[i].Unread = false
				delete(d.explicitActive, id)
			} else {
				d.allItems[i].SnoozedUntil = time.Time{}
				d.explicitActive[id] = true
			}
			break
		}
	}
	d.errNote = ""
	if nextSettled {
		d.statusNote = "settled " + sanitizePickerText(title)
	} else {
		d.statusNote = "moved to active: " + sanitizePickerText(title)
	}
	d.rebuildRows()
}

func (d *AgentsDash) applySnoozePreset(preset SnoozePreset) tea.Cmd {
	id := d.snoozeTarget
	if id == "" {
		return nil
	}
	until := ComputeSnoozeTime(d.now(), preset)
	if d.store == nil {
		d.applySnoozeLocal(id, preset, until)
		return nil
	}
	store := d.store
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), agentsDashTimeout)
		defer cancel()
		err := store.SetSnoozed(ctx, id, until)
		return agentsDashSnoozedMsg{id: id, preset: preset, until: until, err: err}
	}
}

func (d *AgentsDash) applySnoozeLocal(id string, preset SnoozePreset, until time.Time) {
	for i := range d.allItems {
		if d.allItems[i].ID == id {
			d.allItems[i].SnoozedUntil = until
			if preset == SnoozeClear {
				d.allItems[i].Settled = false
				d.explicitActive[id] = true
			}
			break
		}
	}
	d.errNote = ""
	if until.IsZero() {
		d.statusNote = "snooze cleared"
	} else {
		d.statusNote = "snoozed until " + until.Format("Mon 15:04")
	}
	d.rebuildRows()
}

func (d AgentsDash) stopSelected() (tea.Model, tea.Cmd) {
	sel, ok := d.Selected()
	if !ok {
		return d, nil
	}
	if !sel.Detached {
		d.statusNote = "only detached --bg sessions can be stopped"
		return d, nil
	}
	title := shortDashTitle(sel)
	if d.store == nil && d.bgMgr == nil {
		d.applyStoppedLocal(sel.ID, title)
		stoppedID := sel.ID
		return d, func() tea.Msg { return AgentsDashStoppedMsg{ID: stoppedID} }
	}
	store, bgMgr, id := d.store, d.bgMgr, sel.ID
	d.statusNote = "stopping " + sanitizePickerText(title) + "…"
	return d, func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), agentsDashTimeout)
		defer cancel()
		var err error
		if store != nil {
			err = store.Stop(ctx, id)
		} else if bgMgr != nil {
			err = bgMgr.Stop(ctx, id)
		}
		return agentsDashStopDoneMsg{id: id, title: title, err: err}
	}
}

func (d *AgentsDash) applyStoppedLocal(id, title string) {
	for i := range d.allItems {
		if d.allItems[i].ID == id {
			d.allItems[i].Status = "stopped"
			d.allItems[i].PID = 0
			d.allItems[i].NeedsApproval = false
			d.allItems[i].Unread = false
			d.allItems[i].UpdatedAt = d.now()
			delete(d.explicitActive, id)
			break
		}
	}
	d.errNote = ""
	d.statusNote = "stopped " + sanitizePickerText(title)
	d.rebuildRows()
}

func (d *AgentsDash) openThreadsForSelected() tea.Cmd {
	sel, ok := d.Selected()
	if !ok {
		return nil
	}
	d.threadParent = sel
	d.threadIdx = 0
	d.threadScroll = 0
	d.threads = append([]SubagentThread(nil), sel.Subagents...)
	d.viewMode = dashModeThreads
	return d.refreshCurrentThreadsCmd("")
}

func (d *AgentsDash) refreshCurrentThreadsCmd(note string) tea.Cmd {
	if d.store == nil {
		if note != "" {
			d.statusNote = note
		}
		return nil
	}
	store := d.store
	parentID := d.threadParent.ID
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), agentsDashTimeout)
		defer cancel()
		loaded, err := store.SubagentThreads(ctx, parentID)
		return agentsDashThreadsLoadedMsg{parentID: parentID, threads: loaded, err: err, note: note}
	}
}

func (d AgentsDash) panelWidth() int {
	if d.w < 40 {
		return 80
	}
	return d.w
}

func (d AgentsDash) panelHeight() int {
	if d.h < 10 {
		return 24
	}
	return d.h
}

// View implements tea.Model, rendering the Active/Settled dashboard, snooze
// chooser, unified palette, or nested subagent thread inspector strictly within
// the viewport dimensions and with full 7/8-bit terminal escape sanitization.
func (d AgentsDash) View() string {
	switch d.viewMode {
	case dashModeThreads:
		return d.viewThreads()
	case dashModeSnooze:
		return d.viewSnooze()
	default:
		return d.viewDashboard()
	}
}

func (d AgentsDash) viewDashboard() string {
	w := d.panelWidth()
	h := d.panelHeight()
	inner := w - 4
	maxBody := h - 2 // top & bottom box borders
	if maxBody < 4 {
		maxBody = 4
	}

	var body []string
	// Top bar: filter / palette input or status summary.
	sep := " · "
	if d.ascii {
		sep = " | "
	}
	if d.viewMode == dashModeFilter {
		cursor := "▌"
		if d.ascii {
			cursor = "_"
		}
		line := d.ds.base.Accent.Render("palette: ") +
			d.ds.base.Strong.Render(sanitizePickerText(d.filter)+cursor) +
			d.ds.base.Dim.Render("  (title, branch, or :cmd)")
		body = append(body, line)
	} else if d.filter != "" {
		body = append(body, d.ds.base.Dim.Render("filter: ")+d.ds.base.Text.Render(sanitizePickerText(d.filter))+d.ds.base.Dim.Render("  (esc clear)"))
	} else {
		summary := fmt.Sprintf("Active %d%sSettled %d", d.activeCount, sep, d.settledCount)
		if d.statusNote != "" {
			summary += sep + d.statusNote
		}
		body = append(body, d.ds.base.Strong.Render(summary))
	}

	if d.errNote != "" {
		body = append(body, d.ds.danger.Render("error: "+sanitizePickerText(d.errNote)))
	}

	avail := maxBody - len(body)
	if avail < 1 {
		avail = 1
	}

	if len(d.rows) == 0 {
		empty := "no active or settled sessions — start one with `gty --bg -p \"...\"`"
		if d.filter != "" {
			empty = "no sessions or commands match filter — press esc to clear"
		}
		if d.ascii {
			empty = strings.ReplaceAll(empty, "—", "-")
		}
		body = append(body, d.ds.base.Dim.Render(empty))
	} else {
		d.clampIdx()
		// Build visual line groups per row so we keep the selected card in view
		// without exceeding avail lines.
		now := d.now()
		rowLines := make([][]string, len(d.rows))
		for i, r := range d.rows {
			rowLines[i] = d.renderRow(r, i == d.idx, inner, now)
		}
		start, end := selectVisibleRowRange(rowLines, d.idx, avail)
		for i := start; i < end; i++ {
			for _, ln := range rowLines[i] {
				if len(body) < maxBody {
					body = append(body, ln)
				}
			}
		}
	}

	right := fmt.Sprintf("%d active", d.activeCount)
	if d.settledCount > 0 {
		right += fmt.Sprintf(" / %d settled", d.settledCount)
	}
	bottom := "↑↓ · enter open · s settle · z snooze · t threads · x stop · / palette · esc"
	if d.viewMode == dashModeFilter {
		bottom = "type title/branch/:cmd · ↑↓ move · enter run/open · esc back"
	} else if w < 90 {
		bottom = "enter open · s settle · z snooze · t threads · x stop · / · esc"
	}
	if d.ascii {
		bottom = strings.ReplaceAll(bottom, "↑↓", "j/k")
		bottom = strings.ReplaceAll(bottom, "·", "|")
	}
	return renderDashBox(w, d.ds.base, d.ascii, "agents inbox", right, bottom, body)
}

func (d AgentsDash) renderRow(r dashRow, selected bool, inner int, now time.Time) []string {
	switch r.kind {
	case dashRowCommand:
		prefix := "  "
		if selected {
			prefix = d.selectGlyph() + " "
		}
		name := sanitizePickerText(r.cmd.Name)
		desc := sanitizePickerText(r.cmd.Desc)
		line := prefix + padPlain(name, 18) + " " + desc
		if selected {
			return []string{d.ds.base.Accent.Render(d.truncate(line, inner))}
		}
		return []string{d.ds.base.Text.Render(d.truncate(line, inner))}

	case dashRowSettledHeader:
		tri := "▸"
		if d.settledExpanded {
			tri = "▾"
		}
		if d.ascii {
			tri = ">"
			if d.settledExpanded {
				tri = "v"
			}
		}
		prefix := "  "
		if selected {
			prefix = d.selectGlyph() + " "
		}
		hint := "enter/tab expand"
		if d.settledExpanded {
			hint = "enter/tab collapse"
		}
		label := fmt.Sprintf("%s%s Settled (%d)  [%s]", prefix, tri, d.settledCount, hint)
		if selected {
			return []string{d.ds.base.Accent.Render(d.truncate(label, inner))}
		}
		return []string{d.ds.base.Dim.Render(d.truncate(label, inner))}

	case dashRowActive:
		return d.renderActiveCard(r.item, selected, inner, now)

	case dashRowSettled:
		return []string{d.renderSettledLine(r.item, selected, inner, now)}
	}
	return nil
}

func (d AgentsDash) renderActiveCard(it AgentSessionItem, selected bool, inner int, now time.Time) []string {
	prefix := "  "
	if selected {
		prefix = d.selectGlyph() + " "
	}

	badgeRaw, badgeSt := d.statusBadge(it)
	title := sanitizePickerText(shortDashTitle(it))

	var tags []string
	if it.NeedsApproval {
		tags = append(tags, "[APPROVAL]")
	}
	if it.Unread {
		tags = append(tags, "[unread]")
	}
	if it.Detached {
		tags = append(tags, "[bg]")
	}
	if n := len(it.Subagents); n > 0 {
		tags = append(tags, fmt.Sprintf("[%d sub]", n))
	}

	repoBranch := formatRepoBranch(it.WorkDir, it.Branch)
	elapsed := formatDashElapsed(now, it.StartedAt, it.UpdatedAt)

	rightMeta := strings.TrimSpace(strings.Join(filterNonEmpty(repoBranch, elapsed), "  "))
	tagStr := strings.Join(tags, " ")

	// Compute budget for title on line 1.
	fixedW := lipgloss.Width(prefix) + lipgloss.Width(badgeRaw) + 1
	if tagStr != "" {
		fixedW += lipgloss.Width(tagStr) + 1
	}
	if rightMeta != "" {
		fixedW += lipgloss.Width(rightMeta) + 2
	}
	titleBudget := inner - fixedW
	if titleBudget < 10 {
		// Drop repo/branch first on narrow widths so title + badge remain readable.
		rightMeta = elapsed
		fixedW = lipgloss.Width(prefix) + lipgloss.Width(badgeRaw) + 1 + lipgloss.Width(rightMeta) + 2
		if tagStr != "" {
			fixedW += lipgloss.Width(tagStr) + 1
		}
		titleBudget = max0(inner - fixedW)
	}
	titleCut := d.truncate(title, titleBudget)

	var l1 strings.Builder
	if selected {
		l1.WriteString(d.ds.base.Accent.Render(prefix))
	} else {
		l1.WriteString(prefix)
	}
	l1.WriteString(badgeSt.Render(badgeRaw))
	l1.WriteByte(' ')
	if selected {
		l1.WriteString(d.ds.base.Strong.Render(titleCut))
	} else {
		l1.WriteString(d.ds.base.Text.Render(titleCut))
	}
	if tagStr != "" {
		l1.WriteByte(' ')
		if it.NeedsApproval {
			l1.WriteString(d.ds.warn.Render(tagStr))
		} else {
			l1.WriteString(d.ds.badge.Render(tagStr))
		}
	}
	if rightMeta != "" {
		used := lipgloss.Width(prefix) + lipgloss.Width(badgeRaw) + 1 + lipgloss.Width(titleCut)
		if tagStr != "" {
			used += 1 + lipgloss.Width(tagStr)
		}
		pad := inner - used - lipgloss.Width(rightMeta)
		if pad < 1 {
			pad = 1
		}
		l1.WriteString(strings.Repeat(" ", pad))
		l1.WriteString(d.ds.base.Dim.Render(rightMeta))
	}

	// Line 2: indented live output preview / workdir / PID.
	preview := sanitizePickerText(it.LastLine)
	if preview == "" {
		if it.Detached && it.PID > 0 {
			preview = fmt.Sprintf("pid %d  %s", it.PID, sanitizePickerText(it.WorkDir))
		} else if it.WorkDir != "" {
			preview = sanitizePickerText(it.WorkDir)
		} else {
			preview = "id: " + sanitizePickerText(it.ID)
		}
	}
	indent := "    "
	l2 := d.ds.base.Dim.Render(indent + d.truncate(preview, max0(inner-len(indent))))
	return []string{l1.String(), l2}
}

func (d AgentsDash) renderSettledLine(it AgentSessionItem, selected bool, inner int, now time.Time) string {
	prefix := "    "
	if selected {
		prefix = "  " + d.selectGlyph() + " "
	}
	badge := "[" + strings.ToUpper(sanitizePickerText(defaultDashStatus(it.Status))) + "]"
	if !it.SnoozedUntil.IsZero() && it.SnoozedUntil.After(now) {
		badge = "[SNOOZE " + it.SnoozedUntil.Format("Mon 15:04") + "]"
	} else if it.Settled {
		badge = "[SETTLED]"
	}
	title := sanitizePickerText(shortDashTitle(it))
	repoBranch := formatRepoBranch(it.WorkDir, it.Branch)
	age := formatDashElapsed(now, it.StartedAt, it.UpdatedAt)
	meta := strings.TrimSpace(strings.Join(filterNonEmpty(repoBranch, age), "  "))

	availTitle := inner - lipgloss.Width(prefix) - lipgloss.Width(badge) - 1
	if meta != "" {
		availTitle -= lipgloss.Width(meta) + 2
	}
	if availTitle < 8 {
		meta = age
		availTitle = max0(inner - lipgloss.Width(prefix) - lipgloss.Width(badge) - 1 - lipgloss.Width(meta) - 2)
	}
	titleCut := d.truncate(title, availTitle)

	line := prefix + badge + " " + titleCut
	if meta != "" {
		pad := inner - lipgloss.Width(line) - lipgloss.Width(meta)
		if pad < 1 {
			pad = 1
		}
		line += strings.Repeat(" ", pad) + meta
	}
	if selected {
		return d.ds.base.Accent.Render(d.truncate(line, inner))
	}
	return d.ds.base.Dim.Render(d.truncate(line, inner))
}

func (d AgentsDash) viewSnooze() string {
	w := d.panelWidth()
	inner := w - 4
	now := d.now()

	targetTitle := sanitizePickerText(d.snoozeTarget)
	for _, it := range d.allItems {
		if it.ID == d.snoozeTarget {
			targetTitle = sanitizePickerText(shortDashTitle(it))
			break
		}
	}

	opts := []struct {
		key   string
		label string
		time  string
	}{
		{"1", "1 hour", ComputeSnoozeTime(now, Snooze1Hour).Format("Mon 15:04")},
		{"2", "Tomorrow 9:00 AM", ComputeSnoozeTime(now, SnoozeTomorrow9AM).Format("Mon Jan 2 15:04")},
		{"3", "Next Monday 9:00 AM", ComputeSnoozeTime(now, SnoozeNextMonday).Format("Mon Jan 2 15:04")},
		{"0", "Clear snooze (resurface now)", "active immediately"},
	}

	var body []string
	body = append(body, d.ds.base.Strong.Render("Snooze session: "+d.truncate(targetTitle, max0(inner-16))))
	body = append(body, d.ds.base.Dim.Render("Snoozed sessions collapse into Settled and resurface automatically."))
	body = append(body, "")
	for i, o := range opts {
		prefix := "  "
		if i == d.snoozeIdx {
			prefix = d.selectGlyph() + " "
		}
		line := fmt.Sprintf("%s[%s] %-28s  %s", prefix, o.key, o.label, o.time)
		if i == d.snoozeIdx {
			body = append(body, d.ds.base.Accent.Render(d.truncate(line, inner)))
		} else {
			body = append(body, d.ds.base.Text.Render(d.truncate(line, inner)))
		}
	}
	bottom := "1/2/3/0 select · ↑↓ move · enter apply · esc cancel"
	if d.ascii {
		bottom = strings.ReplaceAll(bottom, "↑↓", "j/k")
		bottom = strings.ReplaceAll(bottom, "·", "|")
	}
	return renderDashBox(w, d.ds.base, d.ascii, "snooze session", "", bottom, body)
}

func (d AgentsDash) viewThreads() string {
	w := d.panelWidth()
	h := d.panelHeight()
	inner := w - 4
	maxBody := h - 2
	if maxBody < 5 {
		maxBody = 5
	}

	parentTitle := sanitizePickerText(shortDashTitle(d.threadParent))
	var header []string
	header = append(header, d.ds.base.Strong.Render("Parent: "+d.truncate(parentTitle, max0(inner-8))))

	if len(d.threads) == 0 {
		header = append(header, "")
		header = append(header, d.ds.base.Dim.Render("no subagent threads recorded for this session"))
		bottom := "r refresh · esc/t back"
		if d.ascii {
			bottom = strings.ReplaceAll(bottom, "·", "|")
		}
		return renderDashBox(w, d.ds.base, d.ascii, "subagent threads", "0 threads", bottom, header)
	}

	if d.threadIdx < 0 || d.threadIdx >= len(d.threads) {
		d.threadIdx = 0
	}
	th := d.threads[d.threadIdx]

	// Thread tab strip.
	var tabs []string
	for i, t := range d.threads {
		lbl := fmt.Sprintf("%d:%s(%s)", i+1, sanitizePickerText(defaultStr(t.Kind, "agent")), sanitizePickerText(defaultStr(t.Status, "done")))
		if i == d.threadIdx {
			tabs = append(tabs, d.ds.base.Accent.Render("["+lbl+"]"))
		} else {
			tabs = append(tabs, d.ds.base.Dim.Render(" "+lbl+" "))
		}
	}
	header = append(header, strings.Join(tabs, " "))

	// Build scrollable audit lines for the active subagent thread.
	var lines []string
	if prompt := sanitizePickerText(th.Prompt); prompt != "" {
		lines = append(lines, d.ds.base.Strong.Render("Task: ")+d.ds.base.Text.Render(d.truncate(prompt, max0(inner-6))))
	}
	metaLine := fmt.Sprintf("Kind: %s  Status: %s",
		sanitizePickerText(defaultStr(th.Kind, "subagent")),
		sanitizePickerText(defaultStr(th.Status, "done")))
	if !th.StartedAt.IsZero() {
		metaLine += "  Elapsed: " + formatDashElapsed(d.now(), th.StartedAt, th.UpdatedAt)
	}
	lines = append(lines, d.ds.base.Dim.Render(d.truncate(metaLine, inner)))
	lines = append(lines, d.ds.base.Dim.Render(strings.Repeat(d.ruleGlyph(), inner)))

	for i, step := range th.Steps {
		seq := step.Seq
		if seq == 0 {
			seq = i + 1
		}
		tool := sanitizePickerText(defaultStr(step.Tool, "step"))
		summary := sanitizePickerText(step.Summary)
		head := fmt.Sprintf("#%d %s", seq, tool)
		if summary != "" {
			head += " — " + summary
		}
		if d.ascii {
			head = strings.ReplaceAll(head, "—", "-")
		}
		if step.IsError {
			lines = append(lines, d.ds.danger.Render(d.truncate(head, inner)))
		} else {
			lines = append(lines, d.ds.badge.Render(d.truncate(head, inner)))
		}
		if step.Output != "" {
			for _, raw := range strings.Split(step.Output, "\n") {
				clean := sanitizeDiffCodeLine(raw)
				if clean == "" {
					continue
				}
				lines = append(lines, d.ds.base.Text.Render("   "+d.truncate(clean, max0(inner-3))))
			}
		}
	}

	if th.Output != "" {
		lines = append(lines, "")
		lines = append(lines, d.ds.base.Strong.Render("Audit Output:"))
		for _, raw := range strings.Split(th.Output, "\n") {
			clean := sanitizeDiffCodeLine(raw)
			lines = append(lines, d.ds.base.Text.Render("  "+d.truncate(clean, max0(inner-2))))
		}
	}

	avail := maxBody - len(header)
	if avail < 1 {
		avail = 1
	}
	scroll := d.threadScroll
	maxScroll := max0(len(lines) - avail)
	if scroll > maxScroll {
		scroll = maxScroll
	}
	end := scroll + avail
	if end > len(lines) {
		end = len(lines)
	}

	body := append(header, lines[scroll:end]...)
	right := fmt.Sprintf("%d/%d threads", d.threadIdx+1, len(d.threads))
	bottom := "↑↓ scroll · tab/n/p switch thread · r refresh · esc/t back"
	if d.ascii {
		bottom = strings.ReplaceAll(bottom, "↑↓", "j/k")
		bottom = strings.ReplaceAll(bottom, "·", "|")
	}
	return renderDashBox(w, d.ds.base, d.ascii, "subagent threads", right, bottom, body)
}

func (d AgentsDash) selectGlyph() string {
	if d.ascii {
		return ">"
	}
	return "▶"
}

func (d AgentsDash) ruleGlyph() string {
	if d.ascii {
		return "-"
	}
	return "─"
}

func (d AgentsDash) truncate(s string, maxCells int) string {
	if d.ascii {
		return truncateASCII(s, maxCells)
	}
	return truncatePlain(s, maxCells)
}

func (d AgentsDash) statusBadge(it AgentSessionItem) (string, lipgloss.Style) {
	if it.NeedsApproval || strings.EqualFold(it.Status, "needs_approval") {
		return "[WAIT]", d.ds.warn
	}
	switch strings.ToLower(strings.TrimSpace(it.Status)) {
	case "running":
		return "[RUN ]", d.ds.ok
	case "idle", "open":
		return "[IDLE]", d.ds.badge
	case "scheduled":
		return "[SCHD]", d.ds.badge
	case "completed", "done":
		return "[DONE]", d.ds.ok
	case "failed":
		return "[FAIL]", d.ds.danger
	case "stopped":
		return "[STOP]", d.ds.base.Dim
	default:
		return "[OPEN]", d.ds.base.Text
	}
}

func renderDashBox(w int, st theme.Styles, ascii bool, title, right, bottom string, body []string) string {
	if !ascii {
		return renderPanelBox(w, st, title, right, bottom, body)
	}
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
		t = " " + truncateASCII(sanitizePickerText(title), max0(w-8)) + " "
	}
	topFill := w - 3 - lipgloss.Width(t) - lipgloss.Width(r) - 1
	if topFill < 1 {
		r = ""
		topFill = w - 3 - lipgloss.Width(t) - 1
	}
	out := make([]string, 0, len(body)+2)
	out = append(out, border.Render("+-")+st.Accent.Render(t)+border.Render(strings.Repeat("-", max0(topFill)))+
		st.Dim.Render(r)+border.Render("-+"))
	for _, line := range body {
		if lipgloss.Width(line) > inner {
			line = ansi.Truncate(line, inner, "...")
		}
		out = append(out, border.Render("| ")+line+strings.Repeat(" ", max0(inner-lipgloss.Width(line)))+border.Render(" |"))
	}
	if lipgloss.Width(b) > w-4 {
		b = " " + truncateASCII(sanitizePickerText(bottom), max0(w-6)) + " "
	}
	botFill := w - 2 - lipgloss.Width(b) - 1
	out = append(out, border.Render("+"+strings.Repeat("-", max0(botFill)))+st.Dim.Render(b)+border.Render("-+"))
	return strings.Join(out, "\n")
}

func truncateASCII(s string, maxCells int) string {
	if maxCells <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= maxCells {
		return s
	}
	if maxCells <= 3 {
		return strings.Repeat(".", maxCells)
	}
	return ansi.Truncate(s, maxCells, "...")
}

func selectVisibleRowRange(rowLines [][]string, selectedIdx, availLines int) (int, int) {
	if len(rowLines) == 0 || availLines <= 0 {
		return 0, 0
	}
	start := 0
	// Ensure selectedIdx is inside [start, end) while filling up to availLines.
	for start < selectedIdx {
		need := 0
		for i := start; i <= selectedIdx; i++ {
			need += len(rowLines[i])
		}
		if need <= availLines {
			break
		}
		start++
	}
	used := 0
	end := start
	for end < len(rowLines) {
		h := len(rowLines[end])
		if used+h > availLines && end > start {
			break
		}
		used += h
		end++
	}
	return start, end
}

func shortDashTitle(it AgentSessionItem) string {
	if t := strings.TrimSpace(it.Title); t != "" {
		return t
	}
	return it.ID
}

func defaultDashStatus(s string) string {
	if strings.TrimSpace(s) == "" {
		return "open"
	}
	return s
}

func defaultStr(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}

func formatRepoBranch(workDir, branch string) string {
	repo := ""
	if strings.TrimSpace(workDir) != "" {
		repo = sanitizePickerText(filepath.Base(workDir))
	}
	br := sanitizePickerText(branch)
	switch {
	case repo != "" && br != "":
		return repo + "@" + br
	case br != "":
		return br
	default:
		return repo
	}
}

func formatDashElapsed(now, startedAt, updatedAt time.Time) string {
	ref := updatedAt
	if ref.IsZero() {
		ref = startedAt
	}
	if ref.IsZero() {
		return ""
	}
	d := now.Sub(ref)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

func filterNonEmpty(parts ...string) []string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			out = append(out, p)
		}
	}
	return out
}
