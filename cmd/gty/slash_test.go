package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/session"
)

func TestSlashCommandsAllTUI14Wired(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("GEMINI_API_BIN", "/nonexistent/gemini-api")

	cwd := t.TempDir()
	convo := newTuiConvo(cwd)
	info := commandInfo(cwd, func() string { return "gemini-4-argon" }, convo)

	// /agents reports configured subagent kinds and caps.
	out, ok := info("/agents", "")
	if !ok || !strings.Contains(out, "explore") || !strings.Contains(out, "worker") || !strings.Contains(out, "review") {
		t.Fatalf("/agents ok=%v out=%q", ok, out)
	}

	// /fork before a session explains clearly; with a session it forks on disk.
	out, ok = info("/fork", "")
	if !ok || !strings.Contains(out, "no active session") {
		t.Fatalf("/fork empty ok=%v out=%q", ok, out)
	}
	sess, err := session.Create(session.DefaultRoot(), "tui-src")
	if err != nil {
		t.Fatalf("Create session: %v", err)
	}
	_ = sess.Append(session.Event{Type: session.EventUserTurn, Turn: 1, Data: map[string]any{"text": "hi"}})
	convo.sess = sess
	convo.turn = 1
	defer sess.Close()

	out, ok = info("/fork", "tui-branch")
	if !ok || !strings.Contains(out, "tui-branch") {
		t.Fatalf("/fork active ok=%v out=%q", ok, out)
	}
	if _, err := session.Open(session.DefaultRoot(), "tui-branch"); err != nil {
		t.Fatalf("forked session not persisted at %s: %v", filepath.Join(session.DefaultRoot(), "tui-branch"), err)
	}

	// Every Gemini API slash command is owned by commandInfo (no help-only fallback)
	// and captures actionable errors cleanly without touching stderr.
	for _, tc := range []struct {
		cmd, arg, want string
	}{
		{"/research", "what changed in Go", "api-key"},
		{"/image", "", "needs a prompt"},
		{"/analyze", "", "needs a file path"},
		{"/files", "list", "api-key"},
		{"/tts", "hello", "gemini-api"},
		{"/video", "sunset", "gemini-api"},
		{"/transcribe", "clip.wav", "gemini-api"},
	} {
		got, handled := info(tc.cmd, tc.arg)
		if !handled {
			t.Errorf("%s was not handled by commandInfo", tc.cmd)
		}
		if !strings.Contains(strings.ToLower(got), strings.ToLower(tc.want)) {
			t.Errorf("%s %q = %q, want substring %q", tc.cmd, tc.arg, got, tc.want)
		}
	}
}
