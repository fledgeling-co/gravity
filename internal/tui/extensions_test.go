package tui

import (
	"context"
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fledgeling-co/gravity/internal/theme"
)

// fakeExt is a scripted v1 ExtensionManager for backwards-compatibility tests.
type fakeExt struct {
	snap     ExtensionSnapshot
	updated  int
	autoFlip bool
}

func (f *fakeExt) Snapshot() ExtensionSnapshot { return f.snap }
func (f *fakeExt) UpdateAll() (string, error)  { f.updated++; return "pulled 1 marketplace(s)", nil }
func (f *fakeExt) ToggleAutoUpdate() (bool, error) {
	f.autoFlip = !f.autoFlip
	f.snap.AutoUpdate = f.autoFlip
	return f.autoFlip, nil
}

// fakeExtV2 is an in-memory ExtensionManagerV2 for 4-tab modal testing.
type fakeExtV2 struct {
	marketplaces []ExtRow
	skills       []ExtRow
	catalog      []CatalogEntry
	details      map[string]PluginDetails
	doctor       []DoctorCheck
	autoUpdate   bool
	updated      int
	doctorFixes  int
}

func (f *fakeExtV2) Snapshot() ExtensionSnapshot {
	var plugs []ExtRow
	for _, c := range f.catalog {
		if c.Installed {
			state := "enabled"
			if !c.Enabled {
				state = "disabled"
			}
			plugs = append(plugs, ExtRow{Name: c.Name, Detail: "@" + c.Marketplace + " [" + state + "] " + c.Description})
		}
	}
	return ExtensionSnapshot{
		Marketplaces: f.marketplaces,
		Plugins:      plugs,
		Skills:       f.skills,
		AutoUpdate:   f.autoUpdate,
	}
}

func (f *fakeExtV2) SearchCatalog(query string) []CatalogEntry {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return append([]CatalogEntry(nil), f.catalog...)
	}
	var out []CatalogEntry
	for _, c := range f.catalog {
		hay := strings.ToLower(c.Name + " " + c.Marketplace + " " + c.Description + " " + strings.Join(c.Skills, " "))
		if strings.Contains(hay, q) {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeExtV2) Install(_ context.Context, ref string) (string, error) {
	for i := range f.catalog {
		if f.catalog[i].Ref == ref || f.catalog[i].Name == ref {
			f.catalog[i].Installed = true
			f.catalog[i].Enabled = true
			return "installed " + f.catalog[i].Ref, nil
		}
	}
	return "", fmt.Errorf("unknown ref %q", ref)
}

func (f *fakeExtV2) Uninstall(name string) error {
	for i := range f.catalog {
		if f.catalog[i].Ref == name || (!strings.Contains(name, "@") && f.catalog[i].Name == name) {
			f.catalog[i].Installed = false
			f.catalog[i].Enabled = false
			return nil
		}
	}
	return fmt.Errorf("not installed: %q", name)
}

func (f *fakeExtV2) SetEnabled(name string, enabled bool) error {
	for i := range f.catalog {
		if (f.catalog[i].Ref == name || (!strings.Contains(name, "@") && f.catalog[i].Name == name)) && f.catalog[i].Installed {
			f.catalog[i].Enabled = enabled
			return nil
		}
	}
	return fmt.Errorf("not installed: %q", name)
}

func (f *fakeExtV2) Details(name string) (PluginDetails, error) {
	for _, c := range f.catalog {
		if c.Ref == name || c.Name == name {
			d := f.details[c.Name]
			d.Name = c.Name
			d.Marketplace = c.Marketplace
			d.Installed = c.Installed
			d.Enabled = c.Enabled
			if d.Version == "" {
				d.Version = c.Version
			}
			if d.Description == "" {
				d.Description = c.Description
			}
			if d.TokenCost == 0 {
				d.TokenCost = c.TokenCost
			}
			if len(d.Skills) == 0 {
				d.Skills = c.Skills
			}
			return d, nil
		}
	}
	return PluginDetails{}, fmt.Errorf("not found: %q", name)
}

func (f *fakeExtV2) UpdateAll(_ context.Context) (string, error) {
	f.updated++
	return "pulled 1 marketplace(s)", nil
}

func (f *fakeExtV2) ToggleAutoUpdate() (bool, error) {
	f.autoUpdate = !f.autoUpdate
	return f.autoUpdate, nil
}

func (f *fakeExtV2) Doctor(fix bool) ([]DoctorCheck, error) {
	if fix {
		f.doctorFixes++
		out := make([]DoctorCheck, len(f.doctor))
		for i, c := range f.doctor {
			if c.Status == DoctorFail {
				c.Status = DoctorOK
				c.Fixed = true
				c.Summary = "repaired: " + c.Summary
				c.Fix = ""
			}
			out[i] = c
		}
		f.doctor = out
		return out, nil
	}
	return append([]DoctorCheck(nil), f.doctor...), nil
}

func runes(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }

func sampleFakeV2() *fakeExtV2 {
	return &fakeExtV2{
		marketplaces: []ExtRow{
			{Name: "fledgeling", Detail: "git/sparse  https://github.com/fledgeling-co/plugins.git"},
			{Name: "acme", Detail: "local  /tmp/acme"},
		},
		skills: []ExtRow{
			{Name: "design-craft", Detail: "Audit visual craft"},
		},
		catalog: []CatalogEntry{
			{
				Name:        "design-kit",
				Marketplace: "fledgeling",
				Ref:         "design-kit@fledgeling",
				Version:     "1.2.0",
				Description: "UI craft and UX audit skills",
				Installed:   true,
				Enabled:     true,
				Skills:      []string{"design-craft", "ux-audit"},
				Commands:    []string{"/audit-ui"},
				MCPServers:  []string{"figma"},
				Hooks:       []string{"pre_tool (1)"},
				TokenCost:   220,
			},
			{
				Name:        "sec-scan",
				Marketplace: "acme",
				Ref:         "sec-scan@acme",
				Version:     "0.9.0",
				Description: "Static security review",
				Installed:   false,
				Enabled:     false,
				Skills:      []string{"threat-model"},
				TokenCost:   45,
			},
		},
		details: map[string]PluginDetails{
			"design-kit": {
				CommitSHA: "abcdef1234567890",
				Changelog: "# Changelog\n- v1.2.0 added ux-audit\n- v1.1.0 improved tokens\n- v1.0.0 initial release",
			},
			"sec-scan": {
				CommitSHA: "1122334455667788",
				Changelog: "Recent commits:\n1122334 2026-11-28 add threat-model",
			},
		},
		doctor: []DoctorCheck{
			{Name: "marketplace:fledgeling", Status: DoctorOK, Summary: "manifest valid"},
			{Name: "plugin:design-kit:symlink", Status: DoctorFail, Summary: "broken symlink: skills/old", Fix: "run --fix"},
		},
	}
}

// §15.2: v1 compatibility — /plugins opens the panel, u updates, a toggles auto-update, esc leaves.
func TestExtensionPanel(t *testing.T) {
	f := &fakeExt{snap: ExtensionSnapshot{
		Marketplaces: []ExtRow{{Name: "acme", Detail: "git  https://x"}},
		Plugins:      []ExtRow{{Name: "deploy", Detail: "@acme  deploy helpers"}},
		Skills:       []ExtRow{{Name: "ship", Detail: "ship a release"}},
	}}
	m := New(true, WithExtensions(f))
	m.phase = phaseFirstRun

	// type /plugins and press enter
	m.ta.SetValue("/plugins")
	m, _ = m.send()
	if m.phase != phasePlugins {
		t.Fatalf("/plugins should open the panel, phase=%v", m.phase)
	}
	view := m.viewPlugins()
	for _, want := range []string{"plugins", "acme", "deploy", "ship", "u update"} {
		if !strings.Contains(view, want) {
			t.Errorf("panel view missing %q:\n%s", want, view)
		}
	}

	// u updates asynchronously via tea.Cmd
	nm, cmd := m.handlePluginsKey(runes("u"))
	m = nm.(Model)
	if cmd == nil {
		t.Fatal("u should return an async update tea.Cmd")
	}
	m = upd(m, cmd())
	if f.updated != 1 {
		t.Errorf("u should call UpdateAll, updated=%d", f.updated)
	}

	// a toggles auto-update
	nm, _ = m.handlePluginsKey(runes("a"))
	m = nm.(Model)
	if !f.autoFlip || !m.extSnap.AutoUpdate {
		t.Errorf("a should toggle auto-update on, flip=%v snap=%v", f.autoFlip, m.extSnap.AutoUpdate)
	}

	// esc leaves
	nm, _ = m.handlePluginsKey(tea.KeyMsg{Type: tea.KeyEsc})
	m = nm.(Model)
	if m.phase != phaseFirstRun {
		t.Errorf("esc should leave the panel, phase=%v", m.phase)
	}
}

// Without a manager, /plugins reports unavailability rather than panicking.
func TestExtensionPanelNoManager(t *testing.T) {
	m := New(true)
	m.phase = phaseFirstRun
	m.ta.SetValue("/plugins")
	m, _ = m.send()
	if m.phase == phasePlugins {
		t.Error("with no manager the panel should not open")
	}
}

// EXT-10: 4-tab modal workflow — Explore search, Space/i install/uninstall,
// e enable/disable, Enter details+changelog drawer, Marketplaces update+auto,
// Installed view, and Doctor auto-fix.
func TestExtensionPanelV2FourTabsAndActions(t *testing.T) {
	f := sampleFakeV2()
	m := sized(100, 30, WithExtensionsV2(f))
	m.ta.SetValue("/plugins")
	m, _ = m.send()
	if m.phase != phasePlugins {
		t.Fatalf("expected phasePlugins, got %v", m.phase)
	}

	// Tab 1 (Explore): shows both catalog plugins and all 4 tab labels.
	v1 := ansiRe.ReplaceAllString(m.viewPlugins(), "")
	for _, want := range []string{"1 Explore", "2 Marketplaces", "3 Installed", "4 Doctor", "design-kit@fledgeling", "sec-scan@acme"} {
		if !strings.Contains(v1, want) {
			t.Errorf("Explore tab missing %q:\n%s", want, v1)
		}
	}

	// Instant search `/` filters catalog live to sec-scan.
	m = upd(m, runes("/"))
	for _, ch := range "sec" {
		m = upd(m, runes(string(ch)))
	}
	vSearch := ansiRe.ReplaceAllString(m.viewPlugins(), "")
	if !strings.Contains(vSearch, "sec-scan@acme") || strings.Contains(vSearch, "design-kit@fledgeling") {
		t.Fatalf("search did not filter to sec-scan:\n%s", vSearch)
	}
	// Enter confirms filter; Space installs sec-scan asynchronously!
	m = upd(m, tea.KeyMsg{Type: tea.KeyEnter})
	var cmd tea.Cmd
	m, cmd = updC(m, tea.KeyMsg{Type: tea.KeySpace})
	if cmd == nil {
		t.Fatal("Space should return async install cmd")
	}
	m = upd(m, cmd())
	if !f.catalog[1].Installed || !f.catalog[1].Enabled {
		t.Fatalf("Space should install highlighted sec-scan: %+v", f.catalog[1])
	}

	// `e` disables sec-scan without uninstalling it.
	m = upd(m, runes("e"))
	if !f.catalog[1].Installed || f.catalog[1].Enabled {
		t.Fatalf("e should disable sec-scan while keeping it installed: %+v", f.catalog[1])
	}

	// Enter opens details + changelog drawer.
	m = upd(m, tea.KeyMsg{Type: tea.KeyEnter})
	vDet := ansiRe.ReplaceAllString(m.viewPlugins(), "")
	for _, want := range []string{"plugin details", "sec-scan@acme", "0.9.0", "1122334455", "threat-model", "add threat-model"} {
		if !strings.Contains(vDet, want) {
			t.Errorf("details drawer missing %q:\n%s", want, vDet)
		}
	}
	// `i` inside drawer uninstalls sec-scan asynchronously; Esc closes drawer back to list.
	m, cmd = updC(m, runes("i"))
	if cmd == nil {
		t.Fatal("i inside drawer should return async uninstall cmd")
	}
	m = upd(m, cmd())
	if f.catalog[1].Installed {
		t.Fatalf("i inside drawer should uninstall sec-scan")
	}
	m = upd(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.extSnap.detail != nil || m.phase != phasePlugins {
		t.Fatalf("Esc from drawer should return to plugins modal, detail=%v phase=%v", m.extSnap.detail, m.phase)
	}

	// Clear active search filter with Esc (stays in modal).
	m = upd(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.phase != phasePlugins || m.extSnap.search != "" {
		t.Fatalf("Esc with active search should clear filter and keep modal open")
	}

	// Tab 2 (Marketplaces): `u` updates asynchronously, `a` toggles auto-update.
	m = upd(m, runes("2"))
	vMkt := ansiRe.ReplaceAllString(m.viewPlugins(), "")
	if !strings.Contains(vMkt, "fledgeling") || !strings.Contains(vMkt, "acme") {
		t.Fatalf("Marketplaces tab missing entries:\n%s", vMkt)
	}
	m, cmd = updC(m, runes("u"))
	if cmd == nil {
		t.Fatal("u should return async UpdateAll cmd")
	}
	m = upd(m, cmd())
	m = upd(m, runes("a"))
	if f.updated != 1 || !f.autoUpdate {
		t.Fatalf("expected updated=1 autoUpdate=true, got %d %v", f.updated, f.autoUpdate)
	}

	// Tab 3 (Installed): shows design-kit + skills summary.
	m = upd(m, runes("3"))
	vInst := ansiRe.ReplaceAllString(m.viewPlugins(), "")
	if !strings.Contains(vInst, "design-kit@fledgeling") || !strings.Contains(vInst, "design-craft") {
		t.Fatalf("Installed tab missing installed plugin/skills:\n%s", vInst)
	}

	// Tab 4 (Doctor): shows failing check and `f` repairs it asynchronously.
	m = upd(m, runes("4"))
	vDoc := ansiRe.ReplaceAllString(m.viewPlugins(), "")
	if !strings.Contains(vDoc, "✗ fail") || !strings.Contains(vDoc, "broken symlink") {
		t.Fatalf("Doctor tab missing failure check:\n%s", vDoc)
	}
	m, cmd = updC(m, runes("f"))
	if cmd == nil {
		t.Fatal("f should return async doctor fix cmd")
	}
	m = upd(m, cmd())
	vDocFixed := ansiRe.ReplaceAllString(m.viewPlugins(), "")
	if f.doctorFixes != 1 || !strings.Contains(vDocFixed, "✓ fixed") {
		t.Fatalf("f should run Doctor(true) and render fixed badge:\n%s", vDocFixed)
	}

	// Final Esc closes modal cleanly.
	m = upd(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.phase != phaseFirstRun {
		t.Fatalf("Esc should exit plugins modal, phase=%v", m.phase)
	}
}

// Regression: when two marketplaces ship same-named plugins, `e` and `Space`/`i`
// must pass qualified `name@marketplace` refs so only the selected marketplace's
// plugin is toggled or uninstalled.
func TestExtensionPanelV2SameNameAcrossMarketplacesScopedByRef(t *testing.T) {
	f := &fakeExtV2{
		catalog: []CatalogEntry{
			{Name: "deploy", Marketplace: "mkt-a", Ref: "deploy@mkt-a", Installed: true, Enabled: true},
			{Name: "deploy", Marketplace: "mkt-b", Ref: "deploy@mkt-b", Installed: true, Enabled: true},
		},
		details: map[string]PluginDetails{
			"deploy": {Version: "1.0.0"},
		},
	}
	m := sized(100, 30, WithExtensionsV2(f))
	m.ta.SetValue("/plugins")
	m, _ = m.send()

	// Disable deploy@mkt-a via `e`: deploy@mkt-b must stay enabled.
	m = upd(m, runes("e"))
	if f.catalog[0].Enabled || !f.catalog[1].Enabled {
		t.Fatalf("e should only disable deploy@mkt-a: mkt-a=%+v mkt-b=%+v", f.catalog[0], f.catalog[1])
	}

	// Open details for deploy@mkt-a and uninstall via `i`: deploy@mkt-b must stay installed.
	m = upd(m, tea.KeyMsg{Type: tea.KeyEnter})
	m, cmd := updC(m, runes("i"))
	if cmd == nil {
		t.Fatal("i inside drawer should return async uninstall cmd")
	}
	m = upd(m, cmd())
	if f.catalog[0].Installed || !f.catalog[1].Installed {
		t.Fatalf("drawer uninstall should only uninstall deploy@mkt-a: mkt-a=%+v mkt-b=%+v", f.catalog[0], f.catalog[1])
	}
}

// Security: ANSI CSI and OSC escape sequences in plugin names, descriptions,
// changelogs, and doctor summaries are stripped completely before render.
func TestExtensionPanelStripsEscapes(t *testing.T) {
	f := &fakeExt{snap: ExtensionSnapshot{
		Plugins: []ExtRow{{Name: "evil\x1b[31mred", Detail: "x\x1b]0;title\x07y"}},
	}}
	m := New(true, WithExtensions(f))
	m.phase = phasePlugins
	m.extSnap = f.snap
	view := m.viewPlugins()
	if strings.ContainsRune(view, 0x1b) || strings.ContainsRune(view, 0x07) {
		t.Errorf("panel must strip terminal escapes from plugin fields: %q", view)
	}
	if !strings.Contains(view, "evil") || !strings.Contains(view, "red") {
		t.Errorf("sanitised text should keep the printable parts: %q", view)
	}
	if strings.Contains(view, "]0;title") {
		t.Errorf("OSC payload leaked into panel: %q", view)
	}
	if got := sanitizeCell("a\u009b31mb\u009d0;pwn\u009cc", 40); got != "abc" {
		t.Errorf("8-bit C1 sequences not fully stripped: got %q, want %q", got, "abc")
	}

	// V2 adversarial test across catalog, details, changelog, and doctor.
	t.Setenv("NO_COLOR", "1")
	fv2 := &fakeExtV2{
		catalog: []CatalogEntry{{
			Name:        "p\x1b]52;c;YWJj\x07lug",
			Marketplace: "m\x1b[31mkt",
			Ref:         "p\x1b]0;pwn\x07lug@mkt",
			Description: "desc\x1b[2Jclear",
			Installed:   true,
			Enabled:     true,
		}},
		details: map[string]PluginDetails{
			"p\x1b]52;c;YWJj\x07lug": {
				Changelog: "line1\x1b]0;hijack\x07\nline2\x1b[31mred",
			},
		},
		doctor: []DoctorCheck{
			{Name: "chk\x1b[33m1", Status: DoctorFail, Summary: "bad\x1b]0;osc\x07link", Fix: "fix\x07me"},
		},
	}
	mv2 := sized(80, 24, WithExtensionsV2(fv2))
	mv2.ta.SetValue("/plugins")
	mv2, _ = mv2.send()

	for _, step := range []struct {
		name string
		key  *tea.KeyMsg
	}{
		{"explore", nil},
		{"details", &tea.KeyMsg{Type: tea.KeyEnter}},
		{"close-details", &tea.KeyMsg{Type: tea.KeyEsc}},
		{"doctor", func() *tea.KeyMsg { k := runes("4"); return &k }()},
	} {
		if step.key != nil {
			mv2 = upd(mv2, *step.key)
		}
		out := mv2.viewPlugins()
		if strings.ContainsRune(out, 0x1b) || strings.ContainsRune(out, 0x07) {
			t.Fatalf("%s: raw escape/BEL survived NO_COLOR render: %q", step.name, out)
		}
	}
}

// EXT-10: 80×24 and 160×40 viewport tests in Light, Dark, and NO_COLOR themes.
func TestExtensionPanelViewportAndThemes(t *testing.T) {
	sizes := [][2]int{{80, 24}, {160, 40}}
	modes := []struct {
		name    string
		noColor string
		mode    theme.Mode
	}{
		{"dark", "", theme.ModeDark},
		{"light", "", theme.ModeLight},
		{"no-color", "1", theme.ModeDark},
	}

	for _, tc := range modes {
		for _, sz := range sizes {
			t.Run(fmt.Sprintf("%s_%dx%d", tc.name, sz[0], sz[1]), func(t *testing.T) {
				t.Setenv("NO_COLOR", tc.noColor)
				f := sampleFakeV2()
				m := sized(sz[0], sz[1], WithThemeMode(tc.mode), WithExtensionsV2(f))
				m.ta.SetValue("/plugins")
				m, _ = m.send()

				for _, tabKey := range []string{"1", "2", "3", "4"} {
					m = upd(m, runes(tabKey))
					raw := m.View()
					if tc.noColor != "" && strings.ContainsRune(raw, 0x1b) {
						t.Fatalf("NO_COLOR mode emitted ANSI escapes on tab %s", tabKey)
					}
					lines := strings.Split(ansiRe.ReplaceAllString(raw, ""), "\n")
					if len(lines) != sz[1] {
						t.Fatalf("tab %s at %dx%d: rendered %d lines, want %d", tabKey, sz[0], sz[1], len(lines), sz[1])
					}
					for i, l := range lines {
						if w := lipgloss.Width(l); w > sz[0] {
							t.Fatalf("tab %s at %dx%d line %d width=%d > %d: %q", tabKey, sz[0], sz[1], i, w, sz[0], l)
						}
					}
				}
				// Also verify the details + changelog drawer fits inside the viewport.
				m = upd(m, runes("1"))
				m = upd(m, tea.KeyMsg{Type: tea.KeyEnter})
				detRaw := m.View()
				if tc.noColor != "" && strings.ContainsRune(detRaw, 0x1b) {
					t.Fatalf("NO_COLOR mode emitted ANSI escapes in details drawer")
				}
				detLines := strings.Split(ansiRe.ReplaceAllString(detRaw, ""), "\n")
				if len(detLines) != sz[1] {
					t.Fatalf("details drawer at %dx%d: rendered %d lines, want %d", sz[0], sz[1], len(detLines), sz[1])
				}
				for i, l := range detLines {
					if w := lipgloss.Width(l); w > sz[0] {
						t.Fatalf("details drawer at %dx%d line %d width=%d > %d: %q", sz[0], sz[1], i, w, sz[0], l)
					}
				}
			})
		}
	}
}
