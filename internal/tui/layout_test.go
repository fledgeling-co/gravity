package tui

import (
	"regexp"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Layout tests render the real View at a real terminal size and assert on the
// design of record (docs/design/tui/specs/main-empty.json): header at the top,
// the full-width input at the bottom with its shelves, the keybar below it, and
// the palette or a picker directly above the input.

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]`)

func plainLines(m Model) []string {
	return strings.Split(ansiRe.ReplaceAllString(m.View(), ""), "\n")
}

func sized(w, h int, opts ...Option) Model {
	m := New(true, append([]Option{WithContext("gemini-test", "ask", "/w")}, opts...)...)
	return upd(m, tea.WindowSizeMsg{Width: w, Height: h})
}

// boxTop is the input box's top border: the last ╭ on screen (a palette or
// picker panel above it has its own border).
func boxTop(lines []string) int {
	for i := len(lines) - 1; i >= 0; i-- {
		if strings.HasPrefix(lines[i], "╭") {
			return i
		}
	}
	return -1
}

func TestLayout_FillsHeightInputAtBottom(t *testing.T) {
	for _, sz := range [][2]int{{100, 30}, {80, 24}} {
		m := sized(sz[0], sz[1])
		lines := plainLines(m)
		if len(lines) != sz[1] {
			t.Fatalf("%dx%d: view has %d lines, want exactly %d", sz[0], sz[1], len(lines), sz[1])
		}
		if !strings.Contains(lines[len(lines)-1], "shift+tab mode") {
			t.Fatalf("%dx%d: last line is not the keybar: %q", sz[0], sz[1], lines[len(lines)-1])
		}
		top := boxTop(lines)
		if top != len(lines)-4 {
			t.Fatalf("%dx%d: input box starts at line %d, want %d (box + keybar at the bottom)", sz[0], sz[1], top, len(lines)-4)
		}
		if lines[0] != "gravity" {
			t.Fatalf("%dx%d: header is not at the top: %q", sz[0], sz[1], lines[0])
		}
	}
}

func TestLayout_InputIsFullWidthWithShelves(t *testing.T) {
	m := sized(100, 30)
	lines := plainLines(m)
	top := boxTop(lines)
	for i := top; i < top+3; i++ {
		if w := lipgloss.Width(lines[i]); w != 100 {
			t.Fatalf("box line %d is %d wide, want the full 100: %q", i-top, w, lines[i])
		}
	}
	if !strings.Contains(lines[top], "ask every edit") || !strings.Contains(lines[top], "gemini-test") {
		t.Fatalf("top border missing mode chip / model: %q", lines[top])
	}
	if !strings.Contains(lines[top+2], "context") || !strings.Contains(lines[top+2], "$") {
		t.Fatalf("bottom rule missing the context and cost shelf: %q", lines[top+2])
	}
}

func TestLayout_PaletteSitsAboveInput(t *testing.T) {
	m := sized(100, 30)
	m = typeStr(m, "/m")
	lines := plainLines(m)
	top := boxTop(lines)
	above := strings.Join(lines[max(0, top-9):top], "\n")
	if !strings.Contains(above, "commands") || !strings.Contains(above, "/model") {
		t.Fatalf("palette is not directly above the input:\n%s", above)
	}
	if len(lines) != 30 {
		t.Fatalf("view grew past the terminal height with the palette open: %d lines", len(lines))
	}
}

func TestLayout_AnimationAboveTitleThenResolves(t *testing.T) {
	m := New(false, WithContext("gemini-test", "ask", "/w"))
	if m.noSplash {
		t.Skip("no colour in this environment, so the launch animation is skipped")
	}
	m = upd(m, tea.WindowSizeMsg{Width: 100, Height: 30})
	for i := 0; i < 10; i++ {
		m = upd(m, tickMsg{})
	}
	mid := strings.Join(plainLines(m), "\n")
	titleAt := strings.Index(mid, "\ngravity\n")
	if titleAt < 0 || strings.TrimSpace(mid[:titleAt]) == "" {
		t.Fatalf("while playing, the animation is not above the title:\n%s", mid)
	}
	for i := 0; i < 200; i++ {
		m = upd(m, tickMsg{})
	}
	done := strings.Join(plainLines(m), "\n")
	if strings.Contains(done, "g r a v i t y") {
		t.Fatalf("after settling, the animation's wordmark is still shown beside the title:\n%s", done)
	}
}
