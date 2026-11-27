package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/lprhodes/gravity/internal/account"
	"github.com/lprhodes/gravity/internal/agydrive"
	"github.com/lprhodes/gravity/internal/outcome"
	"github.com/lprhodes/gravity/internal/protocol"
	"github.com/lprhodes/gravity/internal/runtime"
	"github.com/lprhodes/gravity/internal/session"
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

func TestPresentAsAgyDefaultIsFalse(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("GRAVITY_SUBSCRIPTION_PRESENT_AS_AGY", "")
	if presentAsAgy() {
		t.Fatal("subscription.present_as_agy must default to false once MODEL-9 is the default")
	}
	t.Setenv("GRAVITY_SUBSCRIPTION_PRESENT_AS_AGY", "true")
	if !presentAsAgy() {
		t.Fatal("subscription.present_as_agy=true must explicitly enable presentAsAgy")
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
