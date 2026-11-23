package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// fakeExt is a scripted ExtensionManager for the panel test.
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

func runes(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }

// §15.2: /plugins opens the panel, u updates, a toggles auto-update, esc leaves.
func TestExtensionPanel(t *testing.T) {
	f := &fakeExt{snap: ExtensionSnapshot{
		Marketplaces: []ExtRow{{Name: "acme", Detail: "git  https://x"}},
		Plugins:      []ExtRow{{Name: "deploy", Detail: "@acme  deploy helpers"}},
		Skills:       []ExtRow{{Name: "ship", Detail: "ship a release"}},
	}}
	m := New(true, WithExtensions(f))
	m.phase = phaseFirstRun

	// type /plugins and press enter
	m.input = "/plugins"
	nm, _ := m.send()
	m = nm.(Model)
	if m.phase != phasePlugins {
		t.Fatalf("/plugins should open the panel, phase=%v", m.phase)
	}
	view := m.viewPlugins()
	for _, want := range []string{"Extensions", "acme", "deploy", "ship", "u update", "a auto-update"} {
		if !strings.Contains(view, want) {
			t.Errorf("panel view missing %q:\n%s", want, view)
		}
	}

	// u updates
	nm, _ = m.handlePluginsKey(runes("u"))
	m = nm.(Model)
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
	m.input = "/plugins"
	nm, _ := m.send()
	m = nm.(Model)
	if m.phase == phasePlugins {
		t.Error("with no manager the panel should not open")
	}
}
