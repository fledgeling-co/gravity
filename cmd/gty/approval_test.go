package main

import (
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/model"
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

func TestNarrowRuleIsExact(t *testing.T) {
	r, label, ok := narrowRule(model.FunctionCall{Name: "run_command", Args: map[string]any{"command": "git push origin main"}})
	if !ok || r.CommandPrefix != "git push origin main" {
		t.Fatalf("rule = %+v ok=%v, want the exact command (not a two-token prefix like 'git push')", r, ok)
	}
	if !strings.Contains(label, "git push origin main") {
		t.Fatalf("label %q does not name the exact command", label)
	}
	if _, _, ok := narrowRule(model.FunctionCall{Name: "mcp_invoke", Args: map[string]any{"name": "x"}}); ok {
		t.Fatal("an MCP call got an allow rule; only commands and edits may")
	}
	r, _, ok = narrowRule(model.FunctionCall{Name: "edit", Args: map[string]any{"path": "routes/auth.ts"}})
	if !ok || r.Tool != "edit" || r.PathPrefix != "routes/auth.ts" {
		t.Fatalf("edit rule = %+v, want the edit tool on the exact path", r)
	}
}
