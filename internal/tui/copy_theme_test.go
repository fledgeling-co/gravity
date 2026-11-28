package tui

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"

	"github.com/fledgeling-co/gravity/internal/theme"
)

func TestRenderContextBreakdownWidthsAndThemes(t *testing.T) {
	stats := ContextStats{
		SystemTokens:        2400,
		CoreToolTokens:      3100,
		MCPToolTokens:       1500,
		SkillTokens:         800,
		InstructionTokens:   1200,
		HistoryTokens:       22000,
		TotalTokens:         31000,
		BudgetTokens:        128000,
		CachedPct:           68,
		AutoCompact:         true,
		CompactThresholdPct: 80,
	}

	for _, tc := range []struct {
		name  string
		caps  theme.Caps
		mode  theme.Mode
		width int
	}{
		{"dark-80", theme.Caps{TrueColor: true}, theme.ModeDark, 80},
		{"light-160", theme.Caps{TrueColor: true}, theme.ModeLight, 160},
		{"nocolor-80", theme.Caps{NoColor: true}, theme.ModeDark, 80},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := theme.NewStylesForMode(tc.caps, tc.mode)
			out := RenderContextBreakdown(st, stats, tc.width)
			for _, line := range strings.Split(out, "\n") {
				if lipgloss.Width(line) > tc.width {
					t.Errorf("line exceeded width %d (%d): %q", tc.width, lipgloss.Width(line), line)
				}
			}
			plain := ansiStrip.ReplaceAllString(out, "")
			for _, want := range []string{
				"31,000 / 128,000 tokens (24%)",
				"cached 68%",
				"auto-compact: on at 80%",
				"system prompt",
				"core tools",
				"mcp schemas",
				"skills",
				"instructions",
				"conversation",
			} {
				if !strings.Contains(plain, want) {
					t.Errorf("breakdown missing %q:\n%s", want, plain)
				}
			}
		})
	}
}

func TestLastAssistantTextAndCopyToClipboard(t *testing.T) {
	m := New(true)
	if _, ok := m.LastAssistantText(); ok {
		t.Fatal("empty model should have no assistant text")
	}
	m.entries = []entry{
		{kind: entUser, text: "first"},
		{kind: entText, text: "old reply"},
		{kind: entUser, text: "second"},
		{kind: entText, text: "part one"},
		{kind: entTool, tool: &toolEntry{name: "view_file"}},
		{kind: entText, text: "part two"},
	}
	got, ok := m.LastAssistantText()
	if !ok || got != "part one\n\npart two" {
		t.Fatalf("LastAssistantText = (%q, %v), want 'part one\\n\\npart two'", got, ok)
	}

	// OSC 52 + macOS pbcopy both succeed.
	var termBuf bytes.Buffer
	var clipBin, clipText string
	method, err := CopyToClipboard(context.Background(), got, CopyOptions{
		TermWriter: &termBuf,
		GOOS:       "darwin",
		LookPath:   func(name string) (string, error) { return "/usr/bin/" + name, nil },
		RunClipboard: func(ctx context.Context, name string, args []string, input string) error {
			clipBin, clipText = name, input
			return nil
		},
	})
	if err != nil {
		t.Fatalf("CopyToClipboard: %v", err)
	}
	if method != "osc52+pbcopy" || clipBin != "pbcopy" || clipText != got {
		t.Fatalf("method=%q bin=%q text=%q", method, clipBin, clipText)
	}
	wantOSC := "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(got)) + "\x07"
	if termBuf.String() != wantOSC {
		t.Fatalf("OSC 52 = %q, want %q", termBuf.String(), wantOSC)
	}

	// Linux fallback to xclip when wl-copy is absent.
	var linuxBin string
	var linuxArgs []string
	method, err = CopyToClipboard(context.Background(), "hello", CopyOptions{
		GOOS: "linux",
		LookPath: func(name string) (string, error) {
			if name == "xclip" {
				return "/usr/bin/xclip", nil
			}
			return "", errors.New("not found")
		},
		RunClipboard: func(ctx context.Context, name string, args []string, input string) error {
			linuxBin, linuxArgs = name, args
			return nil
		},
	})
	if err != nil || method != "xclip" || linuxBin != "xclip" || len(linuxArgs) != 2 {
		t.Fatalf("linux fallback: method=%q bin=%q args=%v err=%v", method, linuxBin, linuxArgs, err)
	}

	// Refuses empty text and fails loudly when no transport is available.
	if _, err := CopyToClipboard(context.Background(), "", CopyOptions{}); err == nil {
		t.Fatal("expected error for empty copy text")
	}
	if _, err := CopyToClipboard(context.Background(), "hi", CopyOptions{
		GOOS:     "linux",
		LookPath: func(string) (string, error) { return "", errors.New("missing") },
	}); err == nil {
		t.Fatal("expected error when neither OSC 52 nor OS clipboard is available")
	}
}

func TestThemeSwitchAndWCAGAA(t *testing.T) {
	for _, arg := range []string{"auto", "light", "dark", "LIGHT", "  dark "} {
		if _, err := ParseThemeMode(arg); err != nil {
			t.Errorf("ParseThemeMode(%q) failed: %v", arg, err)
		}
	}
	if _, err := ParseThemeMode("neon"); err == nil {
		t.Fatal("ParseThemeMode accepted unknown theme")
	}

	for _, mode := range []theme.Mode{theme.ModeDark, theme.ModeLight} {
		resolved, _, rep := SwitchTheme(theme.Caps{TrueColor: true}, mode)
		if resolved != mode {
			t.Fatalf("SwitchTheme(%s) resolved=%s", mode, resolved)
		}
		if !rep.AllOK {
			for _, c := range rep.Checks {
				if !c.Pass {
					t.Errorf("theme %s role %s contrast %.2f < %.2f", mode, c.Role, c.Ratio, c.MinRatio)
				}
			}
		}
	}

	// ApplyTheme switches live styles while preserving in-progress composer draft.
	m := New(true)
	m.ta.SetValue("keep my draft")
	resolved, err := m.ApplyTheme("light")
	if err != nil || resolved != theme.ModeLight {
		t.Fatalf("ApplyTheme(light) = (%q, %v)", resolved, err)
	}
	if m.ta.Value() != "keep my draft" {
		t.Fatalf("ApplyTheme dropped draft: %q", m.ta.Value())
	}
	if _, err := m.ApplyTheme("invalid"); err == nil {
		t.Fatal("ApplyTheme accepted invalid mode")
	}

	// NO_COLOR keeps rendered styles plain even when switching to light mode.
	_, plainStyles, _ := SwitchTheme(theme.Caps{NoColor: true}, theme.ModeLight)
	if rendered := plainStyles.Accent.Render("hello"); strings.ContainsRune(rendered, '\x1b') {
		t.Fatalf("NO_COLOR theme emitted ANSI escape: %q", rendered)
	}
}
