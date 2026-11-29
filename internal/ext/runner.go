package ext

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strings"

	"github.com/fledgeling-co/gravity/internal/sandbox"
)

// Running a hook (EXT-9). A hook is an executable Gravity runs with the HookInput
// JSON on stdin and a bounded timeout; its exit code and stdout become a
// HookDecision.
//
// Fail mode: by default a hook that times out or cannot start is non-blocking —
// the EXT-9 rule that a broken or slow hook never wedges or deadlocks a run, and
// the right default for the common advisory hook. A hook registered as REQUIRED
// (a security gate) instead fails CLOSED: a timeout or start failure blocks the
// action, so a gate a user relies on cannot be silently removed by deleting its
// file. When sandbox enforcement is active (SBX-6), an unavailable, partial, or
// unconfigured sandbox ALWAYS fails closed without running the hook unwrapped.
// Either way the primary authorisation gate is the permission mode (§12.2),
// which fails closed independently of hooks.

// RunHook runs one hook executable for input. failClosed decides what a timeout
// or start failure means: true blocks the action, false allows it (EXT-9 default).
// A clean non-zero exit always blocks; a clean zero exit always allows.
func RunHook(ctx context.Context, command string, input HookInput, failClosed bool) HookDecision {
	return runHookSandboxed(ctx, splitHookCommand(command), input, failClosed, sandbox.Outcome{}, false, "", "")
}

// filteredHookEnv strips Gravity's own API keys from the inherited environment
// so plugin hooks can never read or exfiltrate them (matching filteredStdioEnv
// in internal/mcp/config.go).
func filteredHookEnv(baseEnv []string) []string {
	blocked := map[string]bool{
		"GEMINI_API_KEY":     true,
		"GOOGLE_API_KEY":     true,
		"AI_GATEWAY_API_KEY": true,
	}
	env := make([]string, 0, len(baseEnv))
	for _, kv := range baseEnv {
		if k, _, ok := strings.Cut(kv, "="); ok && blocked[k] {
			continue
		}
		env = append(env, kv)
	}
	return env
}

func runHookSandboxed(ctx context.Context, argv []string, input HookInput, failClosed bool, outcome sandbox.Outcome, enforce bool, workspace, home string) HookDecision {
	payload, err := input.Encode()
	if err != nil {
		return failDecision(failClosed, "hook input could not be encoded")
	}
	cctx, cancel := context.WithTimeout(ctx, HookTimeout)
	defer cancel()
	// A hook is an executable (EXT-9): run it directly, not via a shell, so a
	// missing hook fails to start rather than returning the shell's 127.
	if len(argv) == 0 {
		return failDecision(failClosed, "empty hook command")
	}
	runArgv := argv
	if enforce {
		if !outcome.MCPAllowed() {
			return HookDecision{Blocked: true, Output: "hook refused: no sandbox available (SBX-6)"}
		}
		if outcome.State == "" || strings.TrimSpace(workspace) == "" {
			return HookDecision{Blocked: true, Output: "hook refused: sandbox state or workspace is empty (SBX-6)"}
		}
		wrapped, inProcessLandlock, werr := sandbox.WrapCommand(outcome.State, workspace, home, sandbox.NetworkPolicy{}, argv)
		if werr != nil {
			return HookDecision{Blocked: true, Output: "hook sandbox error (SBX-6): " + werr.Error()}
		}
		if inProcessLandlock {
			return HookDecision{Blocked: true, Output: "hook refused: in-process Landlock sandbox (StatePartial) is not implemented on this build; refusing to run unwrapped (SBX-6)"}
		}
		runArgv = wrapped
	}
	cmd := exec.CommandContext(cctx, runArgv[0], runArgv[1:]...)
	cmd.Env = filteredHookEnv(os.Environ())
	cmd.Stdin = bytes.NewReader(payload)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err = cmd.Run()
	if cctx.Err() == context.DeadlineExceeded {
		return failDecision(failClosed, "hook timed out after "+HookTimeout.String())
	}
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return Decide(ee.ExitCode(), out.String()) // a clean non-zero exit blocks
		}
		return failDecision(failClosed, "hook not run: "+err.Error())
	}
	return Decide(0, out.String())
}

// failDecision is the result of a hook that could not run cleanly: blocked when
// the hook is required (fail closed), allowed otherwise (EXT-9 default).
func failDecision(failClosed bool, why string) HookDecision {
	return HookDecision{Blocked: failClosed, Output: why}
}

// hookEntry is one registered hook, its pre-tokenized argv, and its fail mode.
type hookEntry struct {
	command    string
	argv       []string
	failClosed bool
}

// Hooks maps each lifecycle event to the hooks registered for it (EXT-9). An
// event with no hooks is a no-op, so hooks are entirely opt-in.
type Hooks struct {
	byEvent        map[HookEvent][]hookEntry
	sandboxOutcome sandbox.Outcome
	sandboxEnforce bool
	workspace      string
	home           string
}

// SetSandboxOutcome configures fail-closed OS sandboxing for executed hook
// processes using the full sandbox.Outcome (SBX-6). When enforce is true,
// hooks refuse to run unwrapped whenever !outcome.MCPAllowed(), state is
// StatePartial (in-process Landlock unavailable), or workspace is empty.
func (h *Hooks) SetSandboxOutcome(outcome sandbox.Outcome, enforce bool, workspace, home string) {
	if h == nil {
		return
	}
	h.sandboxOutcome = outcome
	h.sandboxEnforce = enforce
	h.workspace = workspace
	h.home = home
}

// SetSandbox configures OS sandboxing for executed hook processes so a plugin
// hook cannot read ~/.ssh, write outside the workspace, or exfiltrate over the
// network (SBX-6). Because a bare sandbox.State cannot distinguish explicit
// --no-sandbox from an unavailable sandbox, StateNone/StatePartial/empty fail
// closed; callers with a full sandbox.Outcome should use SetSandboxOutcome.
func (h *Hooks) SetSandbox(state sandbox.State, workspace, home string) {
	if h == nil {
		return
	}
	allowed := state == sandbox.StateBwrap || state == sandbox.StateHostDeclared
	h.SetSandboxOutcome(sandbox.Outcome{State: state, CommandsAllowed: allowed}, true, workspace, home)
}

// NewHooks builds an empty hook set.
func NewHooks() *Hooks { return &Hooks{byEvent: map[HookEvent][]hookEntry{}} }

// Register adds an advisory hook (fail-open: a broken hook does not block).
func (h *Hooks) Register(e HookEvent, command string) {
	h.add(e, hookEntry{command: command, argv: splitHookCommand(command), failClosed: false})
}

// RegisterRequired adds a required hook (fail-closed: a timeout or start failure
// blocks the action). Use it for a security gate whose absence must not pass.
func (h *Hooks) RegisterRequired(e HookEvent, command string) {
	h.add(e, hookEntry{command: command, argv: splitHookCommand(command), failClosed: true})
}

func (h *Hooks) add(e HookEvent, entry hookEntry) {
	if h.byEvent == nil {
		h.byEvent = map[HookEvent][]hookEntry{}
	}
	h.byEvent[e] = append(h.byEvent[e], entry)
}

// Run executes every hook for an event in order and returns the first blocking
// decision, or the combined allow output. No hooks → allow (EXT-9).
func (h *Hooks) Run(ctx context.Context, e HookEvent, input HookInput) HookDecision {
	var combined bytes.Buffer
	for _, entry := range h.byEvent[e] {
		argv := entry.argv
		if len(argv) == 0 {
			argv = splitHookCommand(entry.command)
		}
		d := runHookSandboxed(ctx, argv, input, entry.failClosed, h.sandboxOutcome, h.sandboxEnforce, h.workspace, h.home)
		if d.Blocked {
			return d
		}
		if d.Output != "" {
			combined.WriteString(d.Output)
		}
	}
	return HookDecision{Blocked: false, Output: combined.String()}
}

// Any reports whether any hook is registered.
func (h *Hooks) Any() bool {
	if h == nil {
		return false
	}
	for _, entries := range h.byEvent {
		if len(entries) > 0 {
			return true
		}
	}
	return false
}

// Summary returns deterministic human-readable lines describing all registered
// lifecycle hooks for `/hooks` inspection (TUI-29).
func (h *Hooks) Summary() []string {
	if h == nil {
		return nil
	}
	order := []HookEvent{PreTool, PostTool, UserPrompt, Stop}
	var out []string
	for _, ev := range order {
		for _, entry := range h.byEvent[ev] {
			mode := "advisory"
			if entry.failClosed {
				mode = "required"
			}
			out = append(out, string(ev)+" ["+mode+"]  "+entry.command)
		}
	}
	return out
}
