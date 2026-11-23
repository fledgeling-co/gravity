package mcp

import (
	"path/filepath"
	"testing"
)

// EXT-1: MCP servers round-trip through the config, and validation catches a
// stdio server with no command / http with no url.
func TestConfigRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mcp.json")
	c := &Config{}
	if err := c.AddServer(ServerConfig{Name: "router", Transport: HTTP, URL: "http://127.0.0.1:8879/mcp"}); err != nil {
		t.Fatal(err)
	}
	if err := c.AddServer(ServerConfig{Name: "local", Transport: Stdio, Command: "/usr/bin/some-mcp"}); err != nil {
		t.Fatal(err)
	}
	if err := c.AddServer(ServerConfig{Name: "bad", Transport: Stdio}); err == nil {
		t.Error("a stdio server with no command should be rejected")
	}
	if err := c.Save(path); err != nil {
		t.Fatal(err)
	}
	c2, err := LoadConfig(path)
	if err != nil || len(c2.Servers) != 2 {
		t.Fatalf("reloaded %d servers err=%v", len(c2.Servers), err)
	}
	if !c2.RemoveServer("local") || c2.RemoveServer("nope") {
		t.Error("remove semantics wrong")
	}
}

func TestLoadConfigMissing(t *testing.T) {
	c, err := LoadConfig(filepath.Join(t.TempDir(), "none.json"))
	if err != nil || len(c.Servers) != 0 {
		t.Errorf("missing config should be empty, got %d err=%v", len(c.Servers), err)
	}
}
