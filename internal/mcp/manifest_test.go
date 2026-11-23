package mcp

import (
	"testing"
)

func TestManifestKeyAndRoundTrip(t *testing.T) {
	a := ServerConfig{Name: "s", Transport: Stdio, Command: "x", Args: []string{"-a"}, Env: map[string]string{"K": "1"}}
	b := a
	if ManifestKey(a) != ManifestKey(b) {
		t.Error("same config should give the same key")
	}
	c := a
	c.Args = []string{"-b"}
	if ManifestKey(a) == ManifestKey(c) {
		t.Error("changed args should give a different key (cache never describes a different server)")
	}

	dir := t.TempDir()
	if _, ok := LoadManifest(dir, a); ok {
		t.Error("no manifest should exist yet")
	}
	defs := []ToolDef{{Name: "echo", Description: "echoes"}}
	if err := SaveManifest(dir, a, defs); err != nil {
		t.Fatal(err)
	}
	got, ok := LoadManifest(dir, a)
	if !ok || len(got) != 1 || got[0].Name != "echo" {
		t.Errorf("round-trip failed: %+v ok=%v", got, ok)
	}
}
