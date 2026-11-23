package config

import "testing"

// CFG-6: migration maps what it can, dedups MCP against the router, and reports
// the rest rather than dropping it.
func TestMigrateAgy(t *testing.T) {
	a := AgySettings{
		InstructionFiles: []string{"GEMINI.md"},
		MCP: []AgyMCPServer{
			{Name: "router", URL: "http://127.0.0.1:8879/mcp"},
			{Name: "local", Command: "/usr/bin/some-mcp"},
		},
		Skills: []string{"deploy"},
		Rules:  []string{"no-force-push"},
		Mode:   "yolo",
		Extra:  map[string]string{"telemetry.endpoint": "x", "ui.theme": "y"},
	}
	router := map[string]bool{"http://127.0.0.1:8879/mcp": true}
	r := MigrateAgy(a, router)

	if len(r.InstructionFiles) != 1 || r.Skills[0] != "deploy" || r.Rules[0] != "no-force-push" {
		t.Errorf("carried-over settings wrong: %+v", r)
	}
	if len(r.MCPDeduped) != 1 || r.MCPDeduped[0] != "router" {
		t.Errorf("router server should be deduped: %+v", r.MCPDeduped)
	}
	if len(r.MCPAdded) != 1 || r.MCPAdded[0].Name != "local" {
		t.Errorf("local server should be added: %+v", r.MCPAdded)
	}
	if r.Mode != "auto" {
		t.Errorf("yolo should map to auto, got %q", r.Mode)
	}
	if len(r.Unmapped) != 2 {
		t.Errorf("two extra settings should be reported unmapped, got %v", r.Unmapped)
	}
}

func TestMigrateReportsUnmappableMode(t *testing.T) {
	r := MigrateAgy(AgySettings{Mode: "turbo"}, nil)
	if r.Mode != "" {
		t.Error("an unknown mode must not be guessed")
	}
	found := false
	for _, u := range r.Unmapped {
		if u == "mode=turbo" {
			found = true
		}
	}
	if !found {
		t.Error("unmappable mode should be reported")
	}
}
