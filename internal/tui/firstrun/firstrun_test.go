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
