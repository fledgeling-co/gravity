package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProjectGeminiConfigPresent(t *testing.T) {
	clean := t.TempDir()
	if projectGeminiConfigPresent(clean) {
		t.Error("a workspace with no .gemini/ must report absent")
	}
	withCfg := t.TempDir()
	if err := os.Mkdir(filepath.Join(withCfg, ".gemini"), 0o755); err != nil {
		t.Fatal(err)
	}
	if !projectGeminiConfigPresent(withCfg) {
		t.Error("a workspace with a project .gemini/ must be detected so the drive path declines")
	}
}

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
