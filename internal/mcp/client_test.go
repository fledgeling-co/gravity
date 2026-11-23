package mcp

import (
	"context"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// EXT-1: the MCP client initializes, lists and calls tools over stdio.
func TestStdioClient(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "fakemcp")
	if out, err := exec.Command("go", "build", "-o", bin, "./testdata/fakemcp").CombinedOutput(); err != nil {
		t.Fatalf("build fakemcp: %v\n%s", err, out)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := DialStdio(ctx, bin, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	tools, err := c.ListTools(ctx)
	if err != nil || len(tools) != 1 || tools[0].Name != "echo" {
		t.Fatalf("tools = %+v err=%v", tools, err)
	}
	out, isErr, err := c.Call(ctx, "echo", map[string]any{"text": "hi"})
	if err != nil || isErr || out != "echo: hi" {
		t.Fatalf("call = %q isErr=%v err=%v", out, isErr, err)
	}
}
