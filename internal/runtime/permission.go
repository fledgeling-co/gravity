package runtime

import (
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/policy"
)

// Permission gating (PRD §12.2, POL-*). Every tool call is classified against the
// active permission mode before it runs, so a prompt-injected file the model reads
// cannot drive an edit or a shell command the mode does not allow. Read-only
// tools always run; edits and commands are allowed, sent for approval, or denied
// by mode. In a headless run there is no one to approve, so a call that needs
// approval ends the run as needs_approval with the exact action (§7.2), rather
// than executing.

// PermissionMode is the run's permission mode, loosest to strictest (§12.2).
type PermissionMode string

const (
	ModeAuto        PermissionMode = "auto"         // run edits and commands (still sandboxed)
	ModeAcceptEdits PermissionMode = "accept-edits" // run edits; ask before commands
	ModeAsk         PermissionMode = "ask"          // ask before any edit or command
	ModePlan        PermissionMode = "plan"         // read only; no edits or commands
)

// ValidMode reports whether m is a known mode.
func ValidMode(m PermissionMode) bool {
	switch m {
	case ModeAuto, ModeAcceptEdits, ModeAsk, ModePlan:
		return true
	}
	return false
}

// AllowsExternalTools reports whether the mode may declare the Gemini built-in
// web tools (google_search, url_context). Those execute server-side at Google,
// outside Gravity's permission gate and network sandbox, so plan mode — which is
// read-only and runs no edits or commands — does not get them: a plan-only run
// should make no outbound call the sandbox cannot see. The other modes may, since
// the user has accepted that a run acts (TOOL-3). This does not remove the
// injection-exfiltration residual of url_context; the tools.web_search setting
// turns it off entirely.
func (m PermissionMode) AllowsExternalTools() bool {
	return m != ModePlan
}

// Verdict is the gate's decision for one tool call.
type Verdict int

const (
	Allow         Verdict = iota // run it
	NeedsApproval                // run only with explicit approval
	Deny                         // never in this mode
)

// toolClass groups the tools by what they can affect.
type toolClass int

const (
	classRead    toolClass = iota // reads the workspace or reports state; no side effects
	classEdit                     // writes a workspace file
	classCommand                  // runs a shell command
)

func classify(tool string) toolClass {
	switch tool {
	case "view_file", "view_file_outline", "view_code_item",
		"grep_search", "find_by_name", "list_dir", "list_dir_recursive",
		"tool_search", "update_plan", "update_topic",
		"lsp_query", "recall_memory":
		// Strict allowlist of read-only built-in tools and local plan/topic state.
		return classRead
	case "edit", "write_to_file", "save_memory":
		return classEdit
	default:
		// Fail closed: shell commands, credit-spending Gemini API tools (GAPI-2),
		// mcp_invoke, dynamic MCP tools (server__tool), delegate, and any unknown
		// tool name require command-level authorization rather than passing as read.
		return classCommand
	}
}

// Gate decides whether a tool call may run under mode (§12.2). An unset mode is
// treated as ask, the safe default (config permission.mode).
func Gate(mode PermissionMode, tool string) Verdict {
	if !ValidMode(mode) {
		mode = ModeAsk
	}
	switch classify(tool) {
	case classRead:
		return Allow
	case classEdit:
		switch mode {
		case ModeAuto, ModeAcceptEdits:
			return Allow
		case ModePlan:
			return Deny
		default:
			return NeedsApproval
		}
	case classCommand:
		switch mode {
		case ModeAuto:
			return Allow
		case ModePlan:
			return Deny
		default:
			return NeedsApproval
		}
	}
	return NeedsApproval
}

// GateCall is the full gate for one call: the permission-mode gate (§12.2) plus
// policy (POL). An explicit policy Deny wins over everything (POL-1/2); an
// explicit Allow lifts an approval the mode would otherwise require; and a
// deterministically destructive run_command needs approval in every mode, even
// auto (POL-4), so a recursive delete or a force-push never runs unseen. The loop
// and the agy-drive tool server both call this, so a call is gated identically
// whichever path runs it — there is one gate, not two.
func GateCall(mode PermissionMode, pol policy.Policy, c model.FunctionCall) Verdict {
	if !ValidMode(mode) {
		mode = ModeAsk
	}
	base := Gate(mode, c.Name)
	// Read-only delegate subagents (explore, review) never write and stay
	// permitted in plan/ask; worker subagents require write permission.
	if c.Name == "delegate" {
		switch argString(c.Args, "kind") {
		case "explore", "review":
			base = Allow
		case "worker":
			base = Gate(mode, "edit")
		}
	}
	cmd, _ := c.Args["command"].(string)
	path := argString(c.Args, "path")
	act := policy.Action{Tool: c.Name, Command: cmd, Path: path}
	if c.Name == "run_command" && cmd != "" {
		// POL-7: evaluate compound shell ASTs across &&, ||, ;, |, subshells,
		// substitutions, sh -c/eval, and benign workspace-contained `cd` prefixes.
		switch policy.Mode(mode).PermitCommand(pol, act) {
		case policy.Deny:
			return Deny
		case policy.Allow:
			return Allow
		default:
			return NeedsApproval
		}
	}
	if c.Name == "code_mode_exec" {
		script, _ := c.Args["script"].(string)
		if dec, ok := pol.Evaluate(policy.Action{Tool: c.Name, Command: script}); ok {
			if base = narrowByPolicy(base, dec); base == Deny {
				return Deny
			}
		}
		if script != "" {
			switch policy.Mode(mode).PermitCommand(pol, policy.Action{Tool: "run_command", Command: script}) {
			case policy.Deny:
				return Deny
			case policy.Ask:
				return NeedsApproval
			}
		}
		// Inspect pipeline steps too so a destructive or denied nested tool
		// cannot slip past outer gating (POL-4/POL-7).
		if rawSteps, ok := c.Args["steps"]; ok {
			var stepMaps []map[string]any
			switch s := rawSteps.(type) {
			case []any:
				for _, item := range s {
					if m, ok := item.(map[string]any); ok {
						stepMaps = append(stepMaps, m)
					}
				}
			case []map[string]any:
				stepMaps = s
			}
			for _, sm := range stepMaps {
				toolName, _ := sm["tool"].(string)
				stepArgs, _ := sm["args"].(map[string]any)
				if toolName == "" {
					continue
				}
				v := GateCall(mode, pol, model.FunctionCall{Name: toolName, Args: stepArgs})
				if v == Deny {
					return Deny
				}
				if v == NeedsApproval && base == Allow {
					base = NeedsApproval
				}
			}
		}
		return base
	}
	if dec, ok := pol.Evaluate(act); ok {
		if base = narrowByPolicy(base, dec); base == Deny {
			return Deny
		}
	}
	// Deferred MCP dispatch (EXT-3): evaluate policy against the target MCP tool
	// and its own command/path arguments too, so a deny or ask rule for
	// "server__tool" (tool-, command- or path-scoped) cannot be bypassed via
	// mcp_invoke.
	if c.Name == "mcp_invoke" {
		if target := argString(c.Args, "name"); target != "" {
			inner, _ := c.Args["arguments"].(map[string]any)
			targetAct := policy.Action{Tool: target, Command: argString(inner, "command"), Path: argString(inner, "path")}
			if dec, ok := pol.Evaluate(targetAct); ok {
				if base = narrowByPolicy(base, dec); base == Deny {
					return Deny
				}
			}
		}
	}
	return base
}

// narrowByPolicy applies a matched policy decision to the mode verdict (POL-1):
// Deny always wins, Ask narrows an Allow to NeedsApproval (an explicit ask rule
// is honoured in every mode, and fails closed in headless runs), and Allow lifts
// an approval the mode would otherwise require.
func narrowByPolicy(base Verdict, dec policy.Decision) Verdict {
	switch dec {
	case policy.Deny:
		return Deny
	case policy.Ask:
		if base == Allow {
			return NeedsApproval
		}
	case policy.Allow:
		if base == NeedsApproval {
			return Allow
		}
	}
	return base
}
