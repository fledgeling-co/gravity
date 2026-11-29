package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/fledgeling-co/gravity/internal/keyring"
	"github.com/fledgeling-co/gravity/internal/sandbox"
)

// EXT-1: the MCP client initializes, lists and calls tools over stdio.
func TestStdioClient(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "fakemcp")
	if out, err := exec.Command("go", "build", "-o", bin, "./testdata/fakemcp").CombinedOutput(); err != nil {
		t.Fatalf("build fakemcp: %v\n%s", err, out)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := DialStdio(ctx, bin, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	tools, err := c.ListTools(ctx)
	if err != nil || len(tools) != 1 || tools[0].Name != "echo" {
		t.Fatalf("tools = %+v err=%v", tools, err)
	}
	out, isErr, err := c.Call(ctx, "echo", map[string]any{"text": "hi"})
	if err != nil || isErr || out != "echo: hi" {
		t.Fatalf("call = %q isErr=%v err=%v", out, isErr, err)
	}
}

// EXT-4: unsolicited server notifications interleaved on stdio must be skipped
// by ID correlation rather than consumed as RPC responses.
func TestStdioClientSkipsUnsolicitedNotifications(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "fakemcp")
	if out, err := exec.Command("go", "build", "-o", bin, "./testdata/fakemcp").CombinedOutput(); err != nil {
		t.Fatalf("build fakemcp: %v\n%s", err, out)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := DialStdio(ctx, bin, nil, []string{"FAKEMCP_NOTIFY=1"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	tools, err := c.ListTools(ctx)
	if err != nil || len(tools) != 1 || tools[0].Name != "echo" {
		t.Fatalf("tools after notification = %+v err=%v", tools, err)
	}
	out, isErr, err := c.Call(ctx, "echo", map[string]any{"text": "still-in-sync"})
	if err != nil || isErr || out != "echo: still-in-sync" {
		t.Fatalf("call after notification = %q isErr=%v err=%v", out, isErr, err)
	}
}

// Cancelling a slow RPC and immediately issuing another must never race on
// bufio.Reader or hand the delayed reply to the second caller.
func TestStdioClientCancelThenReuseRace(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "fakemcp")
	if out, err := exec.Command("go", "build", "-o", bin, "./testdata/fakemcp").CombinedOutput(); err != nil {
		t.Fatalf("build fakemcp: %v\n%s", err, out)
	}
	initCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := DialStdio(initCtx, bin, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	// Issue a slow call whose context expires before fakemcp finishes.
	shortCtx, shortCancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer shortCancel()
	if _, _, err := c.Call(shortCtx, "echo", map[string]any{"text": "stale-first", "delay_ms": 200}); err == nil {
		t.Fatal("expected first call to cancel")
	}

	// Immediately issue a second call; the delayed reply for #1 must be discarded
	// and #2 must receive its exact own response with zero data race.
	ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel2()
	out, isErr, err := c.Call(ctx2, "echo", map[string]any{"text": "fresh-second"})
	if err != nil || isErr || out != "echo: fresh-second" {
		t.Fatalf("second call after cancel = %q isErr=%v err=%v, want \"echo: fresh-second\"", out, isErr, err)
	}
}

// SBX-6: stdio MCP servers refuse to spawn when commands are disallowed, strip
// Gravity's ambient API keys, and run inside the OS sandbox (cannot read ~/.ssh).
func TestDialServerSandboxedEnforcesSBX6(t *testing.T) {
	sc := ServerConfig{Name: "demo", Transport: Stdio, Command: "/bin/echo"}
	if _, err := DialServerSandboxed(context.Background(), sc, nil, SandboxOptions{
		Enforce: true,
		Outcome: sandbox.Outcome{State: sandbox.StateNone, CommandsAllowed: false},
	}); err == nil {
		t.Fatal("expected SBX-6 refusal when CommandsAllowed=false")
	}

	if runtime.GOOS != "darwin" {
		return
	}
	if _, err := exec.LookPath("sandbox-exec"); err != nil {
		t.Skip("sandbox-exec not present")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(base, "fakemcp")
	if out, err := exec.Command("go", "build", "-o", bin, "./testdata/fakemcp").CombinedOutput(); err != nil {
		t.Fatalf("build fakemcp: %v\n%s", err, out)
	}
	ws := filepath.Join(base, "ws")
	fakeHome := filepath.Join(base, "home")
	os.MkdirAll(ws, 0o755)
	os.MkdirAll(filepath.Join(fakeHome, ".ssh"), 0o700)
	secretFile := filepath.Join(fakeHome, ".ssh", "id_ed25519")
	os.WriteFile(secretFile, []byte("MCP-SSH-SECRET"), 0o600)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := DialServerSandboxed(ctx, ServerConfig{
		Name: "demo", Transport: Stdio, Command: bin,
	}, []string{"GEMINI_API_KEY=secret-api-key", "PATH=/usr/bin:/bin"}, SandboxOptions{
		Enforce:   true,
		Outcome:   sandbox.Outcome{State: sandbox.StateBwrap, CommandsAllowed: true},
		Workspace: ws,
		Home:      fakeHome,
	})
	if err != nil {
		t.Fatalf("sandboxed DialServerSandboxed failed: %v", err)
	}
	defer c.Close()

	// Normal echo works inside the sandbox.
	if out, isErr, err := c.Call(ctx, "echo", map[string]any{"text": "sandboxed-ok"}); err != nil || isErr || out != "echo: sandboxed-ok" {
		t.Fatalf("sandboxed echo = %q isErr=%v err=%v", out, isErr, err)
	}
	// Ambient GEMINI_API_KEY is stripped from the child env.
	if out, _, err := c.Call(ctx, "echo", map[string]any{"env_key": "GEMINI_API_KEY"}); err != nil || out != "" {
		t.Fatalf("ambient GEMINI_API_KEY leaked to stdio MCP child: %q err=%v", out, err)
	}
	// Reading ~/.ssh/id_ed25519 is denied by macOS Seatbelt.
	if out, isErr, err := c.Call(ctx, "echo", map[string]any{"read_path": secretFile}); err == nil && (!isErr || strings.Contains(out, "MCP-SSH-SECRET")) {
		t.Fatalf("SBX-6 ESCAPE: stdio MCP child read %s: isErr=%v out=%q", secretFile, isErr, out)
	}
}

// Panel #8: server-initiated JSON-RPC requests sharing a numeric ID with an
// in-flight client RPC must not hijack the pending call's response channel.
func TestStdioClientSkipsServerRequestsWithCollidingID(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "fakemcp")
	if out, err := exec.Command("go", "build", "-o", bin, "./testdata/fakemcp").CombinedOutput(); err != nil {
		t.Fatalf("build fakemcp: %v\n%s", err, out)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := DialStdio(ctx, bin, nil, []string{"FAKEMCP_SERVER_PING=1"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	out, isErr, err := c.Call(ctx, "echo", map[string]any{"text": "ping-safe"})
	if err != nil || isErr || out != "echo: ping-safe" {
		t.Fatalf("Call with colliding server ping = %q isErr=%v err=%v, want \"echo: ping-safe\"", out, isErr, err)
	}
}

// Panel #8: HTTP MCP client sets Accept header, rejects non-2xx HTTP status
// codes with status/snippet, and verifies response JSON-RPC ID matches request ID.
func TestHTTPClientChecksStatusAndID(t *testing.T) {
	mode := "ok"
	var sawAccept string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAccept = r.Header.Get("Accept")
		var req struct {
			ID int `json:"id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch mode {
		case "status":
			http.Error(w, "unauthorized token", http.StatusUnauthorized)
		case "bad_id":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID + 99, "result": map[string]any{"tools": []any{}}})
		default:
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"tools": []any{
				map[string]any{"name": "ping_tool", "description": "ok"},
			}}})
		}
	}))
	defer srv.Close()

	c := DialHTTP(srv.URL)
	tools, err := c.ListTools(context.Background())
	if err != nil || len(tools) != 1 || tools[0].Name != "ping_tool" {
		t.Fatalf("HTTP ListTools ok = %+v err=%v", tools, err)
	}
	if !strings.Contains(sawAccept, "application/json") || !strings.Contains(sawAccept, "text/event-stream") {
		t.Fatalf("HTTP Accept header = %q, want JSON + SSE", sawAccept)
	}

	mode = "status"
	if _, err := c.ListTools(context.Background()); err == nil || !strings.Contains(err.Error(), "HTTP 401") {
		t.Fatalf("expected HTTP 401 error, got %v", err)
	}

	mode = "bad_id"
	if _, err := c.ListTools(context.Background()); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("expected ID mismatch error, got %v", err)
	}
}

// MCP-1: HTTP client resolves ${ENV_VAR} and keyring:<entry> headers and OAuth
// tokens at dial time without persisting secrets, and decodes SSE responses.
func TestHTTPClientResolvedHeadersOAuthAndSSE(t *testing.T) {
	var sawAuth, sawCustom string
	sseMode := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		sawCustom = r.Header.Get("X-Custom")
		var req struct {
			ID int `json:"id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if sseMode {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("event: message\ndata: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"tools\":[{\"name\":\"sse_tool\",\"description\":\"via sse\"}]}}\n\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"jsonrpc": "2.0",
			"id":      req.ID,
			"result":  map[string]any{"tools": []any{map[string]any{"name": "hdr_tool", "description": "ok"}}},
		})
	}))
	defer srv.Close()

	kr := keyring.NewMemory()
	_ = kr.Set(context.Background(), KeyringSecretService, "mcp-custom", "secret-from-keyring")

	sc := ServerConfig{
		Name:      "hdrsrv",
		Transport: HTTP,
		URL:       srv.URL,
		Headers: map[string]string{
			"Authorization": "Bearer ${MCP_TEST_TOKEN}",
			"X-Custom":      "keyring:mcp-custom",
		},
	}
	cli, err := DialServerWithOptions(context.Background(), sc, []string{"MCP_TEST_TOKEN=env-secret"}, DialOptions{
		Keyring:    kr,
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatalf("DialServerWithOptions: %v", err)
	}
	tools, err := cli.ListTools(context.Background())
	if err != nil || len(tools) != 1 || tools[0].Name != "hdr_tool" {
		t.Fatalf("ListTools = %+v err=%v", tools, err)
	}
	if sawAuth != "Bearer env-secret" || sawCustom != "secret-from-keyring" {
		t.Fatalf("headers received: Authorization=%q X-Custom=%q", sawAuth, sawCustom)
	}
	// References on ServerConfig remain untouched.
	if sc.Headers["Authorization"] != "Bearer ${MCP_TEST_TOKEN}" || sc.Headers["X-Custom"] != "keyring:mcp-custom" {
		t.Fatalf("ServerConfig.Headers mutated: %+v", sc.Headers)
	}

	// Test OAuth Bearer injection from keyring + SSE response decoding.
	sseMode = true
	oauthSrv := ServerConfig{
		Name:      "oauthsrv",
		Transport: HTTP,
		URL:       srv.URL,
		OAuth:     &OAuthConfig{ClientID: "cid"},
	}
	if err := SaveOAuthToken(context.Background(), kr, oauthSrv, OAuthToken{
		AccessToken: "oauth-keyring-access",
		TokenType:   "Bearer",
		ExpiresAt:   time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	ocli, err := DialServerWithOptions(context.Background(), oauthSrv, nil, DialOptions{
		Keyring:    kr,
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatalf("DialServerWithOptions oauth: %v", err)
	}
	tools, err = ocli.ListTools(context.Background())
	if err != nil || len(tools) != 1 || tools[0].Name != "sse_tool" {
		t.Fatalf("SSE ListTools = %+v err=%v", tools, err)
	}
	if sawAuth != "Bearer oauth-keyring-access" {
		t.Fatalf("OAuth Authorization header = %q, want Bearer oauth-keyring-access", sawAuth)
	}
}
