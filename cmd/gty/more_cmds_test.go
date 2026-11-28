package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/outcome"
)

func TestModelsListAndDescribe(t *testing.T) {
	var buf bytes.Buffer
	if code := cmdModels(cli.Invocation{Group: "models", Command: "list"}, &buf); code != outcome.ExitDone {
		t.Fatalf("models list code = %d", code)
	}
	if !strings.Contains(buf.String(), "gemini-4-argon") || !strings.Contains(buf.String(), "gemini-4-neon") {
		t.Fatalf("models list missing registry entries:\n%s", buf.String())
	}
	buf.Reset()
	if code := cmdModels(cli.Invocation{Group: "models", Command: "describe", Positionals: []string{"gemini-4-neon"}}, &buf); code != outcome.ExitDone {
		t.Fatalf("models describe code = %d", code)
	}
	if !strings.Contains(buf.String(), "gemini-4-neon") || !strings.Contains(buf.String(), "price") {
		t.Fatalf("models describe output:\n%s", buf.String())
	}
}

func TestEvalMigrateFromRealAgyLayout(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))

	// Populate a realistic ~/.gemini layout (antigravity-cli + config/mcp_config.json).
	_ = os.MkdirAll(filepath.Join(home, ".gemini", "antigravity-cli", "skills", "custom-skill"), 0o755)
	_ = os.MkdirAll(filepath.Join(home, ".gemini", "config"), 0o755)
	_ = os.MkdirAll(filepath.Join(home, ".gemini", "rules"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".gemini", "GEMINI.md"), []byte("# instructions\n"), 0o644)
	_ = os.WriteFile(filepath.Join(home, ".gemini", "rules", "style.md"), []byte("rule\n"), 0o644)
	_ = os.WriteFile(filepath.Join(home, ".gemini", "antigravity-cli", "settings.json"),
		[]byte(`{"agentMode":"accept-edits","notifications":true}`), 0o644)
	_ = os.WriteFile(filepath.Join(home, ".gemini", "config", "mcp_config.json"),
		[]byte(`{"mcpServers":{"router":{"serverUrl":"http://127.0.0.1:8879/mcp"},"local":{"command":"/usr/bin/my-mcp"}}}`), 0o644)

	rep := evalMigrateFrom(home)
	if len(rep.InstructionFiles) != 1 || len(rep.Skills) != 1 || len(rep.Rules) != 1 {
		t.Fatalf("unexpected migration counts: %+v", rep)
	}
	if rep.Mode != "accept-edits" {
		t.Errorf("Mode = %q, want accept-edits", rep.Mode)
	}
	if len(rep.MCPAdded) != 2 {
		t.Errorf("MCPAdded = %+v, want 2 servers", rep.MCPAdded)
	}
	if len(rep.Unmapped) != 1 || rep.Unmapped[0] != "notifications" {
		t.Errorf("Unmapped = %v, want [notifications]", rep.Unmapped)
	}
}
