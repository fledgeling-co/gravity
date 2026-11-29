package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/fledgeling-co/gravity/internal/theme"
)

// Interactive `/mcp` management modal (MCP-4).
//
// MCPPanel is a self-contained Bubble Tea model (`tea.Model`) backed by the
// frozen Phase 0 `MCPManager` contract. It renders all configured user, plugin,
// and discovered project servers with live status badges (`● connected`,
// `○ idle`, `⏸ pending`, `⊘ disabled`, `✗ error`), tool counts, and estimated
// schema token cost, and supports keyboard actions:
//
//   - ↑/↓ or k/j : move selection / scroll
//   - Enter      : inspect server details & tool list
//   - Space      : enable / disable user server
//   - r          : probe / reconnect server
//   - a          : approve / reject project server (opens y/n confirmation)
//   - l          : trigger OAuth 2.1 PKCE login
//   - d          : run MCP doctor diagnostics
//   - Esc        : return from sub-view, or close the modal
//
// All untrusted server strings (names, endpoints, tool names, errors, doctor
// notes) pass through `sanitizeCell` to prevent terminal escape injection
// (SEC-3). State is always conveyed by both glyph and label so meaning survives
// `NO_COLOR` and non-Unicode terminals (TUI-12, TUI-17, TUI-18).

// MCPPanelCloseMsg is emitted when the user closes the `/mcp` modal via Esc.
type MCPPanelCloseMsg struct{}

type mcpViewMode int

const (
	mcpViewList mcpViewMode = iota
	mcpViewInspect
	mcpViewApprove
	mcpViewDoctor
)

// MCPPanelPalette holds the resolved WCAG-AA theme colors for MCPPanel in dark,
// light, or NO_COLOR mode.
type MCPPanelPalette struct {
	Surface theme.Color
	Border  theme.Color
	Accent  theme.Color
	Text    theme.Color
	Strong  theme.Color
	Dim     theme.Color
	OK      theme.Color
	Warn    theme.Color
	Danger  theme.Color
	NoColor bool
}

// ResolveMCPPanelPalette returns the WCAG-AA verified palette for (caps, mode).
// Every status badge foreground color achieves >= 4.5:1 contrast on Surface in
// both dark and light modes, and degrades to unstyled plain text under NO_COLOR.
func ResolveMCPPanelPalette(caps theme.Caps, mode theme.Mode) MCPPanelPalette {
	if caps.NoColor {
		return MCPPanelPalette{NoColor: true}
	}
	if theme.ResolveMode(mode) == theme.ModeLight {
		return MCPPanelPalette{
			Surface: theme.LightSurface,
			Border:  theme.LightAccent,
			Accent:  theme.LightAccent,
			Text:    theme.LightText,
			Strong:  theme.LightTextStrong,
			Dim:     theme.LightTextDim,
			OK:      theme.LightOK,
			Warn:    theme.LightWarn,
			Danger:  theme.LightDanger,
		}
	}
	return MCPPanelPalette{
		Surface: theme.Surface,
		Border:  theme.Accent,
		Accent:  theme.Accent,
		Text:    theme.Text,
		Strong:  theme.TextStrong,
		Dim:     theme.Text, // WCAG AA >= 4.5:1 on dark Surface for badge/status readability
		OK:      theme.OK,
		Warn:    theme.Warn,
		Danger:  theme.Danger,
	}
}

type mcpPanelStyles struct {
	accent lipgloss.Style
	text   lipgloss.Style
	strong lipgloss.Style
	dim    lipgloss.Style
	ok     lipgloss.Style
	warn   lipgloss.Style
	danger lipgloss.Style
}

func newMCPPanelStyles(p MCPPanelPalette) mcpPanelStyles {
	if p.NoColor {
		plain := lipgloss.NewStyle()
		return mcpPanelStyles{
			accent: plain, text: plain, strong: plain, dim: plain,
			ok: plain, warn: plain, danger: plain,
		}
	}
	return mcpPanelStyles{
		accent: lipgloss.NewStyle().Foreground(p.Accent.Lip()),
		text:   lipgloss.NewStyle().Foreground(p.Text.Lip()),
		strong: lipgloss.NewStyle().Foreground(p.Strong.Lip()).Bold(true),
		dim:    lipgloss.NewStyle().Foreground(p.Dim.Lip()),
		ok:     lipgloss.NewStyle().Foreground(p.OK.Lip()),
		warn:   lipgloss.NewStyle().Foreground(p.Warn.Lip()),
		danger: lipgloss.NewStyle().Foreground(p.Danger.Lip()),
	}
}

// MCPPanelOption configures an MCPPanel.
type MCPPanelOption func(*MCPPanel)

// WithMCPPanelSize sets the initial viewport width and height.
func WithMCPPanelSize(w, h int) MCPPanelOption {
	return func(p *MCPPanel) {
		p.w = w
		p.h = h
	}
}

// WithMCPPanelTheme sets explicit terminal capabilities and light/dark mode.
func WithMCPPanelTheme(caps theme.Caps, mode theme.Mode) MCPPanelOption {
	return func(p *MCPPanel) {
		p.caps = caps
		p.mode = mode
		p.palette = ResolveMCPPanelPalette(caps, mode)
		p.st = newMCPPanelStyles(p.palette)
	}
}

// WithMCPPanelASCII forces ASCII glyph fallbacks (TUI-12).
func WithMCPPanelASCII(ascii bool) MCPPanelOption {
	return func(p *MCPPanel) {
		p.ascii = ascii
	}
}

// WithMCPPanelContext sets the base context used for manager calls.
func WithMCPPanelContext(ctx context.Context) MCPPanelOption {
	return func(p *MCPPanel) {
		p.ctx = ctx
	}
}

// MCPPanel is the interactive Bubble Tea modal for `/mcp` (MCP-4).
type MCPPanel struct {
	mgr     MCPManager
	ctx     context.Context
	caps    theme.Caps
	mode    theme.Mode
	palette MCPPanelPalette
	st      mcpPanelStyles
	ascii   bool
	w, h    int

	servers []MCPServerStatus
	idx     int
	scroll  int
	view    mcpViewMode
	doctor  []DoctorCheck
	status  string
	closed  bool
}

// NewMCPPanel builds an interactive `/mcp` modal backed by mgr and loads its
// initial non-probing snapshot immediately so the first frame is populated.
func NewMCPPanel(mgr MCPManager, opts ...MCPPanelOption) *MCPPanel {
	caps := theme.Detect()
	mode := theme.ModeAuto
	p := &MCPPanel{
		mgr:     mgr,
		ctx:     context.Background(),
		caps:    caps,
		mode:    mode,
		palette: ResolveMCPPanelPalette(caps, mode),
		w:       80,
		h:       24,
	}
	p.st = newMCPPanelStyles(p.palette)
	for _, o := range opts {
		o(p)
	}
	if p.mgr != nil {
		p.Refresh(false)
	}
	return p
}

// Init implements tea.Model.
func (p *MCPPanel) Init() tea.Cmd { return nil }

// Closed reports whether the user closed the modal with Esc.
func (p *MCPPanel) Closed() bool { return p.closed }

// Selected returns the currently highlighted server, if any.
func (p *MCPPanel) Selected() (MCPServerStatus, bool) {
	if len(p.servers) == 0 || p.idx < 0 || p.idx >= len(p.servers) {
		return MCPServerStatus{}, false
	}
	return p.servers[p.idx], true
}

// Refresh reloads server status rows from mgr (active probe when probe=true).
func (p *MCPPanel) Refresh(probe bool) {
	if p.mgr == nil {
		p.servers = nil
		return
	}
	ctx := p.opContext(15 * time.Second)
	defer ctx.cancel()
	p.applyServers(p.mgr.Snapshot(ctx.ctx, probe))
}

func (p *MCPPanel) applyServers(servers []MCPServerStatus) {
	p.servers = servers
	if len(p.servers) == 0 {
		p.idx = 0
	} else if p.idx >= len(p.servers) {
		p.idx = len(p.servers) - 1
	}
}

type cancelCtx struct {
	ctx    context.Context
	cancel context.CancelFunc
}

func mcpOpContext(base context.Context, d time.Duration) cancelCtx {
	if base == nil {
		base = context.Background()
	}
	c, cancel := context.WithTimeout(base, d)
	return cancelCtx{ctx: c, cancel: cancel}
}

func (p *MCPPanel) opContext(d time.Duration) cancelCtx {
	return mcpOpContext(p.ctx, d)
}

// mcpOpDoneMsg delivers the result of an asynchronous MCPManager operation
// (Reconnect, Login, Snapshot, SetEnabled, ApproveProjectServer) back to Update.
type mcpOpDoneMsg struct {
	status  string
	servers []MCPServerStatus
	hasList bool
}

// mcpDoctorDoneMsg delivers asynchronous MCPPanel Doctor checks back to Update.
type mcpDoctorDoneMsg struct {
	checks []DoctorCheck
}

// Update implements tea.Model.
func (p *MCPPanel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		p.w, p.h = msg.Width, msg.Height
		return p, nil
	case mcpOpDoneMsg:
		if msg.status != "" {
			p.status = msg.status
		}
		if msg.hasList {
			p.applyServers(msg.servers)
		}
		return p, nil
	case mcpDoctorDoneMsg:
		p.doctor = msg.checks
		if p.status == "running doctor…" {
			p.status = ""
		}
		return p, nil
	case tea.KeyMsg:
		closed, cmd := p.HandleKey(msg)
		if closed {
			return p, tea.Batch(cmd, func() tea.Msg { return MCPPanelCloseMsg{} })
		}
		return p, cmd
	}
	return p, nil
}

// HandleKey processes one key event inside the modal. It returns closed=true
// when the user dismisses the modal from its top-level list view.
func (p *MCPPanel) HandleKey(msg tea.KeyMsg) (closed bool, cmd tea.Cmd) {
	switch p.view {
	case mcpViewInspect:
		return p.handleInspectKey(msg)
	case mcpViewApprove:
		return p.handleApproveKey(msg)
	case mcpViewDoctor:
		return p.handleDoctorKey(msg)
	default:
		return p.handleListKey(msg)
	}
}

func (p *MCPPanel) handleListKey(msg tea.KeyMsg) (bool, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		p.closed = true
		return true, nil
	case tea.KeyUp:
		p.moveSelection(-1)
		return false, nil
	case tea.KeyDown:
		p.moveSelection(1)
		return false, nil
	case tea.KeyEnter:
		if _, ok := p.Selected(); ok {
			p.view = mcpViewInspect
			p.scroll = 0
		}
		return false, nil
	case tea.KeySpace:
		return false, p.toggleSelectedEnabled()
	case tea.KeyRunes:
		if len(msg.Runes) != 1 {
			return false, nil
		}
		switch msg.Runes[0] {
		case 'q':
			p.closed = true
			return true, nil
		case 'k':
			p.moveSelection(-1)
		case 'j':
			p.moveSelection(1)
		case ' ':
			return false, p.toggleSelectedEnabled()
		case 'r':
			return false, p.reconnectSelected()
		case 'a':
			p.enterApproveView()
		case 'l':
			return false, p.loginSelected()
		case 'd':
			return false, p.runDoctorView()
		}
	}
	return false, nil
}

func (p *MCPPanel) handleInspectKey(msg tea.KeyMsg) (bool, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc, tea.KeyEnter:
		p.view = mcpViewList
		p.scroll = 0
		return false, nil
	case tea.KeyUp:
		if p.scroll > 0 {
			p.scroll--
		}
		return false, nil
	case tea.KeyDown:
		p.scroll++
		return false, nil
	case tea.KeyRunes:
		if len(msg.Runes) == 1 {
			switch msg.Runes[0] {
			case 'k':
				if p.scroll > 0 {
					p.scroll--
				}
			case 'j':
				p.scroll++
			case 'r':
				return false, p.reconnectSelected()
			case 'q':
				p.view = mcpViewList
				p.scroll = 0
			}
		}
	}
	return false, nil
}

func (p *MCPPanel) handleApproveKey(msg tea.KeyMsg) (bool, tea.Cmd) {
	srv, ok := p.Selected()
	if !ok {
		p.view = mcpViewList
		return false, nil
	}
	switch msg.Type {
	case tea.KeyEsc:
		p.view = mcpViewList
		p.status = "approval cancelled"
		return false, nil
	case tea.KeyRunes:
		if len(msg.Runes) == 1 {
			switch msg.Runes[0] {
			case 'y', 'Y', 'a':
				p.view = mcpViewList
				return false, p.applyProjectDecision(srv.Name, true)
			case 'n', 'N', 'x':
				p.view = mcpViewList
				return false, p.applyProjectDecision(srv.Name, false)
			case 'q':
				p.view = mcpViewList
				p.status = "approval cancelled"
			}
		}
	}
	return false, nil
}

func (p *MCPPanel) handleDoctorKey(msg tea.KeyMsg) (bool, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		p.view = mcpViewList
		p.scroll = 0
		return false, nil
	case tea.KeyUp:
		if p.scroll > 0 {
			p.scroll--
		}
		return false, nil
	case tea.KeyDown:
		p.scroll++
		return false, nil
	case tea.KeyRunes:
		if len(msg.Runes) == 1 {
			switch msg.Runes[0] {
			case 'k':
				if p.scroll > 0 {
					p.scroll--
				}
			case 'j':
				p.scroll++
			case 'd', 'q':
				p.view = mcpViewList
				p.scroll = 0
			case 'r':
				return false, p.runDoctorView()
			}
		}
	}
	return false, nil
}

func (p *MCPPanel) moveSelection(delta int) {
	n := len(p.servers)
	if n == 0 {
		return
	}
	p.idx = (p.idx + delta + n) % n
}

func (p *MCPPanel) toggleSelectedEnabled() tea.Cmd {
	if p.mgr == nil {
		p.status = "MCP manager is not available"
		return nil
	}
	srv, ok := p.Selected()
	if !ok {
		return nil
	}
	next := !srv.Enabled
	mgr, baseCtx, name := p.mgr, p.ctx, srv.Name
	if next {
		p.status = fmt.Sprintf("enabling %s…", name)
	} else {
		p.status = fmt.Sprintf("disabling %s…", name)
	}
	return func() tea.Msg {
		if err := mgr.SetEnabled(name, next); err != nil {
			return mcpOpDoneMsg{status: fmt.Sprintf("could not change %s: %s", name, err.Error())}
		}
		status := fmt.Sprintf("disabled %s", name)
		if next {
			status = fmt.Sprintf("enabled %s", name)
		}
		c := mcpOpContext(baseCtx, 15*time.Second)
		defer c.cancel()
		return mcpOpDoneMsg{status: status, servers: mgr.Snapshot(c.ctx, false), hasList: true}
	}
}

func (p *MCPPanel) reconnectSelected() tea.Cmd {
	if p.mgr == nil {
		p.status = "MCP manager is not available"
		return nil
	}
	mgr, baseCtx := p.mgr, p.ctx
	srv, ok := p.Selected()
	if !ok {
		p.status = "probing MCP servers…"
		return func() tea.Msg {
			c := mcpOpContext(baseCtx, 15*time.Second)
			defer c.cancel()
			return mcpOpDoneMsg{
				status:  "probed MCP servers",
				servers: mgr.Snapshot(c.ctx, true),
				hasList: true,
			}
		}
	}
	name := srv.Name
	p.status = fmt.Sprintf("reconnecting %s…", name)
	return func() tea.Msg {
		c := mcpOpContext(baseCtx, 15*time.Second)
		err := mgr.Reconnect(c.ctx, name)
		c.cancel()
		status := fmt.Sprintf("connected to %s", name)
		if err != nil {
			status = fmt.Sprintf("probe %s failed: %s", name, err.Error())
		}
		sc := mcpOpContext(baseCtx, 15*time.Second)
		defer sc.cancel()
		return mcpOpDoneMsg{
			status:  status,
			servers: mgr.Snapshot(sc.ctx, false),
			hasList: true,
		}
	}
}

func (p *MCPPanel) enterApproveView() {
	srv, ok := p.Selected()
	if !ok {
		return
	}
	if srv.Scope != "project" {
		p.status = fmt.Sprintf("%s is a %s server (approval applies to project servers)", srv.Name, srv.Scope)
		return
	}
	p.view = mcpViewApprove
}

func (p *MCPPanel) applyProjectDecision(name string, approve bool) tea.Cmd {
	if p.mgr == nil {
		p.status = "MCP manager is not available"
		return nil
	}
	mgr, baseCtx := p.mgr, p.ctx
	if approve {
		p.status = fmt.Sprintf("approving project server %s…", name)
	} else {
		p.status = fmt.Sprintf("rejecting project server %s…", name)
	}
	return func() tea.Msg {
		if err := mgr.ApproveProjectServer(name, approve); err != nil {
			return mcpOpDoneMsg{status: fmt.Sprintf("approval update for %s failed: %s", name, err.Error())}
		}
		status := fmt.Sprintf("rejected project server %s", name)
		if approve {
			status = fmt.Sprintf("approved project server %s", name)
		}
		sc := mcpOpContext(baseCtx, 15*time.Second)
		defer sc.cancel()
		return mcpOpDoneMsg{
			status:  status,
			servers: mgr.Snapshot(sc.ctx, false),
			hasList: true,
		}
	}
}

func (p *MCPPanel) loginSelected() tea.Cmd {
	if p.mgr == nil {
		p.status = "MCP manager is not available"
		return nil
	}
	srv, ok := p.Selected()
	if !ok {
		return nil
	}
	if srv.Transport != "http" {
		p.status = fmt.Sprintf("%s uses stdio transport (OAuth applies to http servers)", srv.Name)
		return nil
	}
	mgr, baseCtx, name := p.mgr, p.ctx, srv.Name
	p.status = fmt.Sprintf("logging in to %s…", name)
	return func() tea.Msg {
		c := mcpOpContext(baseCtx, 2*time.Minute)
		msg, err := mgr.Login(c.ctx, name)
		c.cancel()
		if err != nil {
			return mcpOpDoneMsg{status: fmt.Sprintf("OAuth login for %s failed: %s", name, err.Error())}
		}
		sc := mcpOpContext(baseCtx, 15*time.Second)
		defer sc.cancel()
		return mcpOpDoneMsg{
			status:  msg,
			servers: mgr.Snapshot(sc.ctx, false),
			hasList: true,
		}
	}
}

func (p *MCPPanel) runDoctorView() tea.Cmd {
	if p.mgr == nil {
		p.status = "MCP manager is not available"
		return nil
	}
	mgr, baseCtx := p.mgr, p.ctx
	p.view = mcpViewDoctor
	p.scroll = 0
	p.status = "running doctor…"
	return func() tea.Msg {
		c := mcpOpContext(baseCtx, 30*time.Second)
		defer c.cancel()
		return mcpDoctorDoneMsg{checks: mgr.Doctor(c.ctx)}
	}
}

// View implements tea.Model, rendering the modal fitted to its configured size.
func (p *MCPPanel) View() string {
	return p.Render(p.w, p.h)
}

// Render formats the modal inside Gravity's shared rounded border frame at the
// requested width and height, keeping every line <= w cells and total lines <= h.
func (p *MCPPanel) Render(w, h int) string {
	if w < 24 {
		w = 80
	}
	if h < 6 {
		h = 24
	}
	maxBody := h - 2 // top and bottom border rules
	switch p.view {
	case mcpViewInspect:
		return p.renderInspect(w, maxBody)
	case mcpViewApprove:
		return p.renderApprove(w, maxBody)
	case mcpViewDoctor:
		return p.renderDoctor(w, maxBody)
	default:
		return p.renderList(w, maxBody)
	}
}

func (p *MCPPanel) renderList(w, maxBody int) string {
	totalTools, totalTokens := 0, 0
	for _, s := range p.servers {
		totalTools += s.ToolCount
		totalTokens += s.SchemaTokens
	}
	right := fmt.Sprintf("%d server(s)", len(p.servers))
	if totalTools > 0 {
		right = fmt.Sprintf("%d server(s) · %d tools · ~%s tok", len(p.servers), totalTools, formatCompactCount(totalTokens))
	}
	bottom := "enter tools · space toggle · r probe · a approve · l login · d doctor · esc close"
	if w < narrowWidth {
		bottom = "enter tools · space toggle · r probe · a trust · l login · d doctor · esc"
	}

	if len(p.servers) == 0 {
		rows := []string{
			p.st.dim.Render("no MCP servers configured"),
			p.st.dim.Render("run gty mcp add <name> --stdio <cmd> or --http <url>"),
		}
		if p.status != "" {
			rows = append(rows, "", p.st.text.Render(sanitizeMCPCell(p.status, max0(w-4))))
		}
		return p.boxed(w, "mcp servers", right, bottom, rows)
	}

	// Reserve lines for optional status footer so we always fit in maxBody.
	statusLines := 0
	if p.status != "" {
		statusLines = 2
	}
	listWindow := maxBody - statusLines
	if listWindow < 1 {
		listWindow = 1
	}

	start := 0
	if p.idx >= listWindow {
		start = p.idx - listWindow + 1
	}
	end := start + listWindow
	if end > len(p.servers) {
		end = len(p.servers)
	}

	narrow := w < narrowWidth
	rows := make([]string, 0, end-start+statusLines)
	for i := start; i < end; i++ {
		rows = append(rows, p.formatServerRow(p.servers[i], i == p.idx, narrow))
	}
	if p.status != "" {
		rows = append(rows, "", p.st.text.Render(sanitizeMCPCell(p.status, max0(w-4))))
	}
	if len(p.servers) > listWindow {
		bottom = fmt.Sprintf("%d/%d · %s", p.idx+1, len(p.servers), bottom)
	}
	return p.boxed(w, "mcp servers", right, bottom, rows)
}

func (p *MCPPanel) formatServerRow(s MCPServerStatus, selected, narrow bool) string {
	cursor := "  "
	nameStyle := p.st.text
	if selected {
		cursor = p.st.accent.Render("❯ ")
		nameStyle = p.st.strong
	}
	badge := p.renderBadge(s.State)
	name := sanitizeMCPCell(s.Name, 22)
	scope := sanitizeMCPCell(s.Scope, 8)
	transport := sanitizeMCPCell(s.Transport, 6)

	meta := fmt.Sprintf("[%s/%s]", scope, transport)
	metrics := fmt.Sprintf("%d tools", s.ToolCount)
	if s.SchemaTokens > 0 {
		metrics += fmt.Sprintf(" · ~%s tok", formatCompactCount(s.SchemaTokens))
	}
	if s.State == MCPStateConnected && s.Latency > 0 {
		metrics += fmt.Sprintf(" · %s", s.Latency.Round(time.Millisecond))
	}
	if s.NeedsAuth {
		metrics += " · auth required"
	}
	if narrow {
		return cursor + pad(badge, 13) + nameStyle.Render(pad(name, 16)) + p.st.dim.Render(meta+" "+metrics)
	}
	endpoint := sanitizeMCPCell(s.Endpoint, 42)
	line := cursor + pad(badge, 14) + nameStyle.Render(pad(name, 18)) + p.st.dim.Render(pad(meta, 16)) + p.st.text.Render(pad(metrics, 26))
	if endpoint != "" {
		line += p.st.dim.Render(endpoint)
	}
	return line
}

func (p *MCPPanel) renderBadge(state MCPServerState) string {
	switch state {
	case MCPStateConnected:
		g := "●"
		if p.ascii {
			g = "*"
		}
		return p.st.ok.Render(g + " connected")
	case MCPStatePending:
		g := "⏸"
		if p.ascii {
			g = "||"
		}
		return p.st.warn.Render(g + " pending")
	case MCPStateDisabled:
		g := "⊘"
		if p.ascii {
			g = "-"
		}
		return p.st.dim.Render(g + " disabled")
	case MCPStateError:
		g := "✗"
		if p.ascii {
			g = "[x]"
		}
		return p.st.danger.Render(g + " error")
	default:
		g := "○"
		if p.ascii {
			g = "o"
		}
		return p.st.dim.Render(g + " idle")
	}
}

func (p *MCPPanel) renderInspect(w, maxBody int) string {
	srv, ok := p.Selected()
	if !ok {
		return p.renderList(w, maxBody)
	}
	title := "mcp · " + sanitizeMCPCell(srv.Name, 30)
	right := fmt.Sprintf("%d tools · ~%s tok", srv.ToolCount, formatCompactCount(srv.SchemaTokens))
	bottom := "↑↓ scroll · r probe · esc back"

	var all []string
	all = append(all,
		p.st.strong.Render("status:    ")+p.renderBadge(srv.State),
		p.st.strong.Render("scope:     ")+p.st.text.Render(sanitizeMCPCell(srv.Scope, 20)+" ("+sanitizeMCPCell(srv.Transport, 10)+")"),
		p.st.strong.Render("endpoint:  ")+p.st.text.Render(sanitizeMCPCell(srv.Endpoint, max0(w-16))),
	)
	if srv.Latency > 0 {
		all = append(all, p.st.strong.Render("latency:   ")+p.st.text.Render(srv.Latency.Round(time.Millisecond).String()))
	}
	if srv.NeedsAuth {
		all = append(all, p.st.strong.Render("auth:      ")+p.st.warn.Render("sign-in required (press l from list)"))
	}
	if srv.PendingApproval {
		all = append(all, p.st.strong.Render("trust:     ")+p.st.warn.Render("pending project approval (press a from list)"))
	}
	if srv.LastError != "" {
		all = append(all, p.st.strong.Render("error:     ")+p.st.danger.Render(sanitizeMCPCell(srv.LastError, max0(w-16))))
	}
	all = append(all, "", p.st.accent.Render(fmt.Sprintf("tools (%d · ~%d schema tokens)", srv.ToolCount, srv.SchemaTokens)))
	if len(srv.Tools) == 0 {
		all = append(all, p.st.dim.Render("  no tools discovered yet (press r to probe)"))
	} else {
		for _, t := range srv.Tools {
			all = append(all, "  "+p.st.text.Render(sanitizeMCPCell(t, max0(w-8))))
		}
	}

	rows := sliceWindow(all, &p.scroll, maxBody)
	if len(all) > maxBody {
		bottom = fmt.Sprintf("%d/%d · %s", p.scroll+1, len(all), bottom)
	}
	return p.boxed(w, title, right, bottom, rows)
}

func (p *MCPPanel) renderApprove(w, maxBody int) string {
	srv, ok := p.Selected()
	if !ok {
		return p.renderList(w, maxBody)
	}
	rows := []string{
		p.st.warn.Render("Review project MCP server before allowing execution"),
		"",
		p.st.strong.Render("server:    ") + p.st.text.Render(sanitizeMCPCell(srv.Name, 40)),
		p.st.strong.Render("transport: ") + p.st.text.Render(sanitizeMCPCell(srv.Transport, 16)),
		p.st.strong.Render("endpoint:  ") + p.st.text.Render(sanitizeMCPCell(srv.Endpoint, max0(w-16))),
		"",
		p.st.dim.Render("Approval is pinned to this server's SHA-256 config hash."),
		p.st.dim.Render("Any later edit in .mcp.json or .gravity/mcp.json revokes trust."),
	}
	if len(rows) > maxBody {
		rows = rows[:maxBody]
	}
	return p.boxed(w, "project trust", "MCP-3", "y approve · n reject · esc cancel", rows)
}

func (p *MCPPanel) renderDoctor(w, maxBody int) string {
	title := "mcp doctor"
	okCount, warnCount, failCount := 0, 0, 0
	for _, c := range p.doctor {
		switch c.Status {
		case DoctorOK:
			okCount++
		case DoctorWarn:
			warnCount++
		case DoctorFail:
			failCount++
		}
	}
	right := fmt.Sprintf("%d ok · %d warn · %d fail", okCount, warnCount, failCount)
	bottom := "↑↓ scroll · r re-run · esc back"

	var all []string
	if len(p.doctor) == 0 {
		all = append(all, p.st.dim.Render("no doctor checks returned"))
	}
	for _, c := range p.doctor {
		badge := p.renderDoctorBadge(c.Status)
		all = append(all, pad(badge, 8)+p.st.strong.Render(pad(sanitizeMCPCell(c.Name, 18), 18))+p.st.text.Render(sanitizeMCPCell(c.Summary, max0(w-32))))
		if c.Fix != "" {
			all = append(all, p.st.dim.Render("        fix: "+sanitizeMCPCell(c.Fix, max0(w-18))))
		}
	}
	rows := sliceWindow(all, &p.scroll, maxBody)
	if len(all) > maxBody {
		bottom = fmt.Sprintf("%d/%d · %s", p.scroll+1, len(all), bottom)
	}
	return p.boxed(w, title, right, bottom, rows)
}

func (p *MCPPanel) renderDoctorBadge(st DoctorStatus) string {
	switch st {
	case DoctorOK:
		if p.ascii {
			return p.st.ok.Render("[ok]")
		}
		return p.st.ok.Render("✓ ok")
	case DoctorWarn:
		if p.ascii {
			return p.st.warn.Render("[!]")
		}
		return p.st.warn.Render("! warn")
	default:
		if p.ascii {
			return p.st.danger.Render("[x]")
		}
		return p.st.danger.Render("✗ fail")
	}
}

func sliceWindow(all []string, scroll *int, maxBody int) []string {
	if maxBody < 1 {
		maxBody = 1
	}
	if len(all) <= maxBody {
		*scroll = 0
		return all
	}
	maxScroll := len(all) - maxBody
	if *scroll < 0 {
		*scroll = 0
	}
	if *scroll > maxScroll {
		*scroll = maxScroll
	}
	return all[*scroll : *scroll+maxBody]
}

// boxed draws Gravity's full-width rounded panel frame matching chrome.go.
func (p *MCPPanel) boxed(w int, title, right, bottom string, body []string) string {
	inner := w - 4
	if inner < 4 {
		inner = 4
	}
	border := p.st.accent
	t := ""
	if title != "" {
		t = " " + sanitizeMCPCell(title, max0(w-8)) + " "
	}
	r := ""
	if right != "" {
		r = " " + sanitizeMCPCell(right, max0(w-8)) + " "
	}
	b := ""
	if bottom != "" {
		b = " " + sanitizeMCPCell(bottom, max0(w-6)) + " "
	}
	topFill := w - 3 - lipgloss.Width(t) - lipgloss.Width(r) - 1
	if topFill < 1 {
		r = ""
		topFill = w - 3 - lipgloss.Width(t) - 1
	}
	if topFill < 0 {
		topFill = 0
	}
	out := make([]string, 0, len(body)+2)
	out = append(out, border.Render("╭─")+p.st.accent.Render(t)+border.Render(strings.Repeat("─", topFill))+
		p.st.dim.Render(r)+border.Render("─╮"))
	for _, line := range body {
		if lipgloss.Width(line) > inner {
			line = ansi.Truncate(line, inner, "…")
		}
		out = append(out, border.Render("│ ")+line+strings.Repeat(" ", max0(inner-lipgloss.Width(line)))+border.Render(" │"))
	}
	botFill := w - 2 - lipgloss.Width(b) - 1
	if botFill < 0 {
		b = ansi.Truncate(b, max0(w-3), "…")
		botFill = max0(w - 2 - lipgloss.Width(b) - 1)
	}
	out = append(out, border.Render("╰"+strings.Repeat("─", botFill))+p.st.dim.Render(b)+border.Render("─╯"))
	return strings.Join(out, "\n")
}

func sanitizeMCPCell(s string, max int) string {
	return sanitizeCell(s, max)
}

func formatCompactCount(n int) string {
	if n >= 1000 {
		return fmt.Sprintf("%.1fk", float64(n)/1000.0)
	}
	return fmt.Sprintf("%d", n)
}
