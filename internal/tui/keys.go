package tui

import (
	"fmt"
	"strings"
	"time"
)

// Keybindings (TUI-11) and the inline approval render (TUI-10).

// KeyBinding is a key and the action it triggers (TUI-11).
type KeyBinding struct {
	Key    string
	Action string
	Help   string
}

// EscClearTimeout is the window for a second Esc to clear the input (TUI-11).
const EscClearTimeout = time.Second

// DefaultKeys are the built-in bindings (TUI-11); users override them in
// keybindings.yaml.
var DefaultKeys = []KeyBinding{
	{"esc", "interrupt", "interrupt the turn, keep the session resumable"},
	{"esc esc", "clear-input", "clear the input (press Esc twice within 1s)"},
	{"?", "help", "show every binding"},
	{"ctrl+c", "quit", "quit"},
	{"shift+tab", "cycle-mode", "cycle the permission mode"},
	{"enter", "expand", "expand the selected tool call"},
}

// KeyFor returns the key bound to an action.
func KeyFor(action string) (string, bool) {
	for _, b := range DefaultKeys {
		if b.Action == action {
			return b.Key, true
		}
	}
	return "", false
}

// RenderApproval renders an inline approval (TUI-10): the exact command or diff,
// the reviewer's fields, the rule that would apply, and the three scopes.
func RenderApproval(command string, reviewerFields []string, ruleToAdd string) string {
	var b strings.Builder
	b.WriteString(command)
	b.WriteByte('\n')
	if len(reviewerFields) > 0 {
		b.WriteString("  " + strings.Join(reviewerFields, " · ") + "\n")
	}
	if ruleToAdd != "" {
		b.WriteString("  rule: " + ruleToAdd + "\n")
	}
	b.WriteString("Do you want to run this?\n")
	for i, s := range []string{"Yes", "Yes, and don't ask again this session", "Yes, and add an allow rule to policy", "No, tell gravity what to do differently"} {
		b.WriteString(fmt.Sprintf("  %d. %s\n", i+1, s))
	}
	return b.String()
}
