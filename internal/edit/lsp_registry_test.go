package edit

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/fledgeling-co/gravity/internal/errs"
)

func fakeLookPath(installed map[string]string) func(string) (string, error) {
	return func(name string) (string, error) {
		if p, ok := installed[name]; ok {
			return p, nil
		}
		return "", errors.New("not found")
	}
}

func TestDetectLSPServersAllStacksAndPythonPreference(t *testing.T) {
	all := map[string]string{
		"gopls":                      "/usr/local/bin/gopls",
		"typescript-language-server": "/usr/local/bin/typescript-language-server",
		"basedpyright-langserver":    "/usr/local/bin/basedpyright-langserver",
		"pyright-langserver":         "/usr/local/bin/pyright-langserver",
		"rust-analyzer":              "/usr/local/bin/rust-analyzer",
		"clangd":                     "/usr/local/bin/clangd",
		"zls":                        "/usr/local/bin/zls",
		"jdtls":                      "/usr/local/bin/jdtls",
	}
	got := DetectLSPServersWithLookup(fakeLookPath(all))
	if len(got) != 7 {
		t.Fatalf("detected %d servers, want 7: %+v", len(got), got)
	}
	byLang := map[string]LSPServer{}
	for _, s := range got {
		byLang[s.LanguageID] = s
	}
	if byLang["go"].Command != "/usr/local/bin/gopls" {
		t.Errorf("go server = %+v", byLang["go"])
	}
	if byLang["typescript"].Command != "/usr/local/bin/typescript-language-server" || len(byLang["typescript"].Args) != 1 || byLang["typescript"].Args[0] != "--stdio" {
		t.Errorf("typescript server = %+v", byLang["typescript"])
	}
	// basedpyright-langserver must be preferred over pyright-langserver.
	if byLang["python"].Command != "/usr/local/bin/basedpyright-langserver" || len(byLang["python"].Args) != 1 || byLang["python"].Args[0] != "--stdio" {
		t.Errorf("python server = %+v, want basedpyright-langserver --stdio", byLang["python"])
	}
	if byLang["rust"].Command != "/usr/local/bin/rust-analyzer" {
		t.Errorf("rust server = %+v", byLang["rust"])
	}
	if byLang["cpp"].Command != "/usr/local/bin/clangd" {
		t.Errorf("cpp server = %+v", byLang["cpp"])
	}
	if byLang["zig"].Command != "/usr/local/bin/zls" {
		t.Errorf("zig server = %+v", byLang["zig"])
	}
	if byLang["java"].Command != "/usr/local/bin/jdtls" {
		t.Errorf("java server = %+v", byLang["java"])
	}

	// Fallback to pyright-langserver when basedpyright-langserver is absent.
	pyFallback := DetectLSPServersWithLookup(fakeLookPath(map[string]string{
		"pyright-langserver": "/opt/bin/pyright-langserver",
	}))
	if len(pyFallback) != 1 || pyFallback[0].Command != "/opt/bin/pyright-langserver" {
		t.Fatalf("python fallback = %+v, want pyright-langserver", pyFallback)
	}
}

func TestMergeCustomLSPServersAndValidation(t *testing.T) {
	detected := DetectLSPServersWithLookup(fakeLookPath(map[string]string{
		"gopls":                   "/usr/bin/gopls",
		"basedpyright-langserver": "/usr/bin/basedpyright-langserver",
		"rust-analyzer":           "/usr/bin/rust-analyzer",
	}))

	custom := []CustomLSPServer{
		// Replace python server with custom binary resolved via lookPath.
		{Language: "python", Command: "ruff-lsp", Args: []string{"--stdio"}},
		// Disable rust auto-detected server.
		{Language: "rust", Disabled: true},
		// Add brand-new language with explicit extensions.
		{Language: "ruby", Extensions: []string{"rb"}, Command: "/opt/bin/solargraph", Args: []string{"stdio"}},
	}
	merged, err := MergeCustomLSPServers(detected, custom, fakeLookPath(map[string]string{
		"ruff-lsp": "/custom/bin/ruff-lsp",
	}))
	if err != nil {
		t.Fatalf("MergeCustomLSPServers: %v", err)
	}
	if srv, ok := MatchLSPServer(merged, "main.go"); !ok || srv.Command != "/usr/bin/gopls" {
		t.Errorf("go server lost: %+v ok=%v", srv, ok)
	}
	if srv, ok := MatchLSPServer(merged, "app.py"); !ok || srv.Command != "/custom/bin/ruff-lsp" {
		t.Errorf("python override failed: %+v ok=%v", srv, ok)
	}
	if _, ok := MatchLSPServer(merged, "lib.rs"); ok {
		t.Error("disabled rust server should be removed")
	}
	if srv, ok := MatchLSPServer(merged, "app.rb"); !ok || srv.Command != "/opt/bin/solargraph" || srv.LanguageID != "ruby" {
		t.Errorf("custom ruby server failed: %+v ok=%v", srv, ok)
	}

	// Negative validation tests.
	for _, tc := range []struct {
		name string
		c    CustomLSPServer
	}{
		{"empty command", CustomLSPServer{Language: "go"}},
		{"unknown language without extensions", CustomLSPServer{Language: "elixir", Command: "/bin/elixir-ls"}},
		{"control chars in command", CustomLSPServer{Language: "go", Command: "gopls\n--evil"}},
		{"control chars in args", CustomLSPServer{Language: "go", Command: "gopls", Args: []string{"a\rb"}}},
		{"bad extension", CustomLSPServer{Language: "x", Extensions: []string{"../evil"}, Command: "/bin/x"}},
		{"disabled without selector", CustomLSPServer{Disabled: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := MergeCustomLSPServers(detected, []CustomLSPServer{tc.c}, nil)
			var ge *errs.Error
			if !errors.As(err, &ge) || ge.Reason != errs.ReasonInvalidConfigValue {
				t.Fatalf("%s: err = %v, want INVALID_CONFIG_VALUE", tc.name, err)
			}
		})
	}
}

func TestLoadUserLSPConfigAndLanguageIDForFile(t *testing.T) {
	// Missing file returns nil, nil.
	if got, err := LoadUserLSPConfig(filepath.Join(t.TempDir(), "missing.json")); err != nil || got != nil {
		t.Fatalf("missing file = %+v, %v", got, err)
	}

	// Map shape.
	mapPath := filepath.Join(t.TempDir(), "lsp-map.json")
	if err := os.WriteFile(mapPath, []byte(`{
		"servers": {
			"python": {"command": "/opt/pylsp", "args": ["--stdio"]},
			"rust": {"disabled": true}
		}
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	gotMap, err := LoadUserLSPConfig(mapPath)
	if err != nil || len(gotMap) != 2 {
		t.Fatalf("LoadUserLSPConfig map = %+v err=%v", gotMap, err)
	}
	if gotMap[0].Language != "python" || gotMap[1].Language != "rust" || !gotMap[1].Disabled {
		t.Fatalf("unexpected map parse: %+v", gotMap)
	}

	// Array shape.
	arrPath := filepath.Join(t.TempDir(), "lsp-arr.json")
	if err := os.WriteFile(arrPath, []byte(`{
		"servers": [{"language": "zig", "command": "/opt/zls"}]
	}`), 0o600); err != nil {
		t.Fatal(err)
	}
	gotArr, err := LoadUserLSPConfig(arrPath)
	if err != nil || len(gotArr) != 1 || gotArr[0].Language != "zig" {
		t.Fatalf("LoadUserLSPConfig array = %+v err=%v", gotArr, err)
	}

	// LanguageID mapping.
	cases := map[string]string{
		"a.go": "go", "a.ts": "typescript", "a.tsx": "typescriptreact",
		"a.js": "javascript", "a.jsx": "javascriptreact", "a.py": "python",
		"a.rs": "rust", "a.c": "c", "a.cpp": "cpp", "a.zig": "zig", "a.java": "java",
	}
	for file, want := range cases {
		if got := LanguageIDForFile(file, "fallback"); got != want {
			t.Errorf("LanguageIDForFile(%q) = %q, want %q", file, got, want)
		}
	}
}
