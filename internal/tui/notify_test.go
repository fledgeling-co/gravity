package tui

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

func TestAlertNotifierOffAndBell(t *testing.T) {
	var buf bytes.Buffer
	desktopCalls := 0
	execFn := func(ctx context.Context, name string, args ...string) error {
		desktopCalls++
		return nil
	}

	off := NewAlertNotifier(NotifyConfig{Mode: NotifyOff, Writer: &buf, ExecCmd: execFn, GOOS: "darwin"})
	off.Notify(NotifyTurnComplete, "Done", "All tests passed")
	if buf.Len() != 0 || desktopCalls != 0 {
		t.Fatalf("NotifyOff should emit nothing: buf=%q desktop=%d", buf.String(), desktopCalls)
	}

	bell := NewAlertNotifier(NotifyConfig{Mode: NotifyBell, Writer: &buf, ExecCmd: execFn, GOOS: "darwin"})
	bell.Notify(NotifyTurnComplete, "Done", "Ready")
	if buf.String() != "\a" || desktopCalls != 0 {
		t.Fatalf("NotifyBell = (%q, desktop=%d), want BEL and 0 desktop", buf.String(), desktopCalls)
	}
}

func TestAlertNotifierFocusSuppression(t *testing.T) {
	if focused, ok := ParseFocusEvent("\x1b[I"); !ok || !focused {
		t.Fatalf("ParseFocusEvent(focus in) = (%v, %v)", focused, ok)
	}
	if focused, ok := ParseFocusEvent("\x1b[O"); !ok || focused {
		t.Fatalf("ParseFocusEvent(focus out) = (%v, %v)", focused, ok)
	}
	if _, ok := ParseFocusEvent("plain"); ok {
		t.Fatal("ParseFocusEvent accepted non-focus sequence")
	}

	var buf bytes.Buffer
	var calls []string
	execFn := func(ctx context.Context, name string, args ...string) error {
		calls = append(calls, name)
		return nil
	}
	n := NewAlertNotifier(NotifyConfig{
		Mode:     NotifyAuto,
		Writer:   &buf,
		TermProg: "iTerm.app",
		GOOS:     "darwin",
		ExecCmd:  execFn,
	})

	// When focused: terminal OSC 9 still fires, desktop popup is suppressed (TUI-27).
	n.SetFocused(true)
	n.Notify(NotifyTurnComplete, "Gravity", "Finished build")
	if len(calls) != 0 {
		t.Fatalf("focused terminal should suppress desktop popup, got %v", calls)
	}
	if !strings.HasPrefix(buf.String(), "\x1b]9;") || !strings.HasSuffix(buf.String(), "\x07") {
		t.Fatalf("expected OSC 9 sequence on iTerm.app, got %q", buf.String())
	}

	// When unfocused: desktop popup fires!
	n.SetFocused(false)
	n.Notify(NotifyApproval, "Gravity", "Approve npm test")
	if len(calls) != 1 || calls[0] != "osascript" {
		t.Fatalf("unfocused terminal should invoke osascript, got %v", calls)
	}

	// NotifyDesktop mode also suppresses when focused.
	calls = nil
	desk := NewAlertNotifier(NotifyConfig{Mode: NotifyDesktop, GOOS: "linux", ExecCmd: execFn})
	desk.SetFocused(true)
	desk.Notify(NotifyTurnComplete, "Done", "body")
	if len(calls) != 0 {
		t.Fatalf("NotifyDesktop while focused should suppress popup, got %v", calls)
	}
	desk.SetFocused(false)
	desk.Notify(NotifyTurnComplete, "Done", "body")
	if len(calls) != 1 || calls[0] != "notify-send" {
		t.Fatalf("NotifyDesktop unfocused on linux should call notify-send, got %v", calls)
	}
}

func TestAlertNotifierMinSecondsThreshold(t *testing.T) {
	var buf bytes.Buffer
	n := NewAlertNotifier(NotifyConfig{
		Mode:       NotifyBell,
		MinSeconds: 15,
		Writer:     &buf,
	})
	if n.NotifyIfElapsed(NotifyTurnComplete, 5*time.Second, "Done", "fast") {
		t.Fatal("fast turn under min_seconds should not notify")
	}
	if buf.Len() != 0 {
		t.Fatalf("unexpected write for short turn: %q", buf.String())
	}
	if !n.NotifyIfElapsed(NotifyTurnComplete, 16*time.Second, "Done", "slow") {
		t.Fatal("turn exceeding min_seconds should notify")
	}
	// Approval alerts ignore min_seconds and notify immediately.
	buf.Reset()
	if !n.NotifyIfElapsed(NotifyApproval, 1*time.Second, "Approval", "npm test") || buf.String() != "\a" {
		t.Fatal("approval alert should fire immediately regardless of elapsed time")
	}
}

func TestAlertNotifierOSC777AndInjectionSanitization(t *testing.T) {
	var buf bytes.Buffer
	var gotName string
	var gotArgs []string
	execFn := func(ctx context.Context, name string, args ...string) error {
		gotName = name
		gotArgs = append([]string(nil), args...)
		return nil
	}

	evilTitle := "evil\"; do shell script \"rm -rf /\"\x1b]0;pwn\x07;extra"
	evilBody := "--urgency=critical\n\x1b[2Jhello\x00world"

	// Darwin: verify argv-only osascript (title/body never interpolated into script source!)
	darwinN := NewAlertNotifier(NotifyConfig{
		Mode:    NotifyAuto,
		Sound:   true,
		Writer:  &buf,
		Term:    "xterm-kitty",
		GOOS:    "darwin",
		ExecCmd: execFn,
	})
	darwinN.Notify(NotifyTurnComplete, evilTitle, evilBody)

	// OSC 777 must have no embedded raw ESC/BEL/semicolons in payload fields.
	osc := buf.String()
	if !strings.HasPrefix(osc, "\x1b]777;notify;") || !strings.HasSuffix(osc, "\x07") {
		t.Fatalf("expected OSC 777 sequence on kitty, got %q", osc)
	}
	inner := strings.TrimSuffix(strings.TrimPrefix(osc, "\x1b]777;notify;"), "\x07")
	if strings.ContainsAny(inner, "\x1b\x07\x00\n\r") {
		t.Fatalf("OSC 777 payload leaked control characters: %q", inner)
	}
	if strings.Contains(inner, "pwn") || strings.Contains(inner, "[2J") {
		t.Fatalf("OSC 777 payload leaked stripped CSI/OSC sequence text: %q", inner)
	}
	if strings.Count(inner, ";") != 1 {
		t.Fatalf("OSC 777 payload allowed semicolon injection: %q", inner)
	}

	if gotName != "osascript" {
		t.Fatalf("got binary %q, want osascript", gotName)
	}
	// Script arguments must NOT contain attacker text; attacker text appears strictly after "--".
	sepIdx := -1
	for i, a := range gotArgs {
		if a == "--" {
			sepIdx = i
			break
		}
		if strings.Contains(a, "rm -rf") || strings.Contains(a, "pwn") {
			t.Fatalf("untrusted text interpolated into osascript source arg %q", a)
		}
	}
	if sepIdx < 0 || sepIdx+2 >= len(gotArgs) {
		t.Fatalf("expected '-- <title> <body>' in osascript args: %v", gotArgs)
	}
	// Sound flag included in AppleScript template.
	if !strings.Contains(strings.Join(gotArgs[:sepIdx], " "), `sound name "Glass"`) {
		t.Fatalf("expected sound name in osascript args: %v", gotArgs)
	}

	// Linux: verify "--" end-of-options sentinel protects against flag injection.
	gotArgs = nil
	linuxN := NewAlertNotifier(NotifyConfig{Mode: NotifyDesktop, GOOS: "linux", ExecCmd: execFn})
	linuxN.Notify(NotifyTurnComplete, "--icon=evil", evilBody)
	if gotName != "notify-send" {
		t.Fatalf("got binary %q, want notify-send", gotName)
	}
	if len(gotArgs) < 4 || gotArgs[1] != "--" || gotArgs[2] != "--icon=evil" {
		t.Fatalf("linux notify-send missing '--' sentinel before title: %v", gotArgs)
	}
}
