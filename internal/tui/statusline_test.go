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

// Regression b6-004 (macOS): readOnlySeatbeltProfile must emit deny rules for
// BOTH raw and symlink-resolved HOME variants, blocking reads of ~/.ssh under
// a symlinked HOME.
func TestReadOnlySeatbeltProfileCoversSymlinkedHome(t *testing.T) {
	base := t.TempDir()
	realHome := filepath.Join(base, "real-home")
	linkHome := filepath.Join(base, "link-home")
	sshDir := filepath.Join(realHome, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(sshDir, "id_rsa")
	if err := os.WriteFile(secretFile, []byte("PRIVATE-KEY-SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realHome, linkHome); err != nil {
		t.Fatal(err)
	}
	canonRealHome, err := filepath.EvalSymlinks(realHome)
	if err != nil {
		t.Fatal(err)
	}

	prof := readOnlySeatbeltProfile(linkHome)
	wantRaw := filepath.Join(linkHome, ".ssh")
	wantCanon := filepath.Join(canonRealHome, ".ssh")
	if !strings.Contains(prof, wantRaw) {
		t.Errorf("Seatbelt profile missing raw HOME deny path %q:\n%s", wantRaw, prof)
	}
	if !strings.Contains(prof, wantCanon) {
		t.Errorf("Seatbelt profile missing canonical HOME deny path %q:\n%s", wantCanon, prof)
	}

	// Live sandbox-exec enforcement on macOS: reading through canonical path must fail.
	if runtime.GOOS == "darwin" && hasFullOSSandbox() {
		out, runErr := RunStatuslineCommand(context.Background(), StatuslineExecConfig{
			Command:      "cat " + filepath.Join(canonRealHome, ".ssh", "id_rsa"),
			WorkDir:      base,
			Home:         linkHome,
			SandboxState: sandbox.StateBwrap,
		}, StatuslineState{Model: "gemini-4"})
		if runErr == nil || strings.Contains(out, "PRIVATE-KEY-SECRET") {
			t.Fatalf("Seatbelt allowed reading ~/.ssh under symlinked HOME: out=%q err=%v", out, runErr)
		}
	}
}

// Regression b6-004 (Linux): statuslineLinuxBwrapArgs must isolate /tmp, mask
// existing SBX-3 credential dirs/files under workDir when workDir is $HOME or
// an ancestor of $HOME, and fail closed when workDir targets a credential path.
func TestStatuslineLinuxBwrapMasksCredentialsAndIsolatesTmp(t *testing.T) {
	base := t.TempDir()
	realHome := filepath.Join(base, "home", "alice")
	linkHome := filepath.Join(base, "symhome")
	sshDir := filepath.Join(realHome, ".ssh")
	gcloudDir := filepath.Join(realHome, ".config", "gcloud")
	netrcFile := filepath.Join(realHome, ".netrc")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(gcloudDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(netrcFile, []byte("machine api password secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realHome, linkHome); err != nil {
		t.Fatal(err)
	}
	canonHome, err := filepath.EvalSymlinks(realHome)
	if err != nil {
		t.Fatal(err)
	}

	hasPair := func(args []string, a, b string) bool {
		for i := 0; i+1 < len(args); i++ {
			if args[i] == a && args[i+1] == b {
				return true
			}
		}
		return false
	}
	hasTriple := func(args []string, a, b, c string) bool {
		for i := 0; i+2 < len(args); i++ {
			if args[i] == a && args[i+1] == b && args[i+2] == c {
				return true
			}
		}
		return false
	}

	// 1. workDir == symlinked $HOME (and ancestor of $HOME) must mask credentials + mount --tmpfs /tmp.
	for _, wd := range []string{linkHome, base} {
		args, err := statuslineLinuxBwrapArgs(wd, linkHome, []string{"sh", "-c", "echo ok"})
		if err != nil {
			t.Fatalf("statuslineLinuxBwrapArgs(%q) failed: %v", wd, err)
		}
		if !hasPair(args, "--tmpfs", "/tmp") {
			t.Errorf("workDir=%q missing --tmpfs /tmp: %v", wd, args)
		}
		if !hasPair(args, "--tmpfs", filepath.Join(canonHome, ".ssh")) {
			t.Errorf("workDir=%q missing --tmpfs mask for .ssh: %v", wd, args)
		}
		if !hasPair(args, "--tmpfs", filepath.Join(canonHome, ".config", "gcloud")) {
			t.Errorf("workDir=%q missing --tmpfs mask for .config/gcloud: %v", wd, args)
		}
		if !hasTriple(args, "--ro-bind", "/dev/null", filepath.Join(canonHome, ".netrc")) {
			t.Errorf("workDir=%q missing --ro-bind /dev/null mask for .netrc: %v", wd, args)
		}
	}

	// 2. workDir directly inside ~/.ssh must fail closed with SANDBOX_UNAVAILABLE.
	_, err = statuslineLinuxBwrapArgs(sshDir, linkHome, []string{"sh", "-c", "ls"})
	var ge *errs.Error
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonSandboxUnavailable {
		t.Fatalf("workDir=%q: expected SANDBOX_UNAVAILABLE, got %v", sshDir, err)
	}
}
