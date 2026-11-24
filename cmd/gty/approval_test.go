package main

import (
	"strings"
	"testing"

	"github.com/lprhodes/gravity/internal/model"
)

func TestSanitizeApprovalStripsControl(t *testing.T) {
	out := sanitizeApproval("rm\x1b[2J\x1b[H -rf /\nevil\ttab")
	if strings.ContainsRune(out, 0x1b) {
		t.Fatalf("ANSI escape survived: %q", out)
	}
	if strings.ContainsAny(out, "\n\r") {
		t.Fatalf("newline survived: %q", out)
	}
}

func TestApprovalPromptNamesTool(t *testing.T) {
	p := approvalPrompt(model.FunctionCall{Name: "run_command", Args: map[string]any{"command": "ls -la"}})
	if !strings.HasPrefix(p, "run_command") {
		t.Fatalf("prompt does not name the tool: %q", p)
	}
}

func TestDestructiveCallFlags(t *testing.T) {
	if !destructiveCall(model.FunctionCall{Name: "run_command", Args: map[string]any{"command": "rm -rf foo"}}) {
		t.Fatal("rm -rf not flagged destructive")
	}
	if destructiveCall(model.FunctionCall{Name: "run_command", Args: map[string]any{"command": "ls"}}) {
		t.Fatal("ls flagged destructive")
	}
}
