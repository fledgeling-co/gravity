package edit

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/sandbox"
)

// EDIT-8: diagnostics from a configured language server reach the result, capped.
func TestLSPDiagnose(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "fakelsp")
	build := exec.Command("go", "build", "-o", bin, "./testdata/fakelsp")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build fakelsp: %v\n%s", err, out)
	}

	srv := LSPServer{
		Langs:      []string{".go"},
		Command:    bin,
		LanguageID: "go",
		Wrap:       func(argv []string) ([]string, error) { return argv, nil },
	}
	ds, err := srv.Diagnose(context.Background(), "file:///x/main.go", "package x\n\n Foo()\n", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 1 {
		t.Fatalf("want 1 diagnostic, got %d: %+v", len(ds), ds)
	}
	d := ds[0]
	if d.Line != 3 || d.Col != 6 || d.Severity != 1 || d.Message != "undefined: Foo" {
		t.Errorf("diagnostic = %+v", d)
	}
	if RenderDiagnostics("main.go", ds) == "" {
		t.Error("render should produce text")
	}
}

func TestLSPMissingServer(t *testing.T) {
	srv := LSPServer{
		Langs:      []string{".go"},
		Command:    "/nonexistent/lsp",
		LanguageID: "go",
		Wrap:       func(argv []string) ([]string, error) { return argv, nil },
	}
	_, err := srv.Diagnose(context.Background(), "file:///x.go", "package x\n", time.Second)
	if err == nil {
		t.Error("a missing server should error, not hang")
	}
}

func TestRenderDiagnosticsEmpty(t *testing.T) {
	if RenderDiagnostics("x.go", nil) != "" {
		t.Error("no diagnostics renders empty")
	}
}

// helperLSPServer returns an LSPServer that re-execs the current test binary
// running TestHelperLSPProcess (zero compile overhead, works inside Seatbelt).
func helperLSPServer(langs []string, langID string) LSPServer {
	return LSPServer{
		Langs:      langs,
		Command:    os.Args[0],
		Args:       []string{"-test.run=^TestHelperLSPProcess$"},
		LanguageID: langID,
	}
}

// TestHelperLSPProcess is a real JSON-RPC 2.0 LSP server invoked as a child
// process when GO_WANT_LSP_HELPER=1. It implements initialize, didOpen,
// didChange, definition, references, hover, documentSymbol, publishDiagnostics,
// server-initiated workspace/configuration requests, shutdown, and exit.
func TestHelperLSPProcess(t *testing.T) {
	if os.Getenv("GO_WANT_LSP_HELPER") != "1" {
		return
	}
	r := bufio.NewReader(os.Stdin)
	out := os.Stdout
	send := func(v map[string]any) {
		b, _ := json.Marshal(v)
		_, _ = fmt.Fprintf(out, "Content-Length: %d\r\n\r\n%s", len(b), b)
	}

	docs := map[string]string{}
	srvReqID := 9000

	for {
		raw, err := readMessage(r)
		if err != nil {
			os.Exit(0)
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(raw, &req) != nil {
			continue
		}
		// Ignore responses to our server-initiated requests.
		if req.Method == "" {
			continue
		}
		var idVal any
		if len(req.ID) > 0 {
			_ = json.Unmarshal(req.ID, &idVal)
		}
		switch req.Method {
		case "initialize":
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      idVal,
				"result": map[string]any{
					"capabilities": map[string]any{
						"hoverProvider":          true,
						"definitionProvider":     true,
						"referencesProvider":     true,
						"documentSymbolProvider": true,
					},
				},
			})
		case "initialized":
			// Exercise server-initiated request handling so real-world servers
			// like gopls/pyright never deadlock waiting for a client reply.
			srvReqID++
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      srvReqID,
				"method":  "workspace/configuration",
				"params":  map[string]any{"items": []any{}},
			})
		case "textDocument/didOpen":
			var p struct {
				TextDocument struct {
					URI  string `json:"uri"`
					Text string `json:"text"`
				} `json:"textDocument"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if strings.Contains(p.TextDocument.Text, "CRASH_ON_OPEN") {
				os.Exit(1)
			}
			docs[p.TextDocument.URI] = p.TextDocument.Text
			publishHelperDiags(send, p.TextDocument.URI, p.TextDocument.Text)
		case "textDocument/didChange":
			var p struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
				ContentChanges []struct {
					Text string `json:"text"`
				} `json:"contentChanges"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if len(p.ContentChanges) > 0 {
				next := p.ContentChanges[len(p.ContentChanges)-1].Text
				if strings.Contains(next, "CRASH_ON_CHANGE") {
					os.Exit(1)
				}
				docs[p.TextDocument.URI] = next
				publishHelperDiags(send, p.TextDocument.URI, next)
			}
		case "textDocument/definition":
			var p struct {
				TextDocument struct{ URI string } `json:"textDocument"`
				Position     struct {
					Line      int `json:"line"`
					Character int `json:"character"`
				} `json:"position"`
			}
			_ = json.Unmarshal(req.Params, &p)
			// Return LocationLink to exercise both LocationLink and 0->1 indexing.
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      idVal,
				"result": []map[string]any{{
					"targetUri": p.TextDocument.URI,
					"targetRange": map[string]any{
						"start": map[string]any{"line": 0, "character": 0},
						"end":   map[string]any{"line": 0, "character": 10},
					},
					"targetSelectionRange": map[string]any{
						"start": map[string]any{"line": 2, "character": 5},
						"end":   map[string]any{"line": 2, "character": 12},
					},
				}},
			})
		case "textDocument/references":
			var p struct {
				TextDocument struct{ URI string } `json:"textDocument"`
			}
			_ = json.Unmarshal(req.Params, &p)
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      idVal,
				"result": []map[string]any{
					{
						"uri": p.TextDocument.URI,
						"range": map[string]any{
							"start": map[string]any{"line": 2, "character": 5},
							"end":   map[string]any{"line": 2, "character": 12},
						},
					},
					{
						"uri": p.TextDocument.URI,
						"range": map[string]any{
							"start": map[string]any{"line": 4, "character": 1},
							"end":   map[string]any{"line": 4, "character": 8},
						},
					},
				},
			})
		case "textDocument/hover":
			var p struct {
				TextDocument struct{ URI string } `json:"textDocument"`
				Position     struct {
					Line      int `json:"line"`
					Character int `json:"character"`
				} `json:"position"`
			}
			_ = json.Unmarshal(req.Params, &p)
			txt := docs[p.TextDocument.URI]
			val := fmt.Sprintf("pid=%d line=%d col=%d func Greet(name string) string", os.Getpid(), p.Position.Line, p.Position.Character)
			if strings.Contains(txt, "CHECK_ENV_KEY") {
				val = "GEMINI_API_KEY=" + os.Getenv("GEMINI_API_KEY")
			} else if idx := strings.Index(txt, "READ_PATH:"); idx >= 0 {
				target := strings.TrimSpace(strings.SplitN(txt[idx+len("READ_PATH:"):], "\n", 2)[0])
				b, rerr := os.ReadFile(target)
				if rerr != nil {
					val = "READ_ERR:" + rerr.Error()
				} else {
					val = "READ_OK:" + string(b)
				}
			} else if strings.Contains(txt, "LEAK_SECRET") {
				val = "token=ghp_1234567890abcdefghij1234567890 custom=TOPSECRET_VALUE_999"
			}
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      idVal,
				"result": map[string]any{
					"contents": map[string]any{"kind": "markdown", "value": val},
				},
			})
		case "textDocument/documentSymbol":
			send(map[string]any{
				"jsonrpc": "2.0",
				"id":      idVal,
				"result": []map[string]any{{
					"name": "Server",
					"kind": 23, // struct
					"range": map[string]any{
						"start": map[string]any{"line": 1, "character": 0},
						"end":   map[string]any{"line": 6, "character": 1},
					},
					"selectionRange": map[string]any{
						"start": map[string]any{"line": 1, "character": 5},
						"end":   map[string]any{"line": 1, "character": 11},
					},
					"children": []map[string]any{{
						"name": "Handle",
						"kind": 6, // method
						"range": map[string]any{
							"start": map[string]any{"line": 3, "character": 0},
							"end":   map[string]any{"line": 5, "character": 1},
						},
						"selectionRange": map[string]any{
							"start": map[string]any{"line": 3, "character": 15},
							"end":   map[string]any{"line": 3, "character": 21},
						},
					}},
				}},
			})
		case "shutdown":
			send(map[string]any{"jsonrpc": "2.0", "id": idVal, "result": nil})
		case "exit":
			os.Exit(0)
		}
	}
}

func publishHelperDiags(send func(map[string]any), uri, text string) {
	diags := []map[string]any{}
	if strings.Contains(text, "BROKEN") {
		msg := fmt.Sprintf("pid=%d undefined: BROKEN", os.Getpid())
		if strings.Contains(text, "DIAG_SECRET") {
			msg += " ghp_1234567890abcdefghij1234567890"
		}
		diags = append(diags, map[string]any{
			"range": map[string]any{
				"start": map[string]any{"line": 2, "character": 4},
				"end":   map[string]any{"line": 2, "character": 10},
			},
			"severity": 1,
			"message":  msg,
			"source":   "helperlsp",
		})
	}
	send(map[string]any{
		"jsonrpc": "2.0",
		"method":  "textDocument/publishDiagnostics",
		"params": map[string]any{
			"uri":         uri,
			"diagnostics": diags,
		},
	})
}

// EDIT-11 & PERF-3: LSPPool starts zero processes before first use, reuses a
// warm server across calls, reaps idle servers after IdleTimeout, and re-spawns
// cleanly on next use.
func TestLSPPoolLazyZeroIdleAndIdleReaper(t *testing.T) {
	ws := t.TempDir()
	goFile := filepath.Join(ws, "main.go")
	if err := os.WriteFile(goFile, []byte("package main\n\nfunc main() { BROKEN() }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var clockMu sync.Mutex
	now := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	nowFn := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	pool := NewLSPPool(LSPPoolConfig{
		WorkspaceRoot: ws,
		Servers:       []LSPServer{helperLSPServer([]string{".go"}, "go")},
		Sandbox:       LSPSandboxOptions{Enforce: false},
		IdleTimeout:   5 * time.Minute,
		SweepInterval: 20 * time.Millisecond,
		BaseEnv:       append(os.Environ(), "GO_WANT_LSP_HELPER=1"),
		Now:           nowFn,
	})
	defer pool.Close()

	// Zero active servers before first use (PERF-3).
	if active := pool.ActiveServers(); len(active) != 0 {
		t.Fatalf("expected 0 active servers before first use, got %v", active)
	}

	// First use spawns lazily.
	r1, err := pool.Query(context.Background(), LSPQueryRequest{
		Action: LSPActionHover, Path: "main.go", Line: 1, Col: 1,
	})
	if err != nil {
		t.Fatalf("first Query: %v", err)
	}
	if len(pool.ActiveServers()) != 1 {
		t.Fatalf("expected 1 active server after first use, got %v", pool.ActiveServers())
	}

	// Second call reuses the exact same LSP child process (same pid=...).
	r2, err := pool.Query(context.Background(), LSPQueryRequest{
		Action: LSPActionHover, Path: "main.go", Line: 1, Col: 1,
	})
	if err != nil {
		t.Fatalf("second Query: %v", err)
	}
	if r1.Hover != r2.Hover {
		t.Fatalf("expected warm server reuse (same pid): %q vs %q", r1.Hover, r2.Hover)
	}

	// Advance clock past IdleTimeout; background reaper stops the child cleanly.
	advance(6 * time.Minute)
	deadline := time.Now().Add(2 * time.Second)
	for len(pool.ActiveServers()) != 0 && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if active := pool.ActiveServers(); len(active) != 0 {
		t.Fatalf("idle server was not reaped: %v", active)
	}

	// Next call lazily spawns a fresh LSP child (different pid=...).
	r3, err := pool.Query(context.Background(), LSPQueryRequest{
		Action: LSPActionHover, Path: "main.go", Line: 1, Col: 1,
	})
	if err != nil {
		t.Fatalf("third Query after reap: %v", err)
	}
	if r3.Hover == r1.Hover {
		t.Fatalf("expected fresh LSP child PID after idle reap, both got %q", r3.Hover)
	}
	if err := pool.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if active := pool.ActiveServers(); len(active) != 0 {
		t.Fatalf("expected 0 active servers after Close, got %v", active)
	}
}

// SBX-6: LSPPool fails closed with SANDBOX_UNAVAILABLE when sandbox is
// unavailable or StatePartial (in-process Landlock), strips Gravity API keys,
// and confines LSP children inside live macOS Seatbelt (blocking ~/.ssh reads).
func TestLSPPoolSandboxEnforcementAndLiveSeatbelt(t *testing.T) {
	ws := t.TempDir()
	goFile := filepath.Join(ws, "main.go")
	if err := os.WriteFile(goFile, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name    string
		outcome sandbox.Outcome
	}{
		{"unavailable", sandbox.Outcome{State: sandbox.StateNone, CommandsAllowed: false}},
		{"state_partial_landlock", sandbox.Outcome{State: sandbox.StatePartial, CommandsAllowed: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pool := NewLSPPool(LSPPoolConfig{
				WorkspaceRoot: ws,
				Servers:       []LSPServer{helperLSPServer([]string{".go"}, "go")},
				Sandbox: LSPSandboxOptions{
					Enforce:   true,
					Outcome:   tc.outcome,
					Workspace: ws,
					Home:      t.TempDir(),
				},
				BaseEnv: append(os.Environ(), "GO_WANT_LSP_HELPER=1"),
			})
			defer pool.Close()

			_, err := pool.Query(context.Background(), LSPQueryRequest{
				Action: LSPActionSymbols, Path: "main.go",
			})
			var ge *errs.Error
			if !errors.As(err, &ge) || ge.Reason != errs.ReasonSandboxUnavailable {
				t.Fatalf("%s: err = %v, want SANDBOX_UNAVAILABLE", tc.name, err)
			}
			if len(pool.ActiveServers()) != 0 {
				t.Fatalf("%s: refused server left active entries", tc.name)
			}
		})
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
	sbxWS := filepath.Join(base, "ws")
	realHome := filepath.Join(base, "real-home")
	linkHome := filepath.Join(base, "link-home")
	_ = os.MkdirAll(sbxWS, 0o755)
	_ = os.MkdirAll(filepath.Join(realHome, ".ssh"), 0o700)
	_ = os.Symlink(realHome, linkHome)

	secretFile := filepath.Join(realHome, ".ssh", "id_ed25519")
	_ = os.WriteFile(secretFile, []byte("LSP-SSH-SECRET"), 0o600)

	// 1. Check GEMINI_API_KEY stripped inside Seatbelt.
	envFile := filepath.Join(sbxWS, "env.go")
	_ = os.WriteFile(envFile, []byte("// CHECK_ENV_KEY\npackage main\n"), 0o644)
	// 2. Check ~/.ssh/id_ed25519 read denied inside Seatbelt even via symlinked Home.
	sshFile := filepath.Join(sbxWS, "ssh.go")
	_ = os.WriteFile(sshFile, []byte("// READ_PATH:"+secretFile+"\npackage main\n"), 0o644)

	pool := NewLSPPool(LSPPoolConfig{
		WorkspaceRoot: sbxWS,
		Servers:       []LSPServer{helperLSPServer([]string{".go"}, "go")},
		Sandbox: LSPSandboxOptions{
			Enforce:   true,
			Outcome:   sandbox.Outcome{State: sandbox.StateBwrap, CommandsAllowed: true},
			Workspace: sbxWS,
			Home:      linkHome, // symlinked home tests canonicalization in wrapLSPCommand!
		},
		BaseEnv: append(os.Environ(), "GO_WANT_LSP_HELPER=1", "GEMINI_API_KEY=super-secret-gemini-key"),
	})
	defer pool.Close()

	envRes, err := pool.Query(context.Background(), LSPQueryRequest{
		Action: LSPActionHover, Path: "env.go", Line: 1, Col: 1,
	})
	if err != nil {
		t.Fatalf("sandboxed hover (env check) failed: %v", err)
	}
	if envRes.Hover != "GEMINI_API_KEY=" {
		t.Fatalf("GEMINI_API_KEY leaked to LSP child: %q", envRes.Hover)
	}

	sshRes, err := pool.Query(context.Background(), LSPQueryRequest{
		Action: LSPActionHover, Path: "ssh.go", Line: 1, Col: 1,
	})
	if err != nil {
		t.Fatalf("sandboxed hover (ssh check) failed: %v", err)
	}
	if strings.Contains(sshRes.Hover, "LSP-SSH-SECRET") || !strings.HasPrefix(sshRes.Hover, "READ_ERR:") {
		t.Fatalf("SBX-6 ESCAPE: LSP child read ~/.ssh/id_ed25519: %q", sshRes.Hover)
	}
}

func TestLSPPoolConcurrentQueriesRace(t *testing.T) {
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "a.go"), []byte("package a\n\nfunc Foo() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "b.go"), []byte("package a\n\nfunc Bar() { BROKEN() }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	pool := NewLSPPool(LSPPoolConfig{
		WorkspaceRoot: ws,
		Servers:       []LSPServer{helperLSPServer([]string{".go"}, "go")},
		Sandbox:       LSPSandboxOptions{Enforce: false},
		BaseEnv:       append(os.Environ(), "GO_WANT_LSP_HELPER=1"),
	})
	defer pool.Close()

	var wg sync.WaitGroup
	errsCh := make(chan error, 16)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ctx := context.Background()
			if i%2 == 0 {
				if _, err := pool.Query(ctx, LSPQueryRequest{Action: LSPActionSymbols, Path: "a.go"}); err != nil {
					errsCh <- err
				}
			} else {
				if _, err := pool.Query(ctx, LSPQueryRequest{Action: LSPActionDiagnostics, Path: "b.go"}); err != nil {
					errsCh <- err
				}
			}
			if _, err := pool.Query(ctx, LSPQueryRequest{Action: LSPActionDefinition, Path: "a.go", Line: 3, Col: 6}); err != nil {
				errsCh <- err
			}
		}(i)
	}
	wg.Wait()
	close(errsCh)
	for err := range errsCh {
		t.Fatalf("concurrent query failed: %v", err)
	}
}

// b5-008: LSPServer.Diagnose fails closed when Wrap == nil, DiagnoseFile
// redacts secrets from diagnostics, and filteredLSPEnv strips secret patterns.
func TestLSPSecurityHardening(t *testing.T) {
	// 1. LSPServer.Diagnose with Wrap == nil refuses to run.
	marker := filepath.Join(t.TempDir(), "ran")
	srv := LSPServer{
		Langs:      []string{".go"},
		Command:    "/bin/sh",
		Args:       []string{"-c", "touch " + marker},
		LanguageID: "go",
	}
	_, err := srv.Diagnose(context.Background(), "file:///x.go", "package x\n", time.Second)
	var ge *errs.Error
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonSandboxUnavailable {
		t.Fatalf("Diagnose without Wrap: err=%v, want SANDBOX_UNAVAILABLE", err)
	}
	if _, serr := os.Stat(marker); serr == nil {
		t.Fatal("SBX-6 escape: unwrapped LSPServer.Diagnose executed command")
	}

	// 2. filteredLSPEnv strips broad secret-key patterns while keeping normal vars.
	gotEnv := filteredLSPEnv([]string{
		"PATH=/usr/bin",
		"HOME=/tmp/home",
		"STRIPE_SECRET_KEY=sk_live_123",
		"NPM_TOKEN=npm_abc",
		"DATABASE_PASSWORD=hunter2",
		"MY_CUSTOM_API_KEY=xyz",
		"lower_token=abc",
		"GOPATH=/tmp/go",
	})
	joined := strings.Join(gotEnv, "\n")
	for _, banned := range []string{"STRIPE_SECRET_KEY", "NPM_TOKEN", "DATABASE_PASSWORD", "MY_CUSTOM_API_KEY", "lower_token"} {
		if strings.Contains(joined, banned) {
			t.Errorf("filteredLSPEnv leaked %s: %v", banned, gotEnv)
		}
	}
	for _, keep := range []string{"PATH=/usr/bin", "HOME=/tmp/home", "GOPATH=/tmp/go"} {
		if !strings.Contains(joined, keep) {
			t.Errorf("filteredLSPEnv dropped %s: %v", keep, gotEnv)
		}
	}

	// 3. LSPPool.DiagnoseFile redacts secrets from Message and Source.
	ws := t.TempDir()
	goFile := filepath.Join(ws, "secret.go")
	src := "package main\n// DIAG_SECRET\nfunc main() { BROKEN() }\n"
	if err := os.WriteFile(goFile, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	red := redact.New()
	red.AddLiteral("helperlsp")
	pool := NewLSPPool(LSPPoolConfig{
		WorkspaceRoot: ws,
		Servers:       []LSPServer{helperLSPServer([]string{".go"}, "go")},
		Sandbox:       LSPSandboxOptions{Enforce: false},
		BaseEnv:       append(os.Environ(), "GO_WANT_LSP_HELPER=1"),
		Redactor:      red,
	})
	defer pool.Close()

	ds, err := pool.DiagnoseFile(context.Background(), goFile, src, 5*time.Second)
	if err != nil {
		t.Fatalf("DiagnoseFile: %v", err)
	}
	if len(ds) == 0 {
		t.Fatal("expected at least one diagnostic")
	}
	if strings.Contains(ds[0].Message, "ghp_1234567890abcdefghij1234567890") {
		t.Fatalf("DiagnoseFile leaked secret in Message: %q", ds[0].Message)
	}
	if strings.Contains(ds[0].Source, "helperlsp") {
		t.Fatalf("DiagnoseFile leaked secret in Source: %q", ds[0].Source)
	}
}

// b5-009: readLoop dispatches server-initiated JSON-RPC replies off-goroutine
// so a blocked stdin pipe / busy writeMu never stalls draining stdout or Close.
func TestLSPReadLoopDoesNotDeadlockOnBlockedStdin(t *testing.T) {
	srvInR, srvInW := io.Pipe()
	srvOutR, srvOutW := io.Pipe()
	defer srvInR.Close()

	c := &lspClient{
		in:          srvInW,
		pending:     map[int]chan lspRPCOutcome{},
		docs:        map[string]*openedDoc{},
		diags:       map[string][]LSPDiagnostic{},
		diagVersion: map[string]int{},
		diagWaiters: map[string][]chan struct{}{},
		readDone:    make(chan struct{}),
		replyCh:     make(chan any, 8),
		replyStop:   make(chan struct{}),
		replyDone:   make(chan struct{}),
	}
	// Register a pending client response that arrives AFTER server-initiated requests.
	respCh := make(chan lspRPCOutcome, 1)
	c.pending[42] = respCh

	go c.replyLoop()
	go c.readLoop(bufio.NewReader(srvOutR))

	writeFrame := func(v map[string]any) {
		b, _ := json.Marshal(v)
		_, _ = fmt.Fprintf(srvOutW, "Content-Length: %d\r\n\r\n%s", len(b), b)
	}

	// Nobody is reading srvInR (stdin pipe is completely blocked!).
	// Send multiple server-initiated requests followed by response id=42.
	for i := 1; i <= 12; i++ {
		writeFrame(map[string]any{
			"jsonrpc": "2.0",
			"id":      i,
			"method":  "workspace/configuration",
			"params":  map[string]any{},
		})
	}
	writeFrame(map[string]any{
		"jsonrpc": "2.0",
		"id":      42,
		"result":  map[string]any{"ok": true},
	})

	// Response 42 MUST arrive even though stdin is completely blocked.
	select {
	case out := <-respCh:
		if out.err != nil {
			t.Fatalf("unexpected rpc error: %v", out.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("readLoop deadlocked on server-initiated replies while stdin was blocked")
	}

	// Close must also finish promptly without deadlocking even with blocked stdin.
	_ = srvOutW.Close()
	closed := make(chan struct{})
	go func() {
		_ = c.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("lspClient.Close deadlocked with blocked stdin")
	}
}
