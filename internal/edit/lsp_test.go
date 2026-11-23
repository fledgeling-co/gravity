package edit

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// EDIT-8: diagnostics from a configured language server reach the result, capped.
func TestLSPDiagnose(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "fakelsp")
	build := exec.Command("go", "build", "-o", bin, "./testdata/fakelsp")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build fakelsp: %v\n%s", err, out)
	}

	srv := LSPServer{Langs: []string{".go"}, Command: bin, LanguageID: "go"}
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
	srv := LSPServer{Langs: []string{".go"}, Command: "/nonexistent/lsp", LanguageID: "go"}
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
