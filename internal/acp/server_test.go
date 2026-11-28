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
	caps, _ := res["agentCapabilities"].(map[string]any)
	if caps["loadSession"] != false {
		t.Fatalf("expected loadSession=false capability, got %+v", caps)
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

	// 4. session/cancel interrupts an in-flight turn and returns stopReason=cancelled
	write(map[string]any{"jsonrpc": "2.0", "id": 4, "method": "session/prompt", "params": map[string]any{
		"sessionId": sid,
		"prompt":    []map[string]any{{"type": "text", "text": "hang"}},
	}})
	time.Sleep(20 * time.Millisecond)
	write(map[string]any{"jsonrpc": "2.0", "method": "session/cancel", "params": map[string]any{"sessionId": sid}})
	r = readMsg()
	resMap, _ := r["result"].(map[string]any)
	if resMap["stopReason"] != "cancelled" {
		t.Fatalf("expected stopReason=cancelled after cancel, got %+v", r)
	}

	_ = cliOut.Close()
}

// Panel #8: session/load validates sessionId, embeddedContext resource.text is
// extracted, and concurrent prompts on one session do not clobber cancel tokens.
func TestServerLoadEmbeddedContextAndConcurrentCancel(t *testing.T) {
	srvIn, cliOut := io.Pipe()
	cliIn, srvOut := io.Pipe()

	hangStarted := make(chan struct{}, 1)
	srv := &Server{
		Version:    "1.0.0-test",
		DefaultCWD: "/default",
		RunTurn: func(ctx context.Context, sid, cwd, prompt string, emit func(kind, text string)) (string, error) {
			if prompt == "hang" {
				select {
				case hangStarted <- struct{}{}:
				default:
				}
				<-ctx.Done()
				return "", ctx.Err()
			}
			emit("agent_message_chunk", "got:"+prompt)
			return "end_turn", nil
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	serveDone := make(chan error, 1)
	go func() { serveDone <- srv.Serve(ctx, srvIn, srvOut) }()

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

	// Unknown session/load is rejected.
	write(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "session/load", "params": map[string]any{"sessionId": "does-not-exist"}})
	r := readMsg()
	if r["error"] == nil {
		t.Fatalf("expected error for unknown session/load, got %+v", r)
	}

	// Create session and verify embeddedContext extraction.
	write(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "session/new", "params": map[string]any{"cwd": "/ws"}})
	sid := readMsg()["result"].(map[string]any)["sessionId"].(string)

	write(map[string]any{"jsonrpc": "2.0", "id": 3, "method": "session/prompt", "params": map[string]any{
		"sessionId": sid,
		"prompt": []map[string]any{
			{"type": "text", "text": "inspect"},
			{"type": "resource", "resource": map[string]any{"uri": "file:///ws/a.go", "text": "package a"}},
		},
	}})
	n := readMsg()
	chunk := n["params"].(map[string]any)["update"].(map[string]any)["content"].(map[string]any)["text"].(string)
	if !strings.Contains(chunk, "[file:///ws/a.go]\npackage a") {
		t.Fatalf("embeddedContext resource.text missing from prompt chunk: %q", chunk)
	}
	_ = readMsg() // end_turn response

	// Concurrent turns: start hanging turn (id=4), then fast turn (id=5) on same session.
	// Fast turn completing must NOT delete turn 4's cancel function.
	write(map[string]any{"jsonrpc": "2.0", "id": 4, "method": "session/prompt", "params": map[string]any{
		"sessionId": sid,
		"prompt":    []map[string]any{{"type": "text", "text": "hang"}},
	}})
	<-hangStarted
	write(map[string]any{"jsonrpc": "2.0", "id": 5, "method": "session/prompt", "params": map[string]any{
		"sessionId": sid,
		"prompt":    []map[string]any{{"type": "text", "text": "fast"}},
	}})
	_ = readMsg() // fast update notification
	rFast := readMsg()
	if rFast["id"].(float64) != 5 || rFast["result"].(map[string]any)["stopReason"] != "end_turn" {
		t.Fatalf("unexpected fast turn response: %+v", rFast)
	}

	// Now cancel session: hanging turn (id=4) must still be cancelled cleanly.
	write(map[string]any{"jsonrpc": "2.0", "method": "session/cancel", "params": map[string]any{"sessionId": sid}})
	rHang := readMsg()
	if rHang["id"].(float64) != 4 || rHang["result"].(map[string]any)["stopReason"] != "cancelled" {
		t.Fatalf("expected id=4 cancelled after concurrent fast turn, got %+v", rHang)
	}

	_ = cliOut.Close()
	if err := <-serveDone; err != nil {
		t.Fatalf("Serve exit err = %v", err)
	}
}
