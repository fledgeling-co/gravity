package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/redact"
)

func TestMemorySlashAndCLIWorkflow(t *testing.T) {
	cfgHome := filepath.Join(t.TempDir(), "cfg")
	stateHome := filepath.Join(t.TempDir(), "state")
	repo := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfgHome)
	t.Setenv("XDG_STATE_HOME", stateHome)
	t.Chdir(repo)
	selectedConfig = ""
	t.Cleanup(func() { selectedConfig = "" })

	red := redact.New()
	apiKey := "AIzaSyA12345678901234567890123456789012"

	// Empty list.
	if out := handleMemorySlashCommand(repo, "list", red); !strings.Contains(out, "no memories saved") {
		t.Fatalf("empty list = %q", out)
	}

	// Add project memory with secret -> redacted before save.
	if out := handleMemorySlashCommand(repo, "add build-cmd run go test with "+apiKey, red); !strings.Contains(out, "saved memory project/build-cmd") {
		t.Fatalf("add project = %q", out)
	}
	// Add global memory.
	if out := handleMemorySlashCommand(repo, "add --global style prefer concise tests", red); !strings.Contains(out, "saved memory global/style") {
		t.Fatalf("add global = %q", out)
	}

	// View verifies redaction.
	viewed := handleMemorySlashCommand(repo, "view build-cmd", red)
	if strings.Contains(viewed, apiKey) || !strings.Contains(viewed, "[redacted]") {
		t.Fatalf("view leaked secret or missed redaction: %q", viewed)
	}

	// Recall finds matching entry.
	recalled := handleMemorySlashCommand(repo, "recall concise", red)
	if !strings.Contains(recalled, "style") {
		t.Fatalf("recall = %q", recalled)
	}

	// Toggle flips memory.enabled and auto-save in active config.
	toggledOff := handleMemorySlashCommand(repo, "toggle off", red)
	if toggledOff != "memory.enabled = false" {
		t.Fatalf("toggle off = %q", toggledOff)
	}
	toggledAuto := handleMemorySlashCommand(repo, "toggle auto-save on", red)
	if toggledAuto != "memory.auto_save = true" {
		t.Fatalf("toggle auto-save on = %q", toggledAuto)
	}

	// CLI cmdMemory list & forget.
	var buf bytes.Buffer
	if code := cmdMemory(cli.Invocation{Command: "list"}, &buf); code != outcome.ExitDone || !strings.Contains(buf.String(), "build-cmd") {
		t.Fatalf("cmdMemory list = (%d, %q)", code, buf.String())
	}
	buf.Reset()
	if code := cmdMemory(cli.Invocation{Command: "forget", Positionals: []string{"build-cmd"}}, &buf); code != outcome.ExitDone || !strings.Contains(buf.String(), "forgot project memory build-cmd") {
		t.Fatalf("cmdMemory forget = (%d, %q)", code, buf.String())
	}
}

func TestInitSlashAndCLIWorkflow(t *testing.T) {
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module example.com/initdemo\n\ngo 1.26.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)

	// 1. Preview without --write does NOT create AGENTS.md.
	preview := handleInitSlashCommand(repo, "")
	if !strings.Contains(preview, "preview for AGENTS.md") || !strings.Contains(preview, "example.com/initdemo") {
		t.Fatalf("unexpected /init preview:\n%s", preview)
	}
	if _, err := os.Stat(filepath.Join(repo, "AGENTS.md")); !os.IsNotExist(err) {
		t.Fatal("/init preview must not write AGENTS.md without explicit confirmation")
	}

	// 2. Explicit --write creates AGENTS.md.
	var buf bytes.Buffer
	if code := cmdInit(cli.Invocation{Bools: map[string]bool{"write": true}}, &buf); code != outcome.ExitDone {
		t.Fatalf("cmdInit --write = (%d, %q)", code, buf.String())
	}
	if _, err := os.Stat(filepath.Join(repo, "AGENTS.md")); err != nil {
		t.Fatalf("AGENTS.md not created: %v", err)
	}

	// 3. Second --write without --force fails instead of silently overwriting.
	buf.Reset()
	if code := cmdInit(cli.Invocation{Bools: map[string]bool{"write": true}}, &buf); code == outcome.ExitDone || !strings.Contains(buf.String(), "--force") {
		t.Fatalf("expected overwrite refusal without --force, got (%d, %q)", code, buf.String())
	}

	// 4. --write --force succeeds.
	buf.Reset()
	if code := cmdInit(cli.Invocation{Bools: map[string]bool{"write": true, "force": true}}, &buf); code != outcome.ExitDone {
		t.Fatalf("cmdInit --write --force = (%d, %q)", code, buf.String())
	}
}
