package runtime

import (
	"testing"

	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/policy"
)

// Plan mode does not get the Gemini built-in web tools; the other modes do.
func TestAllowsExternalTools(t *testing.T) {
	if ModePlan.AllowsExternalTools() {
		t.Error("plan mode (read-only) must not declare the built-in web tools")
	}
	for _, m := range []PermissionMode{ModeAuto, ModeAcceptEdits, ModeAsk} {
		if !m.AllowsExternalTools() {
			t.Errorf("%s should allow the built-in web tools", m)
		}
	}
}

// Dynamic MCP tools, mcp_invoke, and write-capable delegate workers must fail
// closed (denied in plan, approval required in ask), and mcp_invoke must honour
// explicit policy Deny rules targeting the inner server__tool name.
func TestGateMCPAndDelegateFailClosed(t *testing.T) {
	for _, tool := range []string{"github__create_issue", "mcp_invoke", "unknown_mutating_tool"} {
		if got := Gate(ModePlan, tool); got != Deny {
			t.Errorf("Gate(plan, %q) = %v, want Deny", tool, got)
		}
		if got := Gate(ModeAsk, tool); got != NeedsApproval {
			t.Errorf("Gate(ask, %q) = %v, want NeedsApproval", tool, got)
		}
		if got := Gate(ModeAuto, tool); got != Allow {
			t.Errorf("Gate(auto, %q) = %v, want Allow", tool, got)
		}
	}
	// Read-only delegate kinds (explore, review) stay allowed in plan/ask; worker is gated as edit.
	if got := GateCall(ModePlan, policy.Policy{}, model.FunctionCall{Name: "delegate", Args: map[string]any{"kind": "explore"}}); got != Allow {
		t.Errorf("delegate explore in plan = %v, want Allow", got)
	}
	if got := GateCall(ModePlan, policy.Policy{}, model.FunctionCall{Name: "delegate", Args: map[string]any{"kind": "worker"}}); got != Deny {
		t.Errorf("delegate worker in plan = %v, want Deny", got)
	}
	if got := GateCall(ModeAsk, policy.Policy{}, model.FunctionCall{Name: "delegate", Args: map[string]any{"kind": "worker"}}); got != NeedsApproval {
		t.Errorf("delegate worker in ask = %v, want NeedsApproval", got)
	}
	// mcp_invoke must enforce policy Deny targeting the inner MCP tool name even in auto mode.
	pol := policy.Policy{Rules: []policy.Rule{{Effect: policy.Deny, Tool: "github__delete_repo"}}}
	call := model.FunctionCall{Name: "mcp_invoke", Args: map[string]any{"name": "github__delete_repo"}}
	if got := GateCall(ModeAuto, pol, call); got != Deny {
		t.Errorf("mcp_invoke bypassed policy Deny on inner target: got %v, want Deny", got)
	}
}

func TestCrossesSandboxGitGlobalFlags(t *testing.T) {
	for _, cmd := range []string{
		"git -C /tmp/repo push origin main",
		"git -c http.extraheader=x fetch origin",
		"git --git-dir=/tmp/.git pull",
	} {
		if !CrossesSandbox(cmd) {
			t.Errorf("CrossesSandbox(%q) = false, want true", cmd)
		}
	}
	if CrossesSandbox("git -C . status") {
		t.Error("git -C . status should not count as crossing the sandbox")
	}
}
