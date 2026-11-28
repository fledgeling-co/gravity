package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/daemon"
	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/session"
	"github.com/fledgeling-co/gravity/internal/tui"
)

// TestHelperCmdBgSupervisor is re-executed by TestBgCLICommandsEndToEnd when
// GRAVITY_TEST_CMD_BG_HELPER=1 to test cmdBgStartIn + runBgSupervisorWithTurn
// end-to-end with a real detached OS process.
func TestHelperCmdBgSupervisor(t *testing.T) {
	if os.Getenv("GRAVITY_TEST_CMD_BG_HELPER") != "1" {
		return
	}
	code := runBgSupervisorWithTurn(
		[]string{"--prompt", "initial task", "--keep-idle"},
		func(ctx context.Context, prompt string, emit func(string)) error {
			emit("handled: " + prompt)
			emit("key check: AIzaSyCmdBgSecretKey12345678901234567890")
			return nil
		},
	)
	os.Exit(code)
}

func TestBgSessionManagerContract(t *testing.T) {
	bgRoot := t.TempDir()
	cwd := t.TempDir()

	sup, err := daemon.NewSupervisor(daemon.SupervisorOptions{
		Root:          bgRoot,
		ID:            "bg-mgr-1",
		Title:         "API Migration",
		WorkDir:       cwd,
		InitialPrompt: "migrate v2",
		KeepIdle:      true,
		RunTurn: func(ctx context.Context, prompt string, emit func(string)) error {
			emit("step1: " + prompt)
			emit("step2: done")
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewSupervisor: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- sup.Serve(ctx) }()

	// Wait until socket responds.
	mgr := newBgSessionManager(bgRoot, cwd)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := mgr.Attach(context.Background(), "bg-mgr-1"); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	infos, err := mgr.List(context.Background())
	if err != nil || len(infos) != 1 || infos[0].ID != "bg-mgr-1" {
		t.Fatalf("List: infos=%+v err=%v", infos, err)
	}

	note, err := mgr.Attach(context.Background(), "API Migration")
	if err != nil || !strings.Contains(note, "bg-mgr-1") {
		t.Fatalf("Attach by title: note=%q err=%v", note, err)
	}

	// Wait briefly for initial turn log lines.
	time.Sleep(80 * time.Millisecond)
	logs, err := mgr.Logs(context.Background(), "bg-mgr-1", 2)
	if err != nil || !strings.Contains(logs, "step2: done") {
		t.Fatalf("Logs: logs=%q err=%v", logs, err)
	}

	if err := mgr.Stop(context.Background(), "bg-mgr-1"); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	<-done

	_, err = mgr.Attach(context.Background(), "bg-mgr-1")
	var e *errs.Error
	if !errors.As(err, &e) || e.Reason != errs.ReasonDaemonUnavailable {
		t.Fatalf("expected DAEMON_UNAVAILABLE after Stop, got %v", err)
	}
}

func TestAgentsDashAdapterMergesAndLoadsSubagentThreads(t *testing.T) {
	bgRoot := t.TempDir()
	sessRoot := t.TempDir()
	cwd := t.TempDir()

	// Write a workspace .env secret to verify workspaceRedactor scrubs subagent logs.
	const envSecret = "SUPER_SECRET_WORKSPACE_TOKEN_987654"
	if err := os.WriteFile(filepath.Join(cwd, ".env"), []byte("API_TOKEN="+envSecret+"\n"), 0o600); err != nil {
		t.Fatalf("write .env: %v", err)
	}

	// Create a persisted session with nested delegate subagent events.
	sess, err := session.Create(sessRoot, "sess-sub-1")
	if err != nil {
		t.Fatalf("session.Create: %v", err)
	}
	_ = sess.Append(session.Event{
		Type: session.EventSessionStart,
		Data: map[string]any{"workdir": cwd},
	})
	_ = sess.SetTitle("Investigate indexer")
	_ = sess.Append(session.Event{
		Type: session.EventToolCall,
		Turn: 1,
		Data: map[string]any{
			"id":   "call-1",
			"name": "delegate",
			"args": map[string]any{
				"kind":   "explore",
				"prompt": "Find all callers of Reindex",
			},
		},
	})
	_ = sess.Append(session.Event{
		Type: session.EventToolResult,
		Turn: 1,
		Data: map[string]any{
			"id":     "call-1",
			"name":   "delegate",
			"output": "Found 2 callers; leaked " + envSecret + " and AIzaSyTestSecretKey123456789012345678901",
		},
	})
	_ = sess.Close()

	// Also start an in-process detached supervisor linked to its own ID.
	sup, err := daemon.NewSupervisor(daemon.SupervisorOptions{
		Root:     bgRoot,
		ID:       "bg-live-1",
		Title:    "Nightly Lint",
		WorkDir:  cwd,
		KeepIdle: true,
		RunTurn: func(ctx context.Context, prompt string, emit func(string)) error {
			emit("ok")
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewSupervisor: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- sup.Serve(ctx) }()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := daemon.Ping(context.Background(), bgRoot, "bg-live-1"); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	adapter := newAgentsDashAdapter(bgRoot, sessRoot, cwd)
	items, err := adapter.List(context.Background())
	if err != nil {
		t.Fatalf("adapter.List: %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("expected 2 merged items (1 bg + 1 session), got %d", len(items))
	}

	// Verify nested subagent threads extracted and scrubbed.
	threads, err := adapter.SubagentThreads(context.Background(), "sess-sub-1")
	if err != nil || len(threads) != 1 {
		t.Fatalf("SubagentThreads: len=%d err=%v", len(threads), err)
	}
	if threads[0].Kind != "explore" || threads[0].Status != "done" {
		t.Fatalf("unexpected thread header: %+v", threads[0])
	}
	if strings.Contains(threads[0].Output, envSecret) || strings.Contains(threads[0].Output, "AIzaSyTestSecretKey") {
		t.Fatalf("secret leaked in subagent thread output: %q", threads[0].Output)
	}
	if !strings.Contains(threads[0].Output, "Found 2 callers") {
		t.Fatalf("missing expected audit output: %q", threads[0].Output)
	}

	// Verify SetSettled and SetSnoozed persist on both session and bg items.
	snoozeAt := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	if err := adapter.SetSettled(context.Background(), "sess-sub-1", true); err != nil {
		t.Fatalf("SetSettled session: %v", err)
	}
	if err := adapter.SetSnoozed(context.Background(), "bg-live-1", snoozeAt); err != nil {
		t.Fatalf("SetSnoozed bg: %v", err)
	}
	if sum, err := session.Inspect(sessRoot, "sess-sub-1"); err != nil || !sum.Settled {
		t.Fatalf("expected sess-sub-1 settled=true, got %+v err=%v", sum, err)
	}
	if m, err := daemon.Inspect(bgRoot, "bg-live-1"); err != nil || !m.SnoozedUntil.Equal(snoozeAt) {
		t.Fatalf("expected bg-live-1 snoozed=%v, got %+v err=%v", snoozeAt, m, err)
	}

	// Stop detached session via adapter.
	if err := adapter.Stop(context.Background(), "bg-live-1"); err != nil {
		t.Fatalf("adapter.Stop: %v", err)
	}
	<-done
}

func TestBgCLICommandsEndToEnd(t *testing.T) {
	bgRoot := t.TempDir()
	sessRoot := t.TempDir()
	cwd := t.TempDir()

	bin, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}

	// 1. Start a real detached child via cmdBgStartIn.
	t.Setenv("GRAVITY_TEST_CMD_BG_HELPER", "1")
	var out, errBuf bytes.Buffer
	code := cmdBgStartIn(bgRoot, cwd, cli.Invocation{
		Flags: map[string]string{
			"id":     "bg-cli-1",
			"title":  "CLI Detached Run",
			"prompt": "initial task",
		},
	}, bin, []string{"-test.run=^TestHelperCmdBgSupervisor$"}, &out, &errBuf)
	if code != outcome.ExitDone {
		t.Fatalf("cmdBgStartIn failed (code=%d): stderr=%s", code, errBuf.String())
	}
	t.Cleanup(func() { _ = daemon.Stop(context.Background(), bgRoot, "bg-cli-1") })
	if !strings.Contains(out.String(), "bg-cli-1") {
		t.Fatalf("unexpected start output: %q", out.String())
	}

	// 2. Queue a follow-up prompt via cmdBgQueueIn.
	out.Reset()
	errBuf.Reset()
	code = cmdBgQueueIn(bgRoot, cli.Invocation{
		Command:     "bg-cli-1",
		Positionals: []string{"follow", "up", "prompt"},
	}, &out, &errBuf)
	if code != outcome.ExitDone {
		t.Fatalf("cmdBgQueueIn failed (code=%d): stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "queued prompt into bg-cli-1") {
		t.Fatalf("unexpected queue output: %q", out.String())
	}

	// Wait until queued prompt is handled.
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		var probe bytes.Buffer
		_ = daemon.Logs(context.Background(), bgRoot, "bg-cli-1", daemon.LogOptions{}, &probe)
		if strings.Contains(probe.String(), "handled: follow up prompt") {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}

	// 3. Read redacted logs via cmdBgLogsIn --tail.
	out.Reset()
	errBuf.Reset()
	code = cmdBgLogsIn(bgRoot, cwd, cli.Invocation{
		Command: "bg-cli-1",
		Flags:   map[string]string{"tail": "5"},
	}, &out, &errBuf)
	if code != outcome.ExitDone {
		t.Fatalf("cmdBgLogsIn failed (code=%d): stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "handled: follow up prompt") {
		t.Fatalf("cmdBgLogsIn missed output:\n%s", out.String())
	}
	if strings.Contains(out.String(), "AIzaSyCmdBgSecretKey") {
		t.Fatalf("secret leaked in cmdBgLogsIn:\n%s", out.String())
	}

	// 4. Attach via cmdBgAttachIn with /detach input.
	out.Reset()
	errBuf.Reset()
	code = cmdBgAttachIn(bgRoot, cli.Invocation{Command: "CLI Detached Run"}, strings.NewReader("/detach\n"), &out, &errBuf)
	if code != outcome.ExitDone {
		t.Fatalf("cmdBgAttachIn failed (code=%d): stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "handled: follow up prompt") {
		t.Fatalf("cmdBgAttachIn missed logs:\n%s", out.String())
	}

	// 5. gty agents non-TTY list and --json output.
	out.Reset()
	errBuf.Reset()
	code = cmdAgentsDashIn(bgRoot, sessRoot, cwd, cli.Invocation{}, false, &out, &errBuf, nil, nil)
	if code != outcome.ExitDone || !strings.Contains(out.String(), "bg-cli-1") {
		t.Fatalf("cmdAgentsDashIn list: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	out.Reset()
	code = cmdAgentsDashIn(bgRoot, sessRoot, cwd, cli.Invocation{Bools: map[string]bool{"json": true}}, false, &out, &errBuf, nil, nil)
	if code != outcome.ExitDone {
		t.Fatalf("cmdAgentsDashIn json failed: %d", code)
	}
	var parsed []tui.AgentSessionItem
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil || len(parsed) != 1 || parsed[0].ID != "bg-cli-1" {
		t.Fatalf("invalid agents --json output: %q err=%v", out.String(), err)
	}

	// 6. gty agents interactive TTY path dispatches onOpen when Enter picks an item.
	openedID := ""
	code = cmdAgentsDashIn(bgRoot, sessRoot, cwd, cli.Invocation{}, true, &out, &errBuf,
		func(d tui.AgentsDash) (tui.AgentsDash, error) {
			res, _ := d.Update(tea.KeyMsg{Type: tea.KeyEnter})
			return res.(tui.AgentsDash), nil
		},
		func(it tui.AgentSessionItem) int {
			openedID = it.ID
			return outcome.ExitDone
		},
	)
	if code != outcome.ExitDone || openedID != "bg-cli-1" {
		t.Fatalf("interactive cmdAgentsDashIn: code=%d openedID=%q", code, openedID)
	}

	// 7. Stop via cmdBgStopIn.
	out.Reset()
	errBuf.Reset()
	code = cmdBgStopIn(bgRoot, cli.Invocation{Command: "bg-cli-1"}, &out, &errBuf)
	if code != outcome.ExitDone || !strings.Contains(out.String(), "stopped bg-cli-1") {
		t.Fatalf("cmdBgStopIn: code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	// 8. Exercise default-root CLI wrappers cleanly against isolated XDG_STATE_HOME
	// (validating usage errors & DAEMON_UNAVAILABLE with zero process spawning).
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("GRAVITY_TEST_CMD_BG_HELPER", "")
	var sink bytes.Buffer
	if c := cmdBgStart(cli.Invocation{}, &sink); c != outcome.ExitUsage {
		t.Fatalf("cmdBgStart missing prompt = %d, want ExitUsage", c)
	}
	if c := cmdBgAttach(cli.Invocation{}, &sink); c != outcome.ExitUsage {
		t.Fatalf("cmdBgAttach missing id = %d, want ExitUsage", c)
	}
	if c := cmdBgLogs(cli.Invocation{}, &sink); c != outcome.ExitUsage {
		t.Fatalf("cmdBgLogs missing id = %d, want ExitUsage", c)
	}
	if c := cmdBgStop(cli.Invocation{}, &sink); c != outcome.ExitUsage {
		t.Fatalf("cmdBgStop missing id = %d, want ExitUsage", c)
	}
	if c := cmdBgQueue(cli.Invocation{}, &sink); c != outcome.ExitUsage {
		t.Fatalf("cmdBgQueue missing args = %d, want ExitUsage", c)
	}
	if c := cmdAgentsDash(cli.Invocation{Bools: map[string]bool{"list": true}}, &sink); c != outcome.ExitDone {
		t.Fatalf("cmdAgentsDash --list = %d, want ExitDone", c)
	}
	// Verify runBgSupervisor rejects invalid session ID fail-closed without touching network.
	t.Setenv("GRAVITY_BG_ID", "../escape")
	if c := runBgSupervisor(nil); c != outcome.ExitError {
		t.Fatalf("runBgSupervisor bad id = %d, want ExitError", c)
	}
}
