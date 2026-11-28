package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fledgeling-co/gravity/internal/account"
	"github.com/fledgeling-co/gravity/internal/agydrive"
	"github.com/fledgeling-co/gravity/internal/config"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/protocol"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/session"
	"github.com/fledgeling-co/gravity/internal/tui"
)

func TestCoreToolNamesAreTheActionSurfaceOnly(t *testing.T) {
	names := map[string]bool{}
	for _, n := range coreToolNames() {
		names[n] = true
	}
	for _, want := range []string{"view_file", "edit", "write_to_file", "run_command", "grep_search", "list_dir"} {
		if !names[want] {
			t.Errorf("drive surface missing core tool %q", want)
		}
	}
	// A driven agy must not be able to reach the user's MCP servers or spawn
	// subagents, so these must NOT be offered.
	for _, deny := range []string{"mcp_invoke", "tool_search", "delegate"} {
		if names[deny] {
			t.Errorf("drive surface must not offer %q (no transitive MCP / subagents)", deny)
		}
	}
}

func TestStripGravityToolName(t *testing.T) {
	cases := map[string]string{
		"mcp_gravity_list_dir": "list_dir",
		"gravity__view_file":   "view_file",
		"gravity/edit":         "edit",
		"gravity.run_command":  "run_command",
		"other_tool":           "other_tool",
	}
	for in, want := range cases {
		if got := stripGravityToolName(in); got != want {
			t.Errorf("stripGravityToolName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPresentAsAgyRemovedAndRefusedByCFG4(t *testing.T) {
	if config.Known("subscription.present_as_agy") {
		t.Fatal("subscription.present_as_agy was removed by decision 2026-11-27-agyident-embedded-prompt-and-pii")
	}
	if !config.Known("subscription.drive_agy") {
		t.Fatal("subscription.drive_agy must remain the default MODEL-9 toggle")
	}
}

// prepareLoop must never silently fall back to wire-reconstruction when the
// active account is subscription and subscription.drive_agy is enabled.
func TestPrepareLoopBlocksSilentReconstructFallback(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgDir)
	t.Setenv("GRAVITY_SUBSCRIPTION_DRIVE_AGY", "true")
	store := &account.Store{}
	_ = store.Add(account.Account{ID: "sub-1", Mode: account.Subscription})
	if err := store.Save(accountsPath()); err != nil {
		t.Fatal(err)
	}
	_, _, code := prepareLoop(t.TempDir(), defaultModel, runtime.ModeAsk, "")
	if code != outcome.ExitError {
		t.Fatalf("prepareLoop code = %d, want ExitError blocking silent reconstruct fallback", code)
	}
}

func startScriptedDriveAgent(t *testing.T) (*agydrive.Client, func()) {
	t.Helper()
	agentIn, clientOut := io.Pipe()
	clientIn, agentOut := io.Pipe()
	go func() {
		sc := bufio.NewScanner(agentIn)
		write := func(v any) {
			b, _ := json.Marshal(v)
			_, _ = agentOut.Write(append(b, '\n'))
		}
		for sc.Scan() {
			var m struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if json.Unmarshal(sc.Bytes(), &m) != nil {
				continue
			}
			switch m.Method {
			case "initialize":
				write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{"protocolVersion": 1}})
			case "session/new":
				write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{
					"sessionId": "s-drive",
					"modes":     map[string]any{"currentModeId": "default"},
				}})
			case "session/prompt":
				write(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
					"update": map[string]any{
						"sessionUpdate": "tool_call",
						"toolCallId":    "c1",
						"name":          "mcp_gravity_list_dir",
						"args":          map[string]any{"path": "."},
						"status":        "in_progress",
					},
				}})
				write(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
					"update": map[string]any{
						"sessionUpdate": "tool_call_update",
						"toolCallId":    "c1",
						"name":          "mcp_gravity_list_dir",
						"status":        "completed",
					},
				}})
				write(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
					"update": map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]any{"type": "text", "text": "Listed cleanly."},
					},
				}})
				write(map[string]any{"jsonrpc": "2.0", "id": m.ID, "result": map[string]any{
					"stopReason": "end_turn",
					"usage":      map[string]any{"inputTokens": 420, "outputTokens": 30, "cachedReadTokens": 120, "thoughtTokens": 10, "totalTokens": 460},
				}})
			}
		}
	}()
	c, rd := agydrive.New(clientIn, clientOut)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	go func() { _ = rd.Run(ctx) }()
	return c, func() {
		cancel()
		_ = clientOut.Close()
		_ = agentOut.Close()
	}
}

func TestRunDriveAgyJSONAndStreamJSONFormats(t *testing.T) {
	// 1. --output-format=json
	{
		c, cleanup := startScriptedDriveAgent(t)
		defer cleanup()
		sess, err := session.Create(t.TempDir(), "s-json")
		if err != nil {
			t.Fatal(err)
		}
		defer sess.Close()
		var buf bytes.Buffer
		code := runDriveAgyClient(context.Background(), c, "/work", nil, "list", runtime.FormatJSON, &buf, sess)
		if code != outcome.ExitDone {
			t.Fatalf("json format code = %d, want ExitDone; out=%s", code, buf.String())
		}
		var out driveJSONResult
		if err := json.Unmarshal(buf.Bytes(), &out); err != nil {
			t.Fatalf("decode json output: %v\n%s", err, buf.String())
		}
		if out.Outcome != "done" || out.Text != "Listed cleanly." || out.Usage.Input != 420 || out.Usage.Cached != 120 {
			t.Fatalf("unexpected json result: %+v", out)
		}
		evs, _ := sess.Events()
		if len(evs) < 4 {
			t.Errorf("expected persisted session events, got %d", len(evs))
		}
	}

	// 2. --output-format=stream-json
	{
		c, cleanup := startScriptedDriveAgent(t)
		defer cleanup()
		var buf bytes.Buffer
		code := runDriveAgyClient(context.Background(), c, "/work", nil, "list", runtime.FormatStreamJSON, &buf, nil)
		if code != outcome.ExitDone {
			t.Fatalf("stream-json code = %d, want ExitDone; out=%s", code, buf.String())
		}
		types := map[protocol.EventType]bool{}
		var sawTool string
		for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
			var ev protocol.Event
			if err := json.Unmarshal([]byte(line), &ev); err != nil {
				t.Fatalf("bad stream-json line %q: %v", line, err)
			}
			types[ev.Type] = true
			if ev.Type == protocol.ToolCall {
				sawTool, _ = ev.Data["name"].(string)
			}
		}
		for _, want := range []protocol.EventType{protocol.TurnStart, protocol.ToolCall, protocol.ToolResult, protocol.ModelDelta, protocol.Usage, protocol.Outcome} {
			if !types[want] {
				t.Errorf("stream-json missing event %q in:\n%s", want, buf.String())
			}
		}
		if sawTool != "list_dir" {
			t.Errorf("tool_call name = %q, want stripped list_dir", sawTool)
		}
	}
}

func TestTUIDriveRunnerStreamsApprovesAndResetsOnModeChange(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	cwd := t.TempDir()
	convo := newTuiConvo(cwd)
	mode := "ask"
	set := tuiSettings{
		mode:  func() string { return mode },
		model: func() string { return defaultModel },
		think: func() string { return "" },
	}

	spawns := 0
	closes := 0
	var prompts atomic.Int32
	var capturedSock string
	approveDone := make(chan bool, 1)

	runner, cleanupRunner := tuiDriveRunnerWithSpawner(cwd, set, convo, func(ctx context.Context, m, approvalSock string) (*agydrive.Client, string, func(), error) {
		spawns++
		capturedSock = approvalSock
		agentIn, clientOut := io.Pipe()
		clientIn, agentOut := io.Pipe()
		go func() {
			sc := bufio.NewScanner(agentIn)
			write := func(v any) {
				b, _ := json.Marshal(v)
				_, _ = agentOut.Write(append(b, '\n'))
			}
			for sc.Scan() {
				var msg struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
				}
				if json.Unmarshal(sc.Bytes(), &msg) != nil {
					continue
				}
				if msg.Method == "session/prompt" {
					// Simulate gty __acp-tools requesting interactive approval over Unix socket on turn 1.
					if prompts.Add(1) == 1 {
						ok := agydrive.ApprovalClient(approvalSock)(context.Background(), model.FunctionCall{
							Name: "run_command",
							Args: map[string]any{"command": "echo tui-approved"},
						})
						approveDone <- ok
					}
					write(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
						"update": map[string]any{"sessionUpdate": "tool_call", "toolCallId": "t1", "name": "mcp_gravity_run_command", "args": map[string]any{"command": "echo tui-approved"}, "status": "in_progress"},
					}})
					write(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
						"update": map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "t1", "name": "mcp_gravity_run_command", "status": "completed"},
					}})
					write(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
						"update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "TUI drive reply"}},
					}})
					write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{
						"stopReason": "end_turn",
						"usage":      map[string]any{"inputTokens": 300, "outputTokens": 40, "totalTokens": 340},
					}})
				}
			}
		}()
		c, rd := agydrive.New(clientIn, clientOut)
		rctx, cancel := context.WithCancel(context.Background())
		go func() { _ = rd.Run(rctx) }()
		return c, "sid-" + m, func() {
			closes++
			cancel()
			_ = clientOut.Close()
			_ = agentOut.Close()
		}, nil
	})

	// Turn 1 (ask mode): triggers interactive approval over Unix socket + streams events.
	ch := runner(context.Background(), "run echo")
	var gotApproval, gotStart, gotTool, gotText, gotUsage, gotDone bool
	for ev := range ch {
		switch e := ev.(type) {
		case tui.EvApproval:
			gotApproval = true
			if e.Tool != "run_command" || !strings.Contains(e.Subject, "echo tui-approved") {
				t.Errorf("unexpected approval event: %+v", e)
			}
			e.Reply <- tui.ApproveOnce
		case tui.EvToolStart:
			gotStart = e.Name == "run_command"
		case tui.EvTool:
			gotTool = e.Name == "run_command" && !e.IsError
		case tui.EvText:
			if strings.Contains(e.Text, "TUI drive reply") {
				gotText = true
			}
		case tui.EvUsage:
			if e.Tokens == 340 {
				gotUsage = true
			}
		case tui.EvDone:
			gotDone = e.Outcome == "done" && e.Tokens == 340
		case tui.EvErr:
			t.Fatalf("unexpected EvErr: %v", e.Err)
		}
	}
	if !<-approveDone {
		t.Fatal("ApprovalClient did not receive true from TUI ApproveOnce")
	}
	if capturedSock == "" || !gotApproval || !gotStart || !gotTool || !gotText || !gotUsage || !gotDone {
		t.Fatalf("missing TUI drive events: sock=%q appr=%v start=%v tool=%v text=%v usage=%v done=%v",
			capturedSock, gotApproval, gotStart, gotTool, gotText, gotUsage, gotDone)
	}

	// Turn 2 (same mode): reuses existing ACP session (spawns stays 1).
	for ev := range runner(context.Background(), "second prompt") {
		if e, ok := ev.(tui.EvErr); ok {
			t.Fatalf("turn 2 EvErr: %v", e.Err)
		}
	}
	if spawns != 1 {
		t.Fatalf("same mode should reuse ACP session, got spawns=%d", spawns)
	}

	// Turn 3 (mode changed to auto): respawns ACP session with new mode.
	mode = "auto"
	for ev := range runner(context.Background(), "third prompt") {
		if e, ok := ev.(tui.EvErr); ok {
			t.Fatalf("turn 3 EvErr: %v", e.Err)
		}
	}
	if spawns != 2 {
		t.Fatalf("mode change must respawn ACP session, got spawns=%d", spawns)
	}
	cleanupRunner()
	if closes != 2 {
		t.Fatalf("cleanup must close the active ACP session (want 2 total closes, got %d)", closes)
	}
}

func TestTUIDriveRunnerToolOutputAndRewindParity(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	cwd := t.TempDir()
	target := filepath.Join(cwd, "note.txt")
	if err := os.WriteFile(target, []byte("original line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	convo := newTuiConvo(cwd)
	set := tuiSettings{
		mode:  func() string { return "accept-edits" },
		model: func() string { return defaultModel },
		think: func() string { return "" },
	}
	runner, cleanup := tuiDriveRunnerWithSpawner(cwd, set, convo, func(ctx context.Context, m, _ string) (*agydrive.Client, string, func(), error) {
		agentIn, clientOut := io.Pipe()
		clientIn, agentOut := io.Pipe()
		go func() {
			sc := bufio.NewScanner(agentIn)
			write := func(v any) {
				b, _ := json.Marshal(v)
				_, _ = agentOut.Write(append(b, '\n'))
			}
			for sc.Scan() {
				var msg struct {
					ID     json.RawMessage `json:"id"`
					Method string          `json:"method"`
				}
				if json.Unmarshal(sc.Bytes(), &msg) != nil {
					continue
				}
				if msg.Method == "session/prompt" {
					write(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
						"update": map[string]any{"sessionUpdate": "tool_call", "toolCallId": "e1", "name": "mcp_gravity_edit", "args": map[string]any{"path": "note.txt"}, "status": "in_progress"},
					}})
					// Give client a moment to record pre-edit snapshot, then mutate note.txt as __acp-tools would.
					time.Sleep(25 * time.Millisecond)
					_ = os.WriteFile(target, []byte("edited line\n"), 0o644)
					write(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
						"update": map[string]any{"sessionUpdate": "tool_call_update", "toolCallId": "e1", "status": "completed", "rawOutput": "edited note.txt (+1 -1)"},
					}})
					write(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"stopReason": "end_turn"}})
				}
			}
		}()
		c, rd := agydrive.New(clientIn, clientOut)
		rctx, cancel := context.WithCancel(context.Background())
		go func() { _ = rd.Run(rctx) }()
		return c, "sid-rw", func() { cancel(); _ = clientOut.Close(); _ = agentOut.Close() }, nil
	})
	defer cleanup()

	var sawOutput string
	var sawDiff bool
	for ev := range runner(context.Background(), "edit note.txt") {
		if e, ok := ev.(tui.EvTool); ok {
			sawOutput = e.Output
			sawDiff = len(e.Diff) > 0
		}
	}
	if sawOutput != "edited note.txt (+1 -1)" {
		t.Fatalf("EvTool.Output = %q, want parsed tool output", sawOutput)
	}
	if !sawDiff {
		t.Fatal("expected EvTool.Diff populated via stored callByID args even when tool_call_update omits args")
	}
	// /rewind must restore note.txt back to "original line\n".
	msg, err := convo.rewind()
	if err != nil || !strings.Contains(msg, "rewound") {
		t.Fatalf("convo.rewind() = %q, err=%v", msg, err)
	}
	after, _ := os.ReadFile(target)
	if string(after) != "original line\n" {
		t.Fatalf("after /rewind note.txt = %q, want %q", string(after), "original line\n")
	}
}
