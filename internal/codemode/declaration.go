// Package codemode implements Gravity's opt-in sandboxed batch tool scripting
// runtime (PRD v2 EXT-14a). Scripts execute strictly inside the host OS sandbox
// (macOS Seatbelt / Linux bubblewrap) with stripped ambient credentials, a hard
// timeout + process-group SIGKILL, and a per-run 0600 Unix domain socket RPC
// bridge that enforces full policy (POL-1..7), workspace/symlink boundaries
// (WS-5..6), secret redaction (SEC-2), and 32 KB output caps (TOOL-4) on every
// nested tool call.
package codemode

import "github.com/fledgeling-co/gravity/internal/tools"

// ToolName is the canonical model-facing tool name for Sandboxed Code Mode.
const ToolName = "code_mode_exec"

// Declaration returns the Gemini function declaration for `code_mode_exec`
// (EXT-14a). Callers MUST only expose this declaration when `codemode.enabled`
// is explicitly true in user configuration.
func Declaration() tools.FunctionDeclaration {
	return tools.FunctionDeclaration{
		Name:        ToolName,
		Description: "Run a bounded sandboxed batch tool pipeline or shell script with policy-gated workspace tool RPC",
		Parameters: tools.Schema{
			Type: "object",
			Properties: map[string]tools.Schema{
				"mode": {
					Type:        "string",
					Description: "execution mode: 'pipeline' (structured tool steps) or 'shell' (sandboxed sh script with RPC socket)",
				},
				"steps": {
					Type:        "array",
					Description: "ordered tool steps to execute in pipeline mode (each step runs through Gravity's policy-gated tool RPC)",
					Items: &tools.Schema{
						Type: "object",
						Properties: map[string]tools.Schema{
							"id": {
								Type:        "string",
								Description: "optional step identifier for referencing output via {{id.output}} in later steps",
							},
							"tool": {
								Type:        "string",
								Description: "tool name (view_file, view_file_outline, grep_search, find_by_name, list_dir, edit, write_to_file, run_command)",
							},
							"args": {
								Type:        "object",
								Description: "tool argument object matching the target tool's schema",
							},
							"continue_on_error": {
								Type:        "boolean",
								Description: "if true, record step errors and continue executing subsequent steps",
							},
						},
						Required: []string{"tool"},
					},
				},
				"script": {
					Type:        "string",
					Description: "shell script to run inside the OS sandbox in shell mode; GRAVITY_CODEMODE_SOCK and GRAVITY_CODEMODE_TOKEN expose the local 0600 RPC socket",
				},
				"timeout_seconds": {
					Type:        "number",
					Description: "optional execution timeout in seconds (clamped to the runner's hard ceiling)",
				},
			},
		},
	}
}
