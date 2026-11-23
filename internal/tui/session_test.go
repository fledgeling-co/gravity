package tui

import (
	"context"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// pump runs a command to completion, feeding each produced msg back into Update,
// so a test can drive the async event pump deterministically.
func pump(m Model, cmd tea.Cmd) Model {
	for cmd != nil {
		msg := cmd()
		if msg == nil {
			break
		}
		var tm tea.Model
		tm, cmd = m.Update(msg)
		m = tm.(Model)
	}
	return m
}

func key(t tea.KeyType, runes ...rune) tea.KeyMsg {
	return tea.KeyMsg{Type: t, Runes: runes}
}

// TUI-6/keystrokes: typing appends to the input, not dropped (the fixed bug).
func TestTUITypingAndSend(t *testing.T) {
	// a fake runner that streams a reply and a tool receipt, then done
	runner := func(ctx context.Context, prompt string) <-chan SessionEvent {
		ch := make(chan SessionEvent, 4)
		ch <- EvTool{Name: "view_file", OK: true}
		ch <- EvText{Text: "I looked at it. "}
		ch <- EvText{Text: "All good."}
		ch <- EvDone{Outcome: "done"}
		close(ch)
		return ch
	}
	m := New(true, WithRunner(runner), WithContext("gemini-4", "ask", "/repo"))

	// type "fix the bug"
	var tm tea.Model = m
	for _, r := range "fix the bug" {
		if r == ' ' {
			tm, _ = tm.(Model).Update(key(tea.KeySpace))
		} else {
			tm, _ = tm.(Model).Update(key(tea.KeyRunes, r))
		}
	}
	m = tm.(Model)
	if m.input != "fix the bug" {
		t.Fatalf("input not captured: %q (keystrokes were dropped)", m.input)
	}

	// Enter sends; pump the event stream to completion
	tm, cmd := m.Update(key(tea.KeyEnter))
	m = pump(tm.(Model), cmd)

	joined := strings.Join(m.transcript, "\n")
	if !strings.Contains(joined, "fix the bug") {
		t.Error("user prompt not in transcript")
	}
	if !strings.Contains(joined, "view_file") {
		t.Error("tool receipt not rendered")
	}
	if !strings.Contains(joined, "All good") {
		t.Error("streamed reply not rendered")
	}
	if !strings.Contains(joined, "done") {
		t.Error("outcome not rendered")
	}
	if m.running {
		t.Error("should be idle after the turn finished")
	}
}

// 'q' types a character; it does not quit while in the input (the fixed bug).
func TestTUIQDoesNotQuitWhileTyping(t *testing.T) {
	m := New(true, WithRunner(func(context.Context, string) <-chan SessionEvent { return nil }))
	tm, cmd := m.Update(key(tea.KeyRunes, 'q'))
	if cmd != nil {
		// a quit command would be non-nil; ensure the model just captured the rune
		if msg := cmd(); msg != nil {
			if _, isQuit := msg.(tea.QuitMsg); isQuit {
				t.Fatal("'q' quit the app while typing")
			}
		}
	}
	if tm.(Model).input != "q" {
		t.Errorf("'q' should be typed, got input %q", tm.(Model).input)
	}
}

// ctrl+c quits.
func TestTUICtrlCQuits(t *testing.T) {
	m := New(true)
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if cmd == nil {
		t.Fatal("ctrl+c should return a quit command")
	}
	if _, isQuit := cmd().(tea.QuitMsg); !isQuit {
		t.Error("ctrl+c should quit")
	}
}

// The first-run header shows the real working directory, not a placeholder.
func TestTUIHeaderIsReal(t *testing.T) {
	m := New(true, WithContext("gemini-4-pro", "ask", "/home/me/project"))
	view := m.View()
	if !strings.Contains(view, "/home/me/project") {
		t.Error("header should show the real cwd")
	}
	if strings.Contains(view, "acme-api") {
		t.Error("placeholder ~/dev/acme-api should be gone")
	}
}
