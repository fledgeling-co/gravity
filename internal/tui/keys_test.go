package tui

import (
	"strings"
	"testing"
)

// TUI-11: keybindings.
func TestKeys(t *testing.T) {
	if k, ok := KeyFor("interrupt"); !ok || k != "esc" {
		t.Errorf("interrupt key = %q,%v", k, ok)
	}
	if k, _ := KeyFor("help"); k != "?" {
		t.Errorf("help key = %q", k)
	}
	if _, ok := KeyFor("teleport"); ok {
		t.Error("unknown action should not bind")
	}
	if EscClearTimeout <= 0 {
		t.Error("esc clear timeout should be positive")
	}
}

// TUI-10: inline approval render.
func TestRenderApproval(t *testing.T) {
	out := RenderApproval(
		"npm run db:migrate -- --env test",
		[]string{"reviewer", "reversible", "local"},
		"allow: npm run",
	)
	for _, want := range []string{"db:migrate", "reviewer", "reversible", "allow: npm run", "1. Yes", "add an allow rule"} {
		if !strings.Contains(out, want) {
			t.Errorf("approval missing %q: %q", want, out)
		}
	}
	// the four scopes are present
	if strings.Count(out, "Yes") < 3 {
		t.Error("approval should offer the three yes scopes")
	}
}
