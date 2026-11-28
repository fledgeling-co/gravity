package tui

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fledgeling-co/gravity/internal/theme"
)

func TestSuggestionController_OffByDefaultZeroCallsZeroTokens(t *testing.T) {
	var calls atomic.Int32
	sc := NewSuggestionController(SuggestionConfig{
		// Enabled intentionally omitted (false by default).
		AsyncFn: func(ctx context.Context, lastUser, lastAssistant string) (string, error) {
			calls.Add(1)
			return "should never run", nil
		},
		Debounce: 5 * time.Millisecond,
	})

	if sc.Enabled() {
		t.Fatal("SuggestionController must be OFF by default")
	}
	if cmd := sc.OnTurnComplete(TurnSignals{EditedFiles: 3}, "edit app.go", "updated app.go"); cmd != nil {
		t.Fatalf("expected nil cmd when disabled, got %v", cmd)
	}
	got, err := sc.Suggest(context.Background(), "edit app.go", "updated app.go")
	if err != nil || got != "" {
		t.Fatalf("Suggest while disabled = (%q, %v), want ('', nil)", got, err)
	}
	if sc.GhostText() != "" || sc.View(80, theme.Caps{NoColor: true}, theme.ModeDark) != "" {
		t.Fatalf("expected empty ghost text while disabled: %q", sc.GhostText())
	}
	if calls.Load() != 0 {
		t.Fatalf("async model callback invoked %d times while disabled, want 0", calls.Load())
	}
}

func TestSuggestionController_HeuristicsAcceptDismissAndSanitize(t *testing.T) {
	sc := NewSuggestionController(SuggestionConfig{Enabled: true})

	// After file edits -> proposes test suite run.
	_ = sc.OnTurnComplete(TurnSignals{EditedFiles: 2}, "refactor composer", "Updated composer.go")
	if sc.GhostText() != "Run the test suite and fix any failures" {
		t.Fatalf("edit heuristic = %q", sc.GhostText())
	}

	// Tab accepts when input is empty.
	act, text := sc.HandleKey(tea.KeyMsg{Type: tea.KeyTab}, "")
	if act != SuggestionActionAccept || text != "Run the test suite and fix any failures" {
		t.Fatalf("Tab accept = (%v, %q)", act, text)
	}
	if sc.GhostText() != "" {
		t.Fatalf("ghost text not cleared after accept: %q", sc.GhostText())
	}

	// After /diff -> proposes commit message; Right arrow also accepts when empty.
	_ = sc.OnTurnComplete(TurnSignals{RanDiff: true}, "/diff", "2 files changed")
	if sc.GhostText() != "Draft a commit message for these changes" {
		t.Fatalf("diff heuristic = %q", sc.GhostText())
	}
	actR, textR := sc.HandleKey(tea.KeyMsg{Type: tea.KeyRight}, "")
	if actR != SuggestionActionAccept || textR != "Draft a commit message for these changes" {
		t.Fatalf("Right accept = (%v, %q)", actR, textR)
	}

	// Any other key dismisses immediately.
	_ = sc.OnTurnComplete(TurnSignals{EditedFiles: 1}, "fix bug", "fixed")
	actD, _ := sc.HandleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}}, "")
	if actD != SuggestionActionDismiss || sc.GhostText() != "" {
		t.Fatalf("typing key must dismiss ghost text: act=%v ghost=%q", actD, sc.GhostText())
	}

	// Non-empty input never accepts Tab as ghost text.
	_ = sc.OnTurnComplete(TurnSignals{EditedFiles: 1}, "fix bug", "fixed")
	actNE, _ := sc.HandleKey(tea.KeyMsg{Type: tea.KeyTab}, "already typing")
	if actNE != SuggestionActionDismiss || sc.GhostText() != "" {
		t.Fatalf("non-empty input must dismiss ghost text: act=%v ghost=%q", actNE, sc.GhostText())
	}

	// ANSI/OSC injection and secrets are stripped before rendering; WCAG/NO_COLOR/80-col safe.
	sc.Update(PromptSuggestionMsg{
		Gen:  sc.gen,
		Text: "\x1b]0;pwn\x07\x1b[31mCheck\x1b[0m AIzaSyA12345678901234567890123456789012\nnow",
	})
	ghost := sc.GhostText()
	if strings.ContainsAny(ghost, "\x1b\x07\n") || strings.Contains(ghost, "pwn") || strings.Contains(ghost, "AIzaSyA") {
		t.Fatalf("ghost text leaked escape or secret: %q", ghost)
	}
	if !strings.Contains(ghost, "[redacted]") {
		t.Fatalf("expected secret redacted in ghost text: %q", ghost)
	}

	nc := sc.ViewInline("› ", 80, theme.Caps{NoColor: true}, theme.ModeDark)
	if strings.Contains(nc, "\x1b") || !strings.Contains(nc, "[tab]") {
		t.Fatalf("NO_COLOR ghost view unexpected: %q", nc)
	}
	for _, mode := range []theme.Mode{theme.ModeDark, theme.ModeLight} {
		v := sc.ViewInline("› ", 80, theme.Caps{TrueColor: true}, mode)
		if w := lipgloss.Width(v); w > 80 {
			t.Errorf("mode=%s ghost view width=%d > 80: %q", mode, w, v)
		}
	}
}

func TestSuggestionController_AsyncDebounceAndCancelRaceFree(t *testing.T) {
	started := make(chan struct{}, 2)
	canceled := make(chan struct{}, 2)

	sc := NewSuggestionController(SuggestionConfig{
		Enabled:  true,
		Debounce: 15 * time.Millisecond,
		Timeout:  time.Second,
		AsyncFn: func(ctx context.Context, lastUser, lastAssistant string) (string, error) {
			select {
			case started <- struct{}{}:
			default:
			}
			select {
			case <-ctx.Done():
				select {
				case canceled <- struct{}{}:
				default:
				}
				return "", ctx.Err()
			case <-time.After(200 * time.Millisecond):
				return "Async refined suggestion", nil
			}
		},
	})

	// 1. Trigger async suggestion, wait until callback starts, then Dismiss -> must cancel in-flight ctx cleanly.
	cmd := sc.OnTurnComplete(TurnSignals{EditedFiles: 1}, "edit", "done")
	if cmd == nil {
		t.Fatal("expected non-nil async tea.Cmd")
	}
	msgCh := make(chan tea.Msg, 1)
	go func() {
		msgCh <- cmd()
	}()

	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for async suggester to start")
	}
	sc.Dismiss()

	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("Dismiss did not cancel in-flight async suggestion")
	}
	msg := <-msgCh
	if sc.Update(msg) {
		t.Fatal("cancelled/stale async message must not repopulate ghost text")
	}

	// 2. Fast async completion updates ghost text when generation matches.
	scFast := NewSuggestionController(SuggestionConfig{
		Enabled:  true,
		Debounce: 5 * time.Millisecond,
		Timeout:  time.Second,
		AsyncFn: func(ctx context.Context, lastUser, lastAssistant string) (string, error) {
			return "Run integration tests next", nil
		},
	})
	cmdFast := scFast.OnTurnComplete(TurnSignals{}, "done", "ok")
	if !scFast.Update(cmdFast()) {
		t.Fatal("expected matching async suggestion to update ghost text")
	}
	if scFast.GhostText() != "Run integration tests next" {
		t.Fatalf("GhostText = %q, want 'Run integration tests next'", scFast.GhostText())
	}
	scFast.Close()
}
