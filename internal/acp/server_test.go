package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"
)

func TestServerHandshakePromptAndCancel(t *testing.T) {
	srvIn, cliOut := io.Pipe()
	cliIn, srvOut := io.Pipe()

	srv := &Server{
		Version:    "1.0.0-test",
		DefaultCWD: "/default",
		RunTurn: func(ctx context.Context, sid, cwd, prompt string, emit func(kind, text string)) (string, error) {
			if prompt == "hang" {
				<-ctx.Done()
				return "", ctx.Err()
			}
			emit("agent_message_chunk", "echo:"+cwd+":"+prompt)
			return "end_turn", nil
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() { _ = srv.Serve(ctx, srvIn, srvOut) }()

	write := func(v any) {
		b, _ := json.Marshal(v)
		_, _ = cliOut.Write(append(b, '\n'))
	}
	sc := bufio.NewScanner(cliIn)
	readMsg := func() map[string]any {
		t.Helper()
		if !sc.Scan() {
			t.Fatalf("unexpected EOF reading ACP response")
		}
		var m map[string]any
		if err := json.Unmarshal(sc.Bytes(), &m); err != nil {
			t.Fatalf("decode response %q: %v", sc.Text(), err)
		}
		return m
	}

	// 1. initialize
	write(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": 1}})
	r := readMsg()
	res, _ := r["result"].(map[string]any)
	info, _ := res["agentInfo"].(map[string]any)
	if info["name"] != "gravity" || info["version"] != "1.0.0-test" {
		t.Fatalf("initialize agentInfo = %+v", info)
	}

	// 2. session/new
	write(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "session/new", "params": map[string]any{"cwd": "/proj"}})
	r = readMsg()
	sid, _ := r["result"].(map[string]any)["sessionId"].(string)
	if sid == "" {
		t.Fatalf("missing sessionId in %+v", r)
	}

	// 3. session/prompt -> expects notification + response
	write(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "session/prompt", "params": map[string]any{
		"sessionId": sid,
		"prompt":    []map[string]any{{"type": "text", "text": "hello"}},
	}})
	n := readMsg()
	if n["method"] != "session/update" || !strings.Contains(n["params"].(map[string]any)["update"].(map[string]any)["content"].(map[string]any)["text"].(string), "echo:/proj:hello") {
		t.Fatalf("unexpected notification: %+v", n)
	}
	r = readMsg()
	if r["result"].(map[string]any)["stopReason"] != "end_turn" {
		t.Fatalf("unexpected prompt response: %+v", r)
	}

	// 4. session/cancel interrupts an in-flight turn
	write(map[string]any{"jsonrpc": "2.0", "id": 4, "method": "session/prompt", "params": map[string]any{
		"sessionId": sid,
		"prompt":    []map[string]any{{"type": "text", "text": "hang"}},
	}})
	time.Sleep(20 * time.Millisecond)
	write(map[string]any{"jsonrpc": "2.0", "method": "session/cancel", "params": map[string]any{"sessionId": sid}})
	r = readMsg()
	if r["error"] == nil {
		t.Fatalf("expected error response after cancel, got %+v", r)
	}

	_ = cliOut.Close()
}
