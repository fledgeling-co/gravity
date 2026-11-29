package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type acpClient struct {
	t      *testing.T
	out    *io.PipeWriter
	sc     *bufio.Scanner
	served chan error
}

func startACP(t *testing.T, srv *Server, w io.Writer) *acpClient {
	t.Helper()
	srvIn, cliOut := io.Pipe()
	c := &acpClient{t: t, out: cliOut, served: make(chan error, 1)}
	if w == nil {
		cliIn, srvOut := io.Pipe()
		w = srvOut
		c.sc = bufio.NewScanner(cliIn)
		t.Cleanup(func() { _ = cliIn.Close() })
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	go func() { c.served <- srv.Serve(ctx, srvIn, w) }()
	return c
}

func (c *acpClient) send(v any) {
	c.t.Helper()
	b, _ := json.Marshal(v)
	if _, err := c.out.Write(append(b, '\n')); err != nil {
		c.t.Fatalf("send: %v", err)
	}
}

func (c *acpClient) read() map[string]any {
	c.t.Helper()
	if !c.sc.Scan() {
		c.t.Fatalf("unexpected EOF reading ACP output")
	}
	var m map[string]any
	if err := json.Unmarshal(c.sc.Bytes(), &m); err != nil {
		c.t.Fatalf("decode %q: %v", c.sc.Text(), err)
	}
	return m
}

func errCode(m map[string]any) float64 {
	e, _ := m["error"].(map[string]any)
	if e == nil {
		return 0
	}
	code, _ := e["code"].(float64)
	return code
}

// b3-012: requests without an id are notifications and are never answered —
// for handled methods, unknown methods, and invalid params alike.
func TestServerNeverAnswersNotifications(t *testing.T) {
	c := startACP(t, &Server{DefaultCWD: t.TempDir()}, nil)
	c.send(map[string]any{"jsonrpc": "2.0", "method": "initialize"})
	c.send(map[string]any{"jsonrpc": "2.0", "method": "authenticate"})
	c.send(map[string]any{"jsonrpc": "2.0", "method": "no/such/method"})
	c.send(map[string]any{"jsonrpc": "2.0", "method": "session/new", "params": map[string]any{"cwd": "relative/dir"}})
	c.send(map[string]any{"jsonrpc": "2.0", "method": "session/prompt", "params": map[string]any{}})
	c.send(map[string]any{"jsonrpc": "2.0", "id": 7, "method": "authenticate"})
	r := c.read()
	if r["id"] != float64(7) {
		t.Fatalf("first message written = %+v; notifications must get no response", r)
	}
	_ = c.out.Close()
	if err := <-c.served; err != nil {
		t.Fatalf("Serve: %v", err)
	}
}

// b3-012: session/new rejects malformed params and a cwd that is not an
// absolute path to an existing directory.
func TestServerSessionNewValidatesParamsAndCWD(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := startACP(t, &Server{DefaultCWD: dir}, nil)
	bad := []any{
		"not-an-object",
		map[string]any{"cwd": 42},
		map[string]any{"cwd": "relative/path"},
		map[string]any{"cwd": filepath.Join(dir, "missing")},
		map[string]any{"cwd": file},
	}
	for i, params := range bad {
		c.send(map[string]any{"jsonrpc": "2.0", "id": i + 1, "method": "session/new", "params": params})
		r := c.read()
		if errCode(r) != CodeInvalidParams || r["result"] != nil {
			t.Errorf("session/new %v = %+v, want CodeInvalidParams", params, r)
		}
	}
	// A valid cwd, and an omitted one falling back to DefaultCWD, both succeed.
	for i, params := range []any{map[string]any{"cwd": dir}, map[string]any{}, nil} {
		req := map[string]any{"jsonrpc": "2.0", "id": 100 + i, "method": "session/new"}
		if params != nil {
			req["params"] = params
		}
		c.send(req)
		r := c.read()
		res, _ := r["result"].(map[string]any)
		if sid, _ := res["sessionId"].(string); sid == "" {
			t.Errorf("session/new %v = %+v, want a sessionId", params, r)
		}
	}
	// A server whose DefaultCWD is unusable refuses a session without cwd.
	c2 := startACP(t, &Server{DefaultCWD: "relative"}, nil)
	c2.send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "session/new", "params": map[string]any{}})
	if r := c2.read(); errCode(r) != CodeInvalidParams {
		t.Errorf("session/new with unusable DefaultCWD = %+v", r)
	}
}

// failAfterWriter accepts n writes and then fails every write.
type failAfterWriter struct {
	mu   sync.Mutex
	n    int
	got  []string
	fail error
}

func (w *failAfterWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.n <= 0 {
		return 0, w.fail
	}
	w.n--
	w.got = append(w.got, string(p))
	return len(p), nil
}

// b3-012: a failed write to the client cancels running turns (no more tool
// calls or tokens spent for nobody) and Serve reports the write error.
func TestServerWriteFailureCancelsRunningTurns(t *testing.T) {
	turnCancelled := make(chan struct{})
	srv := &Server{
		DefaultCWD: t.TempDir(),
		RunTurn: func(ctx context.Context, _, _, _ string, emit func(kind, text string)) (string, error) {
			emit("agent_message_chunk", "first chunk") // this write fails
			select {
			case <-ctx.Done():
				close(turnCancelled)
				return "", ctx.Err()
			case <-time.After(5 * time.Second):
				return "end_turn", nil
			}
		},
	}
	broken := errors.New("broken pipe")
	w := &failAfterWriter{n: 1, fail: broken} // only the session/new response gets through
	c := startACP(t, srv, w)
	c.send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "session/new", "params": map[string]any{}})
	var sid string
	deadline := time.Now().Add(5 * time.Second)
	for sid == "" {
		w.mu.Lock()
		if len(w.got) == 1 {
			var m map[string]any
			_ = json.Unmarshal([]byte(w.got[0]), &m)
			sid, _ = m["result"].(map[string]any)["sessionId"].(string)
		}
		w.mu.Unlock()
		if time.Now().After(deadline) {
			t.Fatal("no session/new response")
		}
		time.Sleep(5 * time.Millisecond)
	}
	c.send(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "session/prompt", "params": map[string]any{
		"sessionId": sid,
		"prompt":    []map[string]any{{"type": "text", "text": "go"}},
	}})
	select {
	case <-turnCancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("running turn was not cancelled after the client write failed")
	}
	_ = c.out.Close()
	err := <-c.served
	if !errors.Is(err, errClientWrite) || !errors.Is(err, broken) {
		t.Fatalf("Serve err = %v, want the client write failure", err)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.got) != 1 || !strings.Contains(w.got[0], sid) {
		t.Errorf("writes after the failure were attempted or delivered: %q", w.got)
	}
}

// b3-012: a synchronous writeResp failure ends Serve immediately without
// waiting for stdin to close.
func TestServerWriteRespFailureExitsPromptly(t *testing.T) {
	broken := errors.New("epipe")
	w := &failAfterWriter{n: 0, fail: broken}
	c := startACP(t, &Server{DefaultCWD: t.TempDir()}, w)
	defer c.out.Close()
	c.send(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "initialize"})
	select {
	case err := <-c.served:
		if !errors.Is(err, errClientWrite) || !errors.Is(err, broken) {
			t.Fatalf("Serve err = %v, want %v", err, broken)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not exit promptly after writeResp failed")
	}
}
