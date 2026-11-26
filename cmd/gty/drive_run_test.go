package main

import "testing"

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
