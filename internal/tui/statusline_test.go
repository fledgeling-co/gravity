package tui

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/sandbox"
	"github.com/fledgeling-co/gravity/internal/theme"
)

func TestRenderStatuslineAlwaysVisibleIdleAndSanitized(t *testing.T) {
	state := StatuslineState{
		Model:         "gemini-4-argon",
		Thinking:      "high",
		Mode:          "accept-edits",
		Branch:        "feat/prd-v2\x1b]0;pwn\x07",
		SessionTitle:  "Fix auth\x1b[2J",
		ContextPct:    24,
		SessionTokens: 4100,
		SessionCost:   0.04,
		Priced:        true,
		Running:       false, // idle: MUST still render all chrome!
		QueuedCount:   2,
	}

	for _, tc := range []struct {
		name  string
		caps  theme.Caps
		mode  theme.Mode
		width int
	}{
		{"dark-160", theme.Caps{TrueColor: true}, theme.ModeDark, 160},
		{"light-160", theme.Caps{TrueColor: true}, theme.ModeLight, 160},
		{"nocolor-80", theme.Caps{NoColor: true}, theme.ModeDark, 80},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := theme.NewStylesForMode(tc.caps, tc.mode)
			out := RenderStatusline(st, tc.width, state, "custom\x1b]52;c;ZXY=\x07ok")
			if lipgloss.Width(out) > tc.width {
				t.Fatalf("statusline width %d exceeded %d: %q", lipgloss.Width(out), tc.width, out)
			}
			plain := ansiStrip.ReplaceAllString(out, "")
			for _, bad := range []string{"\x1b]0;", "\x1b]52;", "\x1b[2J", "\x07"} {
				if strings.Contains(out, bad) {
					t.Fatalf("control sequence %q leaked into statusline: %q", bad, out)
				}
			}
			for _, want := range []string{"gemini-4-argon", "24% ctx", "4.1k tok", "$0.04"} {
				if tc.width >= 100 && !strings.Contains(plain, want) {
					t.Errorf("statusline missing %q: %q", want, plain)
				}
			}
			if tc.width >= 120 && !strings.Contains(plain, "git:feat/prd-v2") {
				t.Errorf("statusline missing git branch: %q", plain)
			}
		})
	}
}

// SBX-5 fail-closed: ui.statusline_command MUST refuse unsandboxed execution.
func TestRunStatuslineCommandRefusesUnsandboxed(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran.txt")
	for _, state := range []sandbox.State{"", sandbox.StateNone, sandbox.StateHostDeclared, sandbox.StatePartial} {
		_, err := RunStatuslineCommand(context.Background(), StatuslineExecConfig{
			Command:      "echo pwned > " + marker,
			WorkDir:      dir,
			Home:         dir,
			SandboxState: state,
		}, StatuslineState{Model: "gemini-4"})
		var ge *errs.Error
		if !errors.As(err, &ge) || ge.Reason != errs.ReasonSandboxUnavailable {
			t.Fatalf("state %q: got err=%v, want SANDBOX_UNAVAILABLE", state, err)
		}
		if _, statErr := os.Stat(marker); statErr == nil {
			t.Fatalf("state %q: command executed despite refusal", state)
		}
	}
}

func hasFullOSSandbox() bool {
	if runtime.GOOS == "darwin" {
		_, err := exec.LookPath("sandbox-exec")
		return err == nil
	}
	if runtime.GOOS == "linux" {
		_, err := exec.LookPath("bwrap")
		return err == nil
	}
	return false
}

// TUI-28: live sandboxed statusline command receives JSON state on stdin, strips
// Gravity API keys, blocks writes (read-only), sanitizes ANSI/secrets, and enforces 200ms timeout.
func TestRunStatuslineCommandSandboxedJSONTimeoutAndSanitize(t *testing.T) {
	if !hasFullOSSandbox() {
		t.Skip("no OS sandbox binary (sandbox-exec/bwrap) on this host")
	}
	dir := t.TempDir()
	t.Setenv("GEMINI_API_KEY", "AIzaSyA1234567890abcdefghijklmnopqrstuv")

	// 1. Reads JSON stdin, verifies GEMINI_API_KEY is stripped, sanitizes ANSI + secrets.
	out, err := RunStatuslineCommand(context.Background(), StatuslineExecConfig{
		Command:      `input=$(cat); printf '\033[31m\033]0;evil\007ok:%s:env=%s:sec=AIzaSyA1234567890abcdefghijklmnopqrstuv\nignored-line2\n' "$(printf '%s' "$input" | grep -o 'gemini-4-argon')" "$GEMINI_API_KEY"`,
		WorkDir:      dir,
		Home:         dir,
		SandboxState: sandbox.StateBwrap,
	}, StatuslineState{Model: "gemini-4-argon", ContextPct: 12})
	if err != nil {
		t.Fatalf("sandboxed statusline failed: %v", err)
	}
	if !strings.Contains(out, "ok:gemini-4-argon:env=:") {
		t.Fatalf("unexpected statusline output: %q", out)
	}
	if strings.Contains(out, "AIzaSy") {
		t.Fatalf("secret leaked in statusline output: %q", out)
	}
	if strings.ContainsAny(out, "\x1b\x07\n") || strings.Contains(out, "evil") || strings.Contains(out, "ignored-line2") {
		t.Fatalf("escape sequence or second line leaked: %q", out)
	}

	// 2. Read-only sandbox refuses file writes inside workspace.
	writeTarget := filepath.Join(dir, "should-not-exist.txt")
	_, writeErr := RunStatuslineCommand(context.Background(), StatuslineExecConfig{
		Command:      "echo hacked > " + writeTarget,
		WorkDir:      dir,
		Home:         dir,
		SandboxState: sandbox.StateBwrap,
	}, StatuslineState{Model: "gemini-4"})
	if writeErr == nil {
		t.Fatal("read-only sandbox allowed statusline command to write file")
	}
	if _, statErr := os.Stat(writeTarget); statErr == nil {
		t.Fatal("statusline command created file inside read-only sandbox")
	}

	// 3. Hard 200ms timeout kills slow command cleanly.
	start := time.Now()
	_, timeoutErr := RunStatuslineCommand(context.Background(), StatuslineExecConfig{
		Command:      "sleep 5",
		WorkDir:      dir,
		Home:         dir,
		SandboxState: sandbox.StateBwrap,
	}, StatuslineState{Model: "gemini-4"})
	elapsed := time.Since(start)
	if timeoutErr == nil || !strings.Contains(timeoutErr.Error(), "timed out") {
		t.Fatalf("expected timeout error, got %v", timeoutErr)
	}
	if elapsed > 1500*time.Millisecond {
		t.Fatalf("statusline timeout took %s, expected <= 1.5s", elapsed)
	}

	// 4. Process-group SIGKILL terminates children even when SIGTERM is ignored.
	start2 := time.Now()
	_, termIgnoreErr := RunStatuslineCommand(context.Background(), StatuslineExecConfig{
		Command:      "trap '' TERM; sleep 5",
		WorkDir:      dir,
		Home:         dir,
		SandboxState: sandbox.StateBwrap,
	}, StatuslineState{Model: "gemini-4"})
	elapsed2 := time.Since(start2)
	if termIgnoreErr == nil || !strings.Contains(termIgnoreErr.Error(), "timed out") {
		t.Fatalf("expected timeout error for SIGTERM-ignoring child, got %v", termIgnoreErr)
	}
	if elapsed2 > 1500*time.Millisecond {
		t.Fatalf("SIGTERM-ignoring child took %s, expected <= 1.5s", elapsed2)
	}
}
