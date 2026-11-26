package agydrive

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestBuildConfigDirDisablesBaseToolsAndUserMCP(t *testing.T) {
	dir, cleanup, err := BuildConfigDir("/work/project", "gravity", "/bin/gty", []string{"__acp-tools", "--cwd", "/work/project"})
	if err != nil {
		t.Fatalf("BuildConfigDir: %v", err)
	}
	defer func() { _ = cleanup() }()

	b, err := os.ReadFile(filepath.Join(dir, "settings.json"))
	if err != nil {
		t.Fatalf("read settings.json: %v", err)
	}
	var s struct {
		CoreTools    []string       `json:"coreTools"`
		ExcludeTools []string       `json:"excludeTools"`
		Tools        map[string]any `json:"tools"`
		MCPServers   map[string]any `json:"mcpServers"`
	}
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatalf("decode settings.json: %v", err)
	}
	if len(s.CoreTools) != 0 {
		t.Errorf("coreTools must be empty to disable agy's built-ins, got %v", s.CoreTools)
	}
	if len(s.ExcludeTools) == 0 {
		t.Errorf("excludeTools denylist must name agy's built-ins as a second layer")
	}
	if core, ok := s.Tools["core"].([]any); !ok || len(core) != 0 {
		t.Errorf("tools.core must be an empty list, got %v", s.Tools["core"])
	}
	if len(s.MCPServers) != 1 {
		t.Errorf("isolated config must declare exactly gravity's server and none of the user's, got %v", s.MCPServers)
	}
	if _, ok := s.MCPServers["gravity"]; !ok {
		t.Errorf("gravity's MCP server must be declared so agy treats its tools as supported, got %v", s.MCPServers)
	}

	g, err := os.ReadFile(filepath.Join(dir, "GEMINI.md"))
	if err != nil || len(g) == 0 {
		t.Errorf("GEMINI.md addendum missing: err=%v len=%d", err, len(g))
	}

	// The workspace must be trusted so a driven run is not blocked on a prompt.
	tf, err := os.ReadFile(filepath.Join(dir, "trustedFolders.json"))
	if err != nil {
		t.Fatalf("trustedFolders.json missing: %v", err)
	}
	var trust map[string]string
	if json.Unmarshal(tf, &trust) != nil || trust["/work/project"] != "TRUST_FOLDER" {
		t.Errorf("workspace not trusted: %s", tf)
	}
}

func TestBuildConfigDirCleanupRemoves(t *testing.T) {
	dir, cleanup, err := BuildConfigDir("/work/project", "gravity", "/bin/gty", nil)
	if err != nil {
		t.Fatalf("BuildConfigDir: %v", err)
	}
	if err := cleanup(); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("cleanup must remove the dir, stat err=%v", err)
	}
}
