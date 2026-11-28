package edit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/redact"
)

func TestLSPQueryDeclaration(t *testing.T) {
	decl := LSPQueryDeclaration()
	if decl.Name != "lsp_query" {
		t.Fatalf("decl.Name = %q, want lsp_query", decl.Name)
	}
	for _, prop := range []string{"action", "path", "line", "col"} {
		if _, ok := decl.Parameters.Properties[prop]; !ok {
			t.Errorf("LSPQueryDeclaration missing property %q", prop)
		}
	}
	if len(decl.Parameters.Required) != 2 {
		t.Fatalf("Required = %v, want [action path]", decl.Parameters.Required)
	}
}

func TestLSPQueryAllActionsAndRedaction(t *testing.T) {
	ws := t.TempDir()
	src := "package app\n\nfunc Greet(name string) string {\n\treturn name\n}\n"
	if err := os.WriteFile(filepath.Join(ws, "app.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	secretFile := filepath.Join(ws, "secret.go")
	if err := os.WriteFile(secretFile, []byte("// LEAK_SECRET DIAG_SECRET\npackage app\nfunc X() { BROKEN() }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	red := redact.New()
	red.AddLiteral("TOPSECRET_VALUE_999")

	pool := NewLSPPool(LSPPoolConfig{
		WorkspaceRoot: ws,
		Servers:       []LSPServer{helperLSPServer([]string{".go"}, "go")},
		Sandbox:       LSPSandboxOptions{Enforce: false},
		BaseEnv:       append(os.Environ(), "GO_WANT_LSP_HELPER=1"),
		Redactor:      red,
	})
	defer pool.Close()

	ctx := context.Background()

	// 1. definition (LocationLink, 0-based -> 1-based line 3 col 6, with preview).
	def, err := Query(ctx, pool, LSPQueryRequest{
		Action: LSPActionDefinition, Path: "app.go", Line: 3, Col: 6,
	})
	if err != nil {
		t.Fatalf("definition: %v", err)
	}
	if len(def.Locations) != 1 || def.Locations[0].Path != "app.go" || def.Locations[0].Line != 3 || def.Locations[0].Col != 6 {
		t.Fatalf("definition locations = %+v", def.Locations)
	}
	if !strings.Contains(def.Locations[0].Preview, "func Greet") {
		t.Errorf("definition preview = %q, want func Greet", def.Locations[0].Preview)
	}

	// 2. references.
	refs, err := pool.Query(ctx, LSPQueryRequest{
		Action: LSPActionReferences, Path: "app.go", Line: 3, Col: 6,
	})
	if err != nil {
		t.Fatalf("references: %v", err)
	}
	if len(refs.Locations) != 2 || refs.Locations[1].Line != 5 || refs.Locations[1].Col != 2 {
		t.Fatalf("references locations = %+v", refs.Locations)
	}

	// 3. hover (verifies 1-based -> 0-based conversion sent to LSP).
	hov, err := pool.Query(ctx, LSPQueryRequest{
		Action: LSPActionHover, Path: "app.go", Line: 3, Col: 6,
	})
	if err != nil {
		t.Fatalf("hover: %v", err)
	}
	if !strings.Contains(hov.Hover, "line=2 col=5") || !strings.Contains(hov.Text, "func Greet") {
		t.Fatalf("hover = %+v", hov)
	}

	// 4. symbols (hierarchical DocumentSymbol flattened with Container).
	syms, err := pool.Query(ctx, LSPQueryRequest{
		Action: LSPActionSymbols, Path: "app.go",
	})
	if err != nil {
		t.Fatalf("symbols: %v", err)
	}
	if len(syms.Symbols) != 2 {
		t.Fatalf("symbols = %+v, want 2", syms.Symbols)
	}
	if syms.Symbols[0].Name != "Server" || syms.Symbols[0].Kind != "struct" || syms.Symbols[0].Line != 2 {
		t.Errorf("symbol[0] = %+v", syms.Symbols[0])
	}
	if syms.Symbols[1].Name != "Handle" || syms.Symbols[1].Container != "Server" || syms.Symbols[1].Kind != "method" || syms.Symbols[1].Line != 4 {
		t.Errorf("symbol[1] = %+v", syms.Symbols[1])
	}
	if !strings.Contains(syms.Text, "Server.Handle") {
		t.Errorf("symbols text missing Server.Handle:\n%s", syms.Text)
	}

	// 5. diagnostics + redaction (both default pattern ghp_... and custom literal redacted).
	diagRes, err := pool.Query(ctx, LSPQueryRequest{
		Action: LSPActionDiagnostics, Path: "secret.go",
	})
	if err != nil {
		t.Fatalf("diagnostics: %v", err)
	}
	if len(diagRes.Diagnostics) != 1 || strings.Contains(diagRes.Text, "ghp_") || !strings.Contains(diagRes.Text, redact.Mask) {
		t.Fatalf("diagnostics redaction failed: %+v", diagRes)
	}

	hovSecret, err := pool.Query(ctx, LSPQueryRequest{
		Action: LSPActionHover, Path: "secret.go", Line: 1, Col: 1,
	})
	if err != nil {
		t.Fatalf("hover secret: %v", err)
	}
	if strings.Contains(hovSecret.Text, "ghp_") || strings.Contains(hovSecret.Text, "TOPSECRET_VALUE_999") || !strings.Contains(hovSecret.Text, redact.Mask) {
		t.Fatalf("hover redaction failed: %q", hovSecret.Text)
	}

	// 6. Updating file on disk triggers didChange and clears diagnostics.
	if err := os.WriteFile(secretFile, []byte("package app\nfunc Clean() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cleanDiag, err := pool.Query(ctx, LSPQueryRequest{
		Action: LSPActionDiagnostics, Path: "secret.go",
	})
	if err != nil {
		t.Fatalf("diagnostics after edit: %v", err)
	}
	if len(cleanDiag.Diagnostics) != 0 || !strings.Contains(cleanDiag.Text, "No diagnostics") {
		t.Fatalf("expected diagnostics cleared after didChange, got %+v", cleanDiag)
	}
}

func TestLSPQuerySecurityAndErrors(t *testing.T) {
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "escape.go")
	_ = os.WriteFile(outsideFile, []byte("package escape\n"), 0o644)

	ws := t.TempDir()
	_ = os.WriteFile(filepath.Join(ws, "main.go"), []byte("package main\n"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "notes.txt"), []byte("hello\n"), 0o644)
	_ = os.WriteFile(filepath.Join(ws, "bin.go"), []byte{0x00, 0x01, 0x02}, 0o644)
	_ = os.Symlink(outsideFile, filepath.Join(ws, "link.go"))

	pool := NewLSPPool(LSPPoolConfig{
		WorkspaceRoot: ws,
		Servers:       []LSPServer{helperLSPServer([]string{".go"}, "go")},
		Sandbox:       LSPSandboxOptions{Enforce: false},
		BaseEnv:       append(os.Environ(), "GO_WANT_LSP_HELPER=1"),
	})
	defer pool.Close()

	ctx := context.Background()

	// 1. Traversal outside workspace -> PATH_OUTSIDE_WORKSPACE.
	_, err := pool.Query(ctx, LSPQueryRequest{Action: LSPActionSymbols, Path: "../escape.go"})
	var ge *errs.Error
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonPathOutsideWorkspace {
		t.Fatalf("traversal err = %v, want PATH_OUTSIDE_WORKSPACE", err)
	}

	// 2. Symlink escaping workspace -> PATH_OUTSIDE_WORKSPACE.
	_, err = pool.Query(ctx, LSPQueryRequest{Action: LSPActionSymbols, Path: "link.go"})
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonPathOutsideWorkspace {
		t.Fatalf("symlink escape err = %v, want PATH_OUTSIDE_WORKSPACE", err)
	}

	// 3. Unmatched extension -> LSP_UNAVAILABLE.
	_, err = pool.Query(ctx, LSPQueryRequest{Action: LSPActionSymbols, Path: "notes.txt"})
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonLSPUnavailable {
		t.Fatalf("unmatched ext err = %v, want LSP_UNAVAILABLE", err)
	}

	// 4. Write/unsupported action refused (read-only tool).
	_, err = pool.Query(ctx, LSPQueryRequest{Action: LSPAction("rename"), Path: "main.go", Line: 1, Col: 1})
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonInvalidConfigValue {
		t.Fatalf("invalid action err = %v, want INVALID_CONFIG_VALUE", err)
	}

	// 5. Missing 1-based line/col for positional query refused.
	_, err = pool.Query(ctx, LSPQueryRequest{Action: LSPActionDefinition, Path: "main.go"})
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonInvalidConfigValue {
		t.Fatalf("missing line/col err = %v, want INVALID_CONFIG_VALUE", err)
	}

	// 6. Binary file refused.
	_, err = pool.Query(ctx, LSPQueryRequest{Action: LSPActionSymbols, Path: "bin.go"})
	if err == nil {
		t.Fatal("binary file should be rejected")
	}

	// 7. Nil pool -> LSP_UNAVAILABLE.
	_, err = Query(ctx, nil, LSPQueryRequest{Action: LSPActionSymbols, Path: "main.go"})
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonLSPUnavailable {
		t.Fatalf("nil pool err = %v, want LSP_UNAVAILABLE", err)
	}
}

// Regression: if a language server crashes immediately after didOpen or
// didChange before publishing diagnostics, Query(diagnostics) must return
// LSP_UNAVAILABLE rather than silently returning "No diagnostics" or stale v1
// diagnostics, and subsequent queries must transparently respawn a fresh child.
func TestLSPQueryDiagnosticsCrashReturnsLSPUnavailable(t *testing.T) {
	ws := t.TempDir()
	openCrashFile := filepath.Join(ws, "crash_open.go")
	changeCrashFile := filepath.Join(ws, "crash_change.go")
	healthyFile := filepath.Join(ws, "healthy.go")
	_ = os.WriteFile(openCrashFile, []byte("// CRASH_ON_OPEN\npackage a\n"), 0o644)
	_ = os.WriteFile(changeCrashFile, []byte("package a\nfunc F() { BROKEN() }\n"), 0o644)
	_ = os.WriteFile(healthyFile, []byte("package a\nfunc OK() {}\n"), 0o644)

	pool := NewLSPPool(LSPPoolConfig{
		WorkspaceRoot: ws,
		Servers:       []LSPServer{helperLSPServer([]string{".go"}, "go")},
		Sandbox:       LSPSandboxOptions{Enforce: false},
		BaseEnv:       append(os.Environ(), "GO_WANT_LSP_HELPER=1"),
	})
	defer pool.Close()

	ctx := context.Background()

	// 1. Crash on didOpen must fail with LSP_UNAVAILABLE (not empty diagnostics).
	_, err := pool.Query(ctx, LSPQueryRequest{Action: LSPActionDiagnostics, Path: "crash_open.go"})
	var ge *errs.Error
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonLSPUnavailable {
		t.Fatalf("didOpen crash err = %v, want LSP_UNAVAILABLE", err)
	}

	// 2. Next query transparently respawns and collects v1 diagnostics on crash_change.go.
	v1, err := pool.Query(ctx, LSPQueryRequest{Action: LSPActionDiagnostics, Path: "crash_change.go"})
	if err != nil || len(v1.Diagnostics) != 1 {
		t.Fatalf("v1 diagnostics = %+v err=%v, want 1 diagnostic", v1, err)
	}

	// 3. Edit crash_change.go so server crashes on didChange -> must return
	// LSP_UNAVAILABLE, NEVER stale v1 diagnostics.
	_ = os.WriteFile(changeCrashFile, []byte("// CRASH_ON_CHANGE\npackage a\n"), 0o644)
	_, err = pool.Query(ctx, LSPQueryRequest{Action: LSPActionDiagnostics, Path: "crash_change.go"})
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonLSPUnavailable {
		t.Fatalf("didChange crash err = %v, want LSP_UNAVAILABLE", err)
	}

	// 4. Pool recovers cleanly on a healthy file after the crash.
	okRes, err := pool.Query(ctx, LSPQueryRequest{Action: LSPActionDiagnostics, Path: "healthy.go"})
	if err != nil || len(okRes.Diagnostics) != 0 {
		t.Fatalf("healthy recovery = %+v err=%v", okRes, err)
	}
}
