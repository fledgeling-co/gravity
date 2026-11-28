package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/fledgeling-co/gravity/internal/theme"
)

func TestToastStack_PushAutoDismissAndPrune(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	ts := NewToastStack()
	ts.now = func() time.Time { return now }

	id1, cmd1 := ts.Info("indexing workspace")
	if id1 == 0 || cmd1 == nil {
		t.Fatalf("expected non-zero id and tick cmd, got (%d, %v)", id1, cmd1)
	}
	id2, _ := ts.Success("draft updated")
	id3, _ := ts.Warn("sandbox warning")
	id4, _ := ts.Error("command failed")

	if ts.Count() != 4 {
		t.Fatalf("Count = %d, want 4", ts.Count())
	}

	// Duplicate active toast refreshes expiry instead of adding a duplicate entry.
	idDup, _ := ts.Info("indexing workspace")
	if idDup != id1 || ts.Count() != 4 {
		t.Fatalf("duplicate toast created extra entry: idDup=%d count=%d", idDup, ts.Count())
	}

	// Advance past DefaultToastTTL (4s): info/success/warn expire; error (6s) remains.
	now = now.Add(4*time.Second + time.Millisecond)
	if !ts.Update(ToastExpireMsg{ID: id2}) {
		t.Fatal("expected Update(ToastExpireMsg) to prune expired toasts")
	}
	active := ts.Active()
	if len(active) != 1 || active[0].ID != id4 || active[0].Level != ToastError {
		t.Fatalf("expected only error toast remaining, got %+v", active)
	}

	// Manual dismiss removes remaining toast.
	if !ts.Dismiss(id4) || ts.Dismiss(id3) {
		t.Fatalf("unexpected Dismiss return values")
	}
	if ts.Count() != 0 {
		t.Fatalf("expected empty stack after Dismiss, got %d", ts.Count())
	}
}

func TestToastStack_SanitizesANSIEscapes(t *testing.T) {
	ts := NewToastStack()
	payload := "\x1b]0;pwned-title\x07\x1b]52;c;ZWF2aWw=\x07\x1b[31mhello\x1b[0m\t\nworld\x07\x1b[2J\u009b31m"
	_, _ = ts.Warn(payload)

	active := ts.Active()
	if len(active) != 1 {
		t.Fatalf("expected 1 active toast, got %d", len(active))
	}
	got := active[0].Message
	if strings.ContainsAny(got, "\x1b\x07\n\r\u009b") {
		t.Fatalf("control or escape sequence survived sanitization: %q", got)
	}
	if strings.Contains(got, "pwned-title") || strings.Contains(got, "[31m") || strings.Contains(got, "52;c;") {
		t.Fatalf("OSC/CSI payload fragments leaked into toast message: %q", got)
	}
	if got != "hello world" {
		t.Fatalf("sanitized message = %q, want %q", got, "hello world")
	}
}

func TestToastStack_ThemesNoColorAnd80Cols(t *testing.T) {
	ts := NewToastStack()
	_, _ = ts.Info("first notice")
	_, _ = ts.Success("second notice")
	_, _ = ts.Warn("third notice with a very long message that must cleanly truncate to fit inside an 80-column terminal without wrapping")
	_, _ = ts.Error("fourth notice triggers overflow count")

	// Verify WCAG-AA contrast >= 4.5 for every toast level in dark and light modes.
	for _, level := range []ToastLevel{ToastInfo, ToastSuccess, ToastWarn, ToastError} {
		darkRatio := theme.ContrastRatio(toastColor(level, theme.ModeDark), theme.Surface)
		if darkRatio < theme.ContrastBodyText {
			t.Errorf("dark mode %s contrast = %.2f < %.1f", level, darkRatio, theme.ContrastBodyText)
		}
		lightRatio := theme.ContrastRatio(toastColor(level, theme.ModeLight), theme.LightSurface)
		if lightRatio < theme.ContrastBodyText {
			t.Errorf("light mode %s contrast = %.2f < %.1f", level, lightRatio, theme.ContrastBodyText)
		}
	}

	// NO_COLOR must emit zero ANSI escapes and preserve explicit text labels (TUI-18).
	noColorView := ts.View(80, theme.Caps{NoColor: true}, theme.ModeDark)
	if strings.Contains(noColorView, "\x1b") {
		t.Fatalf("NO_COLOR toast view contained ANSI escape sequences: %q", noColorView)
	}
	for _, want := range []string{"ok", "warn", "error", "+1 more notifications"} {
		if !strings.Contains(noColorView, want) {
			t.Fatalf("NO_COLOR toast view missing %q:\n%s", want, noColorView)
		}
	}

	// Both dark and light views fit strictly within 80 columns.
	for _, mode := range []theme.Mode{theme.ModeDark, theme.ModeLight} {
		v := ts.View(80, theme.Caps{TrueColor: true}, mode)
		for i, line := range strings.Split(v, "\n") {
			if w := lipgloss.Width(line); w > 80 {
				t.Errorf("mode=%s toast line %d width=%d > 80: %q", mode, i, w, line)
			}
		}
	}

	// ASCII fallback uses ASCII badges only.
	asciiView := ts.ViewWithASCII(80, theme.Caps{NoColor: true}, theme.ModeDark, true)
	if !strings.Contains(asciiView, "[ok]") || !strings.Contains(asciiView, "[warn]") || !strings.Contains(asciiView, "[err]") {
		t.Fatalf("ASCII toast view missing expected ASCII badges:\n%s", asciiView)
	}
}
