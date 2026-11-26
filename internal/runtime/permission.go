package runtime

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
	case "edit", "write_to_file":
		return classEdit
	case "run_command", "command_status":
		return classCommand
	default:
		// Reads (view_file, grep_search, …), the agent's own update_plan/update_topic,
		// and dynamically-named MCP tools and delegate have no direct workspace write;
		// agy tool names are translated to these canonical names before gating
		// (AUTH-2), so a write never reaches here as an unrecognised name.
		return classRead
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
