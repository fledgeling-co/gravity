package firstrun

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/theme"
)

func TestViewDefaultsAndThinking(t *testing.T) {
	st := theme.NewStyles(theme.Caps{NoColor: true})
	out := View(st, 80, Context{})
	for _, want := range []string{"gravity", "a coding agent for gemini", "gemini", "/help", "/model", "/usage"} {
		if !strings.Contains(out, want) {
			t.Errorf("default first-run view missing %q:\n%s", want, out)
		}
	}
	withThink := View(st, 80, Context{Model: "gemini-4-argon", Thinking: "high", Dir: "/tmp/proj", Anim: "FRAME"})
	if !strings.Contains(withThink, "gemini-4-argon · high") || !strings.Contains(withThink, "FRAME") {
		t.Errorf("thinking/anim missing:\n%s", withThink)
	}
}

func TestViewTildeAndMiddleCut(t *testing.T) {
	st := theme.NewStyles(theme.Caps{NoColor: true})
	home, err := os.UserHomeDir()
	if err == nil && home != "" {
		dir := filepath.Join(home, "Dev", "very", "deeply", "nested", "project", "directory", "name")
		out := View(st, 60, Context{Model: "gemini-4-hydrogen", Dir: dir})
		if !strings.Contains(out, "~") || !strings.Contains(out, "…") {
			t.Errorf("expected tilde and middle-cut ellipsis at width 60:\n%s", out)
		}
	}
	if got := middleCut("abcdef", 1); got != "…" {
		t.Errorf("middleCut(len 1) = %q, want …", got)
	}
	if got := middleCut("abc", 10); got != "abc" {
		t.Errorf("middleCut(short) = %q, want abc", got)
	}
	if got := middleCut("abcdefghij", 5); len([]rune(got)) != 5 || !strings.Contains(got, "…") {
		t.Errorf("middleCut(10, 5) = %q", got)
	}
}

// Regression b6-002: untrusted Model, Thinking, and Dir (e.g. a cloned repo
// path embedding ANSI/OSC/8-bit C1/BiDi escapes) must be sanitized before render.
func TestViewSanitizesUntrustedContext(t *testing.T) {
	st := theme.NewStyles(theme.Caps{NoColor: true})
	out := View(st, 120, Context{
		Model:    "gemini\x1b[31m-4\u009b2J",
		Thinking: "high\x1b]52;c;ZXY=\x07",
		Dir:      "/tmp/repo-\x1b]0;pwned\x1b\\-\u009d52;c;abc\u009c-\u202eevil",
	})
	for _, r := range out {
		if (r < 0x20 && r != '\n') || r == 0x7f || (r >= 0x80 && r <= 0x9f) || r == 0x202e {
			t.Fatalf("control/bidi rune U+%04X leaked into firstrun.View: %q", r, out)
		}
	}
	for _, payload := range []string{"[31m", "]52;", "pwned", "ZXY=", "2J"} {
		if strings.Contains(out, payload) {
			t.Fatalf("escape payload %q leaked into firstrun.View:\n%s", payload, out)
		}
	}
	if !strings.Contains(out, "gemini-4 · high") {
		t.Fatalf("expected clean printable model/thinking text:\n%s", out)
	}
}
