package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fledgeling-co/gravity/internal/theme"
)

// Extension management view (§15.2, EXT-10).
//
// The /plugins modal provides 4 keyboard-first tabs matching agy-plugins:
//   1 Explore Catalog   — search across registered marketplaces, install/uninstall, inspect
//   2 Marketplaces      — registered marketplaces, pull updates, toggle auto-update
//   3 Installed         — installed plugins (enable/disable/uninstall/details) & discovered skills
//   4 Doctor            — health diagnostics with one-key auto-repair (`f`)
//
// The TUI stays decoupled from internal/plugins: callers pass either a v1
// ExtensionManager (preserved for backwards compatibility) or a full
// ExtensionManagerV2 (directly via WithExtensionsV2 or automatically via a
// manager implementing V2() ExtensionManagerV2).

// ExtRow is one listed extension (a marketplace, plugin or skill).
type ExtRow struct {
	Name   string
	Detail string
}

type pluginsTab int

const (
	tabExplore pluginsTab = iota
	tabMarketplaces
	tabInstalled
	tabDoctor
)

// ExtensionSnapshot is the current extension state the panel renders, plus
// unexported value-semantic UI state for the 4-tab modal (keeping Model in
// app.go unchanged).
type ExtensionSnapshot struct {
	Marketplaces []ExtRow
	Plugins      []ExtRow
	Skills       []ExtRow
	AutoUpdate   bool

	tab          pluginsTab
	cursor       int
	search       string
	searching    bool
	catalog      []CatalogEntry
	doctor       []DoctorCheck
	doctorLoaded bool
	detail       *PluginDetails
	detailScroll int
}

// ExtensionManager is the v1 plugin/marketplace/skill management contract kept
// intact so existing callers and tests compile untouched.
type ExtensionManager interface {
	// Snapshot returns the current state to render.
	Snapshot() ExtensionSnapshot
	// UpdateAll pulls every git-backed marketplace; the string is a status line.
	UpdateAll() (string, error)
	// ToggleAutoUpdate flips auto-update-on-start and returns the new state.
	ToggleAutoUpdate() (bool, error)
}

// extV2Provider lets a v1 ExtensionManager (such as cmd/gty's extManager) expose
// full ExtensionManagerV2 capabilities without changing Model or main.go.
type extV2Provider interface {
	V2() ExtensionManagerV2
}

// extV2Bridge adapts a standalone ExtensionManagerV2 into Model.ext.
type extV2Bridge struct {
	v2 ExtensionManagerV2
}

func (b extV2Bridge) Snapshot() ExtensionSnapshot { return b.v2.Snapshot() }
func (b extV2Bridge) UpdateAll() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	return b.v2.UpdateAll(ctx)
}
func (b extV2Bridge) ToggleAutoUpdate() (bool, error) { return b.v2.ToggleAutoUpdate() }
func (b extV2Bridge) V2() ExtensionManagerV2          { return b.v2 }

// WithExtensions wires the extension manager that the /plugins panel drives.
func WithExtensions(m ExtensionManager) Option {
	return func(mod *Model) { mod.ext = m }
}

// WithExtensionsV2 wires a full Phase 0 ExtensionManagerV2 for the 4-tab
// /plugins modal (EXT-10).
func WithExtensionsV2(m ExtensionManagerV2) Option {
	return func(mod *Model) {
		if m == nil {
			mod.ext = nil
			return
		}
		mod.ext = extV2Bridge{v2: m}
	}
}

func (m Model) extV2() ExtensionManagerV2 {
	if m.ext == nil {
		return nil
	}
	if p, ok := m.ext.(extV2Provider); ok {
		return p.V2()
	}
	return nil
}

// enterPlugins switches to the management panel, taking a fresh snapshot.
func (m Model) enterPlugins() (tea.Model, tea.Cmd) {
	return m.enterPluginsTab(tabExplore)
}

// enterPluginsTab opens the /plugins modal directly on the requested tab
// (e.g. tabInstalled for /skills, tabMarketplaces for /marketplaces).
func (m Model) enterPluginsTab(tab pluginsTab) (tea.Model, tea.Cmd) {
	if m.ext == nil {
		m.note("plugin management is not available in this session")
		return m, nil
	}
	m.phase = phasePlugins
	m.extStatus = ""
	snap := m.ext.Snapshot()
	snap.tab = tab
	snap.cursor = 0
	snap.search = ""
	snap.searching = false
	snap.detail = nil
	snap.detailScroll = 0
	if v2 := m.extV2(); v2 != nil {
		snap.catalog = v2.SearchCatalog("")
	}
	m.extSnap = snap
	return m, nil
}

// refreshExt preserves active tab, filter, and cursor while pulling fresh state
// from the manager.
func (m *Model) refreshExt(reloadDoctor bool) {
	if m.ext == nil {
		return
	}
	prev := m.extSnap
	next := m.ext.Snapshot()
	next.tab = prev.tab
	next.cursor = prev.cursor
	next.search = prev.search
	next.searching = prev.searching
	next.doctor = prev.doctor
	next.doctorLoaded = prev.doctorLoaded
	next.detail = prev.detail
	next.detailScroll = prev.detailScroll
	if v2 := m.extV2(); v2 != nil {
		next.catalog = v2.SearchCatalog(next.search)
		if reloadDoctor || (next.tab == tabDoctor && !next.doctorLoaded) {
			if checks, err := v2.Doctor(false); err == nil {
				next.doctor = checks
				next.doctorLoaded = true
			} else {
				m.extStatus = "doctor check failed: " + err.Error()
			}
		}
		if next.detail != nil {
			if refreshed, err := v2.Details(next.detail.Name + "@" + next.detail.Marketplace); err == nil {
				cp := refreshed
				next.detail = &cp
			}
		}
	}
	m.extSnap = next
	m.clampExtCursor()
}

func (m *Model) clampExtCursor() {
	n := m.activeTabLen()
	if n == 0 {
		m.extSnap.cursor = 0
		return
	}
	if m.extSnap.cursor < 0 {
		m.extSnap.cursor = 0
	}
	if m.extSnap.cursor >= n {
		m.extSnap.cursor = n - 1
	}
}

func (m Model) activeTabLen() int {
	switch m.extSnap.tab {
	case tabExplore:
		if m.extV2() != nil {
			return len(m.extSnap.catalog)
		}
		return len(m.filteredExtRows(m.extSnap.Plugins))
	case tabMarketplaces:
		return len(m.filteredExtRows(m.extSnap.Marketplaces))
	case tabInstalled:
		if m.extV2() != nil {
			return len(m.installedCatalogEntries())
		}
		return len(m.filteredExtRows(m.extSnap.Plugins))
	case tabDoctor:
		return len(m.extSnap.doctor)
	default:
		return 0
	}
}

func (m Model) installedCatalogEntries() []CatalogEntry {
	var out []CatalogEntry
	for _, e := range m.extSnap.catalog {
		if e.Installed {
			out = append(out, e)
		}
	}
	return out
}

func (m Model) filteredExtRows(rows []ExtRow) []ExtRow {
	words := strings.Fields(strings.ToLower(strings.TrimSpace(m.extSnap.search)))
	if len(words) == 0 {
		return rows
	}
	var out []ExtRow
	for _, r := range rows {
		hay := strings.ToLower(r.Name + " " + r.Detail)
		ok := true
		for _, w := range words {
			if !strings.Contains(hay, w) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, r)
		}
	}
	return out
}

// handlePluginsKey handles keyboard navigation and actions in the 4-tab
// /plugins modal (EXT-10).
func (m Model) handlePluginsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// 1. Search input mode: printable runes edit the live query.
	if m.extSnap.searching {
		return m.handlePluginsSearchKey(msg)
	}

	// 2. Details + changelog drawer mode.
	if m.extSnap.detail != nil {
		return m.handlePluginsDetailKey(msg)
	}

	// 3. Normal tab list navigation & actions.
	switch msg.Type {
	case tea.KeyEsc:
		if m.extSnap.search != "" {
			m.extSnap.search = ""
			m.extSnap.cursor = 0
			m.refreshExt(false)
			return m, nil
		}
		m.phase = phaseFirstRun
		return m, nil
	case tea.KeyUp:
		if n := m.activeTabLen(); n > 0 {
			m.extSnap.cursor = (m.extSnap.cursor - 1 + n) % n
		}
		return m, nil
	case tea.KeyDown:
		if n := m.activeTabLen(); n > 0 {
			m.extSnap.cursor = (m.extSnap.cursor + 1) % n
		}
		return m, nil
	case tea.KeyTab, tea.KeyRight:
		m.switchPluginsTab((m.extSnap.tab + 1) % 4)
		return m, nil
	case tea.KeyShiftTab, tea.KeyLeft:
		m.switchPluginsTab((m.extSnap.tab + 3) % 4)
		return m, nil
	case tea.KeyEnter:
		m.openSelectedDetails()
		return m, nil
	case tea.KeySpace:
		return m, m.toggleInstallSelected()
	case tea.KeyRunes:
		if len(msg.Runes) != 1 {
			return m, nil
		}
		switch msg.Runes[0] {
		case 'q':
			m.phase = phaseFirstRun
			return m, nil
		case '1':
			m.switchPluginsTab(tabExplore)
			return m, nil
		case '2':
			m.switchPluginsTab(tabMarketplaces)
			return m, nil
		case '3':
			m.switchPluginsTab(tabInstalled)
			return m, nil
		case '4':
			m.switchPluginsTab(tabDoctor)
			return m, nil
		case '/':
			if m.extSnap.tab != tabDoctor {
				m.extSnap.searching = true
				m.extSnap.cursor = 0
			}
			return m, nil
		case 'j':
			if n := m.activeTabLen(); n > 0 {
				m.extSnap.cursor = (m.extSnap.cursor + 1) % n
			}
			return m, nil
		case 'k':
			if n := m.activeTabLen(); n > 0 {
				m.extSnap.cursor = (m.extSnap.cursor - 1 + n) % n
			}
			return m, nil
		case 'i', ' ':
			return m, m.toggleInstallSelected()
		case 'e':
			m.toggleEnableSelected()
			return m, nil
		case 'u':
			return m, m.runExtUpdate()
		case 'a':
			m.runExtToggleAuto()
			return m, nil
		case 'f':
			return m, m.runExtDoctorFix()
		case 'r':
			m.refreshExt(m.extSnap.tab == tabDoctor)
			m.extStatus = "refreshed"
			return m, nil
		}
	}
	return m, nil
}

func (m Model) handlePluginsSearchKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		m.extSnap.searching = false
		m.extSnap.search = ""
		m.extSnap.cursor = 0
		m.refreshExt(false)
		return m, nil
	case tea.KeyEnter:
		m.extSnap.searching = false
		return m, nil
	case tea.KeyUp:
		if n := m.activeTabLen(); n > 0 {
			m.extSnap.cursor = (m.extSnap.cursor - 1 + n) % n
		}
		return m, nil
	case tea.KeyDown:
		if n := m.activeTabLen(); n > 0 {
			m.extSnap.cursor = (m.extSnap.cursor + 1) % n
		}
		return m, nil
	case tea.KeyBackspace, tea.KeyDelete:
		if r := []rune(m.extSnap.search); len(r) > 0 {
			m.extSnap.search = string(r[:len(r)-1])
		}
		m.extSnap.cursor = 0
		m.refreshExt(false)
		return m, nil
	case tea.KeySpace:
		m.extSnap.search += " "
		m.extSnap.cursor = 0
		m.refreshExt(false)
		return m, nil
	case tea.KeyRunes:
		m.extSnap.search += string(msg.Runes)
		m.extSnap.cursor = 0
		m.refreshExt(false)
		return m, nil
	}
	return m, nil
}

func (m Model) handlePluginsDetailKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc, tea.KeyBackspace, tea.KeyDelete:
		m.extSnap.detail = nil
		m.extSnap.detailScroll = 0
		return m, nil
	case tea.KeyEnter:
		m.extSnap.detail = nil
		m.extSnap.detailScroll = 0
		return m, nil
	case tea.KeyUp:
		if m.extSnap.detailScroll > 0 {
			m.extSnap.detailScroll--
		}
		return m, nil
	case tea.KeyDown:
		m.extSnap.detailScroll++
		return m, nil
	case tea.KeySpace:
		return m, m.toggleInstallDetail()
	case tea.KeyRunes:
		if len(msg.Runes) != 1 {
			return m, nil
		}
		switch msg.Runes[0] {
		case 'q':
			m.extSnap.detail = nil
			m.extSnap.detailScroll = 0
			return m, nil
		case 'j':
			m.extSnap.detailScroll++
			return m, nil
		case 'k':
			if m.extSnap.detailScroll > 0 {
				m.extSnap.detailScroll--
			}
			return m, nil
		case 'i', ' ':
			return m, m.toggleInstallDetail()
		case 'e':
			m.toggleEnableDetail()
			return m, nil
		}
	}
	return m, nil
}

func (m *Model) switchPluginsTab(tab pluginsTab) {
	m.extSnap.tab = tab
	m.extSnap.cursor = 0
	m.extSnap.detail = nil
	m.extSnap.detailScroll = 0
	if tab == tabDoctor {
		m.extSnap.searching = false
		if v2 := m.extV2(); v2 != nil && !m.extSnap.doctorLoaded {
			checks, err := v2.Doctor(false)
			if err != nil {
				m.extStatus = "doctor check failed: " + err.Error()
			} else {
				m.extSnap.doctor = checks
				m.extSnap.doctorLoaded = true
			}
		}
	}
	m.clampExtCursor()
}

func (m Model) selectedCatalogEntry() (CatalogEntry, bool) {
	switch m.extSnap.tab {
	case tabExplore:
		if len(m.extSnap.catalog) == 0 || m.extSnap.cursor >= len(m.extSnap.catalog) {
			return CatalogEntry{}, false
		}
		return m.extSnap.catalog[m.extSnap.cursor], true
	case tabInstalled:
		list := m.installedCatalogEntries()
		if len(list) == 0 || m.extSnap.cursor >= len(list) {
			return CatalogEntry{}, false
		}
		return list[m.extSnap.cursor], true
	default:
		return CatalogEntry{}, false
	}
}

func (m *Model) openSelectedDetails() {
	v2 := m.extV2()
	if v2 == nil {
		return
	}
	entry, ok := m.selectedCatalogEntry()
	if !ok {
		return
	}
	ref := entry.Ref
	if ref == "" {
		ref = entry.Name
	}
	d, err := v2.Details(ref)
	if err != nil {
		m.extStatus = "could not load details: " + err.Error()
		return
	}
	m.extSnap.detail = &d
	m.extSnap.detailScroll = 0
}

func catalogEntryRef(e CatalogEntry) string {
	if e.Ref != "" {
		return e.Ref
	}
	if e.Marketplace != "" {
		return e.Name + "@" + e.Marketplace
	}
	return e.Name
}

func pluginDetailRef(d *PluginDetails) string {
	if d.Marketplace != "" {
		return d.Name + "@" + d.Marketplace
	}
	return d.Name
}

// extOpDoneMsg delivers the outcome of an asynchronous /plugins operation
// (Install, Uninstall, UpdateAll, Doctor repair) back to Model.Update.
type extOpDoneMsg struct {
	status       string
	reloadDoctor bool
	doctor       []DoctorCheck
	hasDoctor    bool
}

func (m *Model) toggleInstallSelected() tea.Cmd {
	v2 := m.extV2()
	if v2 == nil {
		return nil
	}
	entry, ok := m.selectedCatalogEntry()
	if !ok {
		return nil
	}
	ref := catalogEntryRef(entry)
	installed := entry.Installed
	if installed {
		m.extStatus = "uninstalling " + ref + "…"
	} else {
		m.extStatus = "installing " + ref + "…"
	}
	return func() tea.Msg {
		if installed {
			if err := v2.Uninstall(ref); err != nil {
				return extOpDoneMsg{status: "uninstall failed: " + err.Error()}
			}
			return extOpDoneMsg{status: "uninstalled " + ref}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		msg, err := v2.Install(ctx, ref)
		if err != nil {
			return extOpDoneMsg{status: "install failed: " + err.Error()}
		}
		return extOpDoneMsg{status: msg}
	}
}

func (m *Model) toggleEnableSelected() {
	v2 := m.extV2()
	if v2 == nil {
		return
	}
	entry, ok := m.selectedCatalogEntry()
	if !ok || !entry.Installed {
		return
	}
	ref := catalogEntryRef(entry)
	next := !entry.Enabled
	if err := v2.SetEnabled(ref, next); err != nil {
		m.extStatus = "could not update plugin state: " + err.Error()
	} else if next {
		m.extStatus = "enabled " + ref
	} else {
		m.extStatus = "disabled " + ref
	}
	m.refreshExt(false)
}

func (m *Model) toggleInstallDetail() tea.Cmd {
	v2 := m.extV2()
	d := m.extSnap.detail
	if v2 == nil || d == nil {
		return nil
	}
	ref := pluginDetailRef(d)
	installed := d.Installed
	if installed {
		m.extStatus = "uninstalling " + ref + "…"
	} else {
		m.extStatus = "installing " + ref + "…"
	}
	return func() tea.Msg {
		if installed {
			if err := v2.Uninstall(ref); err != nil {
				return extOpDoneMsg{status: "uninstall failed: " + err.Error()}
			}
			return extOpDoneMsg{status: "uninstalled " + ref}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		msg, err := v2.Install(ctx, ref)
		if err != nil {
			return extOpDoneMsg{status: "install failed: " + err.Error()}
		}
		return extOpDoneMsg{status: msg}
	}
}

func (m *Model) toggleEnableDetail() {
	v2 := m.extV2()
	d := m.extSnap.detail
	if v2 == nil || d == nil || !d.Installed {
		return
	}
	ref := pluginDetailRef(d)
	next := !d.Enabled
	if err := v2.SetEnabled(ref, next); err != nil {
		m.extStatus = "could not update plugin state: " + err.Error()
	} else if next {
		m.extStatus = "enabled " + ref
	} else {
		m.extStatus = "disabled " + ref
	}
	m.refreshExt(false)
}

func (m *Model) runExtUpdate() tea.Cmd {
	v2 := m.extV2()
	ext := m.ext
	if v2 == nil && ext == nil {
		return nil
	}
	reloadDoc := m.extSnap.tab == tabDoctor
	m.extStatus = "updating marketplaces…"
	return func() tea.Msg {
		var status string
		var err error
		if v2 != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
			defer cancel()
			status, err = v2.UpdateAll(ctx)
		} else {
			status, err = ext.UpdateAll()
		}
		if err != nil {
			return extOpDoneMsg{status: "update failed: " + err.Error(), reloadDoctor: reloadDoc}
		}
		return extOpDoneMsg{status: status, reloadDoctor: reloadDoc}
	}
}

func (m *Model) runExtToggleAuto() {
	var on bool
	var err error
	if v2 := m.extV2(); v2 != nil {
		on, err = v2.ToggleAutoUpdate()
	} else {
		on, err = m.ext.ToggleAutoUpdate()
	}
	if err != nil {
		m.extStatus = "could not change auto-update: " + err.Error()
	} else {
		m.extStatus = fmt.Sprintf("auto-update %v", on)
	}
	m.refreshExt(false)
}

func (m *Model) runExtDoctorFix() tea.Cmd {
	v2 := m.extV2()
	if v2 == nil {
		return nil
	}
	m.extSnap.tab = tabDoctor
	m.extStatus = "running doctor fix…"
	return func() tea.Msg {
		checks, err := v2.Doctor(true)
		if err != nil {
			return extOpDoneMsg{status: "doctor fix failed: " + err.Error()}
		}
		fixed, failing := 0, 0
		for _, c := range checks {
			if c.Fixed {
				fixed++
			}
			if c.Status == DoctorFail {
				failing++
			}
		}
		return extOpDoneMsg{
			status:    fmt.Sprintf("doctor finished: %d fixed, %d remaining issue(s)", fixed, failing),
			doctor:    checks,
			hasDoctor: true,
		}
	}
}

// semanticStyle returns a WCAG-AA verified foreground style for ok/warn/fail
// states, degrading cleanly to plain styling under NO_COLOR.
func (m Model) semanticStyle(kind DoctorStatus) lipgloss.Style {
	if m.caps.NoColor {
		return lipgloss.NewStyle()
	}
	light := !lipgloss.HasDarkBackground()
	switch kind {
	case DoctorOK:
		if light {
			return lipgloss.NewStyle().Foreground(theme.LightOK.Lip())
		}
		return lipgloss.NewStyle().Foreground(theme.OK.Lip())
	case DoctorWarn:
		if light {
			return lipgloss.NewStyle().Foreground(theme.LightWarn.Lip())
		}
		return lipgloss.NewStyle().Foreground(theme.Warn.Lip())
	case DoctorFail:
		if light {
			return lipgloss.NewStyle().Foreground(theme.LightDanger.Lip())
		}
		return lipgloss.NewStyle().Foreground(theme.Danger.Lip())
	default:
		return m.st.Text
	}
}

// extListBudget computes the maximum body rows for list views so the modal
// fits cleanly within 80×24 terminals alongside the input box and keybar.
func (m Model) extListBudget() int {
	if m.h <= 0 {
		return 8
	}
	// Reserve: input box (3) + keybar (1) + panel borders (2) + tab bar (1) +
	// optional search/status lines (3) + breathing room (2) = 12 rows.
	budget := m.h - 12
	if budget < 4 {
		return 4
	}
	if budget > 12 {
		return 12
	}
	return budget
}

// viewPlugins renders the 4-tab extension management modal above the input.
func (m Model) viewPlugins() string {
	auto := "auto-update off"
	if m.extSnap.AutoUpdate {
		auto = "auto-update on"
	}

	if m.extSnap.detail != nil {
		return m.viewPluginDetail(auto)
	}

	var rows []string
	rows = append(rows, m.renderPluginsTabBar())
	if m.extV2() != nil {
		rows = append(rows, m.st.Dim.Render(fmt.Sprintf("  %d marketplaces · %d plugins · %d skills",
			len(m.extSnap.Marketplaces), len(m.extSnap.Plugins), len(m.extSnap.Skills))))
	}

	if m.extSnap.tab != tabDoctor && (m.extSnap.searching || m.extSnap.search != "") {
		q := sanitizeCell(m.extSnap.search, 60)
		if m.extSnap.searching {
			rows = append(rows, m.st.Accent.Render("/ ")+m.st.Strong.Render(q)+m.st.Accent.Render("▏")+m.st.Dim.Render("  esc clear"))
		} else {
			rows = append(rows, m.st.Dim.Render("filter: ")+m.st.Text.Render(q)+m.st.Dim.Render("  / edit · esc clear"))
		}
	}

	switch m.extSnap.tab {
	case tabExplore:
		rows = append(rows, m.renderExploreTab()...)
	case tabMarketplaces:
		rows = append(rows, m.renderMarketplacesTab()...)
	case tabInstalled:
		rows = append(rows, m.renderInstalledTab()...)
	case tabDoctor:
		rows = append(rows, m.renderDoctorTab()...)
	}

	if m.extStatus != "" {
		rows = append(rows, m.st.Text.Render(sanitizeCell(m.extStatus, 180)))
	}

	return m.panel("plugins", auto, m.pluginsFooterHint(), rows)
}

func (m Model) renderPluginsTabBar() string {
	tabs := []struct {
		id    pluginsTab
		label string
	}{
		{tabExplore, "1 Explore"},
		{tabMarketplaces, "2 Marketplaces"},
		{tabInstalled, "3 Installed"},
		{tabDoctor, "4 Doctor"},
	}
	narrow := m.width() < narrowWidth
	if narrow {
		tabs[1].label = "2 Markets"
	}
	parts := make([]string, 0, len(tabs))
	for _, t := range tabs {
		if t.id == m.extSnap.tab {
			parts = append(parts, m.st.Accent.Render("["+t.label+"]"))
		} else {
			parts = append(parts, m.st.Dim.Render(" "+t.label+" "))
		}
	}
	return strings.Join(parts, " ")
}

func (m Model) pluginsFooterHint() string {
	narrow := m.width() < narrowWidth
	if m.extV2() == nil {
		if narrow {
			return "1-4 tabs · u update · a auto · esc back"
		}
		return "1-4 tabs · u update · a auto-update · r refresh · esc back"
	}
	switch m.extSnap.tab {
	case tabExplore:
		if narrow {
			return "/ search · space/i toggle · e on/off · enter info · esc"
		}
		return "/ search · space/i install · e enable · enter details · u update · esc back"
	case tabMarketplaces:
		if narrow {
			return "/ filter · u update · a auto · esc back"
		}
		return "/ filter · u update · a auto-update · r refresh · esc back"
	case tabInstalled:
		if narrow {
			return "/ filter · e on/off · space/i remove · enter info · esc"
		}
		return "/ filter · e enable/disable · space/i uninstall · enter details · u update · esc"
	case tabDoctor:
		if narrow {
			return "f fix issues · r recheck · esc back"
		}
		return "f auto-fix · r recheck · u update · esc back"
	default:
		return "1-4 tabs · esc back"
	}
}

func (m Model) renderExploreTab() []string {
	// v1-only ExtensionManager fallback: show the combined overview so existing
	// callers (including app_e2e_test.go) render all snapshot sections directly.
	if m.extV2() == nil {
		return m.renderV1Overview()
	}

	entries := m.extSnap.catalog
	if len(entries) == 0 {
		if m.extSnap.search != "" {
			return []string{m.st.Dim.Render("  no catalog plugins match — press esc to clear filter")}
		}
		return []string{m.st.Dim.Render("  no marketplace plugins found — gty marketplace add <git-url-or-path>")}
	}
	return m.renderCatalogWindow(entries)
}

func (m Model) renderV1Overview() []string {
	var rows []string
	section := func(title string, items []ExtRow, empty string) {
		rows = append(rows, m.st.Accent.Render(title))
		if len(items) == 0 {
			rows = append(rows, m.st.Dim.Render("  "+empty))
			return
		}
		for _, r := range items {
			line := "  " + m.st.Text.Render(sanitizeCell(r.Name, 40))
			if r.Detail != "" {
				line += m.st.Dim.Render("  " + sanitizeCell(r.Detail, 90))
			}
			rows = append(rows, line)
		}
	}
	section("marketplaces", m.extSnap.Marketplaces, "none added — gty marketplace add <git-url-or-path>")
	section("plugins", m.extSnap.Plugins, "none installed — gty plugin install <name>@<marketplace>")
	section("skills", m.extSnap.Skills, "none found")
	return rows
}

func (m Model) renderMarketplacesTab() []string {
	items := m.filteredExtRows(m.extSnap.Marketplaces)
	if len(items) == 0 {
		if m.extSnap.search != "" {
			return []string{m.st.Dim.Render("  no marketplaces match filter")}
		}
		return []string{m.st.Dim.Render("  no marketplaces added — gty marketplace add <git-url-or-path>")}
	}
	start, end := listWindow(m.extSnap.cursor, len(items), m.extListBudget())
	rows := make([]string, 0, end-start+1)
	for i := start; i < end; i++ {
		r := items[i]
		name := sanitizeCell(r.Name, 32)
		detail := sanitizeCell(r.Detail, 80)
		if i == m.extSnap.cursor {
			rows = append(rows, m.st.Accent.Render("❯ ")+m.st.Strong.Render(name)+"  "+m.st.Text.Render(detail))
		} else {
			rows = append(rows, "  "+m.st.Text.Render(name)+"  "+m.st.Dim.Render(detail))
		}
	}
	if len(items) > end-start {
		rows = append(rows, m.st.Dim.Render(fmt.Sprintf("  %d/%d marketplaces", m.extSnap.cursor+1, len(items))))
	}
	return rows
}

func (m Model) renderInstalledTab() []string {
	var rows []string
	if m.extV2() != nil {
		installed := m.installedCatalogEntries()
		if len(installed) == 0 {
			rows = append(rows, m.st.Dim.Render("  no plugins installed — press 1 to explore marketplaces"))
		} else {
			budget := m.extListBudget()
			if len(m.extSnap.Skills) > 0 && budget > 4 {
				budget -= 2
			}
			rows = append(rows, m.renderCatalogWindowWithBudget(installed, budget)...)
		}
	} else {
		items := m.filteredExtRows(m.extSnap.Plugins)
		if len(items) == 0 {
			rows = append(rows, m.st.Dim.Render("  none installed — gty plugin install <name>@<marketplace>"))
		} else {
			start, end := listWindow(m.extSnap.cursor, len(items), m.extListBudget())
			for i := start; i < end; i++ {
				r := items[i]
				if i == m.extSnap.cursor {
					rows = append(rows, m.st.Accent.Render("❯ ")+m.st.Strong.Render(sanitizeCell(r.Name, 32))+"  "+m.st.Text.Render(sanitizeCell(r.Detail, 80)))
				} else {
					rows = append(rows, "  "+m.st.Text.Render(sanitizeCell(r.Name, 32))+"  "+m.st.Dim.Render(sanitizeCell(r.Detail, 80)))
				}
			}
		}
	}

	if len(m.extSnap.Skills) > 0 {
		names := make([]string, 0, len(m.extSnap.Skills))
		for _, s := range m.extSnap.Skills {
			names = append(names, sanitizeCell(s.Name, 30))
		}
		rows = append(rows, m.st.Dim.Render("  skills: "+strings.Join(names, ", ")))
	}
	return rows
}

func (m Model) renderDoctorTab() []string {
	if m.extV2() == nil {
		return []string{m.st.Dim.Render("  doctor requires v2 extension manager")}
	}
	checks := m.extSnap.doctor
	if len(checks) == 0 {
		return []string{m.st.Dim.Render("  press r to run health checks or f to auto-repair")}
	}
	start, end := listWindow(m.extSnap.cursor, len(checks), m.extListBudget())
	rows := make([]string, 0, end-start+2)
	for i := start; i < end; i++ {
		c := checks[i]
		badge, style := m.doctorBadge(c)
		name := sanitizeCell(c.Name, 30)
		summary := sanitizeCell(c.Summary, 80)
		prefix := "  "
		if i == m.extSnap.cursor {
			prefix = m.st.Accent.Render("❯ ")
		}
		line := prefix + style.Render(badge) + " " + m.st.Text.Render(name) + " — " + m.st.Dim.Render(summary)
		rows = append(rows, line)
	}
	if m.extSnap.cursor < len(checks) {
		sel := checks[m.extSnap.cursor]
		if sel.Fix != "" && !sel.Fixed {
			rows = append(rows, m.st.Dim.Render("  fix: "+sanitizeCell(sel.Fix, 100)))
		}
	}
	return rows
}

func (m Model) doctorBadge(c DoctorCheck) (string, lipgloss.Style) {
	if c.Fixed {
		return "✓ fixed", m.semanticStyle(DoctorOK)
	}
	switch c.Status {
	case DoctorOK:
		return "✓ ok", m.semanticStyle(DoctorOK)
	case DoctorWarn:
		return "! warn", m.semanticStyle(DoctorWarn)
	case DoctorFail:
		return "✗ fail", m.semanticStyle(DoctorFail)
	default:
		return "·", m.st.Dim
	}
}

func (m Model) renderCatalogWindow(entries []CatalogEntry) []string {
	return m.renderCatalogWindowWithBudget(entries, m.extListBudget())
}

func (m Model) renderCatalogWindowWithBudget(entries []CatalogEntry, budget int) []string {
	start, end := listWindow(m.extSnap.cursor, len(entries), budget)
	rows := make([]string, 0, end-start+1)
	for i := start; i < end; i++ {
		e := entries[i]
		badge, badgeStyle := m.catalogBadge(e)
		ref := sanitizeCell(e.Ref, 36)
		if ref == "" {
			ref = sanitizeCell(e.Name, 36)
		}
		meta := ""
		if e.TokenCost > 0 {
			meta = fmt.Sprintf("~%dt ", e.TokenCost)
		}
		desc := sanitizeCell(e.Description, 72)
		if i == m.extSnap.cursor {
			rows = append(rows, m.st.Accent.Render("❯ ")+badgeStyle.Render(badge)+" "+m.st.Strong.Render(ref)+"  "+m.st.Dim.Render(meta)+m.st.Text.Render(desc))
		} else {
			rows = append(rows, "  "+badgeStyle.Render(badge)+" "+m.st.Text.Render(ref)+"  "+m.st.Dim.Render(meta+desc))
		}
	}
	if len(entries) > end-start {
		rows = append(rows, m.st.Dim.Render(fmt.Sprintf("  %d/%d plugins", m.extSnap.cursor+1, len(entries))))
	}
	return rows
}

func (m Model) catalogBadge(e CatalogEntry) (string, lipgloss.Style) {
	if !e.Installed {
		return "○", m.st.Dim
	}
	if e.Enabled {
		return "●", m.semanticStyle(DoctorOK)
	}
	return "⊘", m.semanticStyle(DoctorWarn)
}

func (m Model) viewPluginDetail(auto string) string {
	d := m.extSnap.detail
	ref := sanitizeCell(d.Name, 40)
	if d.Marketplace != "" {
		ref += "@" + sanitizeCell(d.Marketplace, 30)
	}
	state := "available"
	stateStyle := m.st.Dim
	if d.Installed {
		if d.Enabled {
			state = "installed · enabled"
			stateStyle = m.semanticStyle(DoctorOK)
		} else {
			state = "installed · disabled"
			stateStyle = m.semanticStyle(DoctorWarn)
		}
	}

	var allLines []string
	header := m.st.Strong.Render(ref) + "  " + stateStyle.Render(state)
	if d.Version != "" {
		header += m.st.Dim.Render("  v" + sanitizeCell(d.Version, 20))
	}
	if d.CommitSHA != "" {
		sha := sanitizeCell(d.CommitSHA, 10)
		header += m.st.Dim.Render("  " + sha)
	}
	allLines = append(allLines, header)
	if d.Description != "" {
		allLines = append(allLines, m.st.Text.Render(sanitizeCell(d.Description, 140)))
	}
	allLines = append(allLines, m.st.Dim.Render(fmt.Sprintf("token cost: ~%d tokens", d.TokenCost)))
	if len(d.Skills) > 0 {
		allLines = append(allLines, m.st.Accent.Render("skills: ")+m.st.Text.Render(sanitizeList(d.Skills)))
	}
	if len(d.Commands) > 0 {
		allLines = append(allLines, m.st.Accent.Render("commands: ")+m.st.Text.Render(sanitizeList(d.Commands)))
	}
	if len(d.MCPServers) > 0 {
		allLines = append(allLines, m.st.Accent.Render("mcp: ")+m.st.Text.Render(sanitizeList(d.MCPServers)))
	}
	if len(d.Hooks) > 0 {
		allLines = append(allLines, m.st.Accent.Render("hooks: ")+m.st.Text.Render(sanitizeList(d.Hooks)))
	}
	if d.Changelog != "" {
		allLines = append(allLines, m.st.Accent.Render("changelog:"))
		for _, cl := range strings.Split(d.Changelog, "\n") {
			allLines = append(allLines, m.st.Dim.Render("  "+sanitizeCell(cl, 120)))
		}
	}

	budget := m.extListBudget() + 1
	scroll := m.extSnap.detailScroll
	maxScroll := len(allLines) - budget
	if maxScroll < 0 {
		maxScroll = 0
	}
	if scroll > maxScroll {
		scroll = maxScroll
	}
	if scroll < 0 {
		scroll = 0
	}
	end := scroll + budget
	if end > len(allLines) {
		end = len(allLines)
	}
	visible := allLines[scroll:end]
	if m.extStatus != "" {
		visible = append(visible, m.st.Text.Render(sanitizeCell(m.extStatus, 140)))
	}

	bottom := "↑↓ scroll · space/i toggle · e enable · esc back"
	if m.width() < narrowWidth {
		bottom = "↑↓ scroll · space/i · e · esc back"
	}
	return m.panel("plugin details", auto, bottom, visible)
}

func sanitizeList(items []string) string {
	cleaned := make([]string, len(items))
	for i, it := range items {
		cleaned[i] = sanitizeCell(it, 40)
	}
	return strings.Join(cleaned, ", ")
}

func listWindow(cursor, total, budget int) (start, end int) {
	if budget < 1 {
		budget = 1
	}
	if total <= budget {
		return 0, total
	}
	if cursor < 0 {
		cursor = 0
	}
	if cursor >= total {
		cursor = total - 1
	}
	start = 0
	if cursor >= budget {
		start = cursor - budget + 1
	}
	end = start + budget
	if end > total {
		end = total
		start = end - budget
	}
	return start, end
}

// sanitizeCell makes one panel field safe to print: a plugin manifest's name and
// description, a marketplace source, changelog text, and git error strings are
// all attacker-influenceable, so 7-bit and 8-bit ANSI CSI/OSC sequences and
// remaining C0/C1 control characters (including ESC and BEL) are stripped to
// stop terminal-escape injection, tabs/newlines become spaces, and the field is
// capped.
func sanitizeCell(s string, max int) string {
	o := singleLineOpts
	o.Tab, o.KeepInvalid = " ", false
	o.MaxRunes, o.Ellipsis = max, "…"
	return sanitizeTerminal(s, o)
}
