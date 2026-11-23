package ext

import (
	"bytes"
	"context"
	"os/exec"
	"strings"
)

// Running a hook (EXT-9). A hook is an executable Gravity runs with the HookInput
// JSON on stdin and a bounded timeout; its exit code and stdout become a
// HookDecision. A hook that overruns is killed and treated as a non-blocking
// error, never a deadlock. Stdout is the caller's to wrap untrusted (SEC-3).

// RunHook runs one hook executable for input and returns its decision. A missing
// executable or a timeout is non-blocking (allow), so a broken hook never wedges
// a run; only a clean non-zero exit blocks the action.
func RunHook(ctx context.Context, command string, input HookInput) HookDecision {
	payload, err := input.Encode()
	if err != nil {
		return HookDecision{}
	}
	cctx, cancel := context.WithTimeout(ctx, HookTimeout)
	defer cancel()
	// A hook is an executable (EXT-9): run it directly, not via a shell, so a
	// missing hook fails to start (non-blocking) rather than returning the shell's
	// 127 (which would read as a deliberate block). Fields after the first are
	// passed as arguments.
	fields := strings.Fields(command)
	if len(fields) == 0 {
		return HookDecision{}
	}
	cmd := exec.CommandContext(cctx, fields[0], fields[1:]...)
	cmd.Stdin = bytes.NewReader(payload)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err = cmd.Run()
	if cctx.Err() == context.DeadlineExceeded {
		return HookDecision{Blocked: false, Output: "hook timed out after " + HookTimeout.String()}
	}
	exit := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			exit = ee.ExitCode()
		} else {
			// could not start the hook at all — non-blocking
			return HookDecision{Blocked: false, Output: "hook not run: " + err.Error()}
		}
	}
	return Decide(exit, out.String())
}

// Hooks maps each lifecycle event to the commands registered for it (EXT-9). An
// event with no commands is a no-op, so hooks are entirely opt-in.
type Hooks struct {
	byEvent map[HookEvent][]string
}

// NewHooks builds an empty hook set.
func NewHooks() *Hooks { return &Hooks{byEvent: map[HookEvent][]string{}} }

// Register adds a command for an event.
func (h *Hooks) Register(e HookEvent, command string) {
	if h.byEvent == nil {
		h.byEvent = map[HookEvent][]string{}
	}
	h.byEvent[e] = append(h.byEvent[e], command)
}

// Run executes every hook for an event in order and returns the first blocking
// decision, or the combined allow output. No hooks → allow (EXT-9).
func (h *Hooks) Run(ctx context.Context, e HookEvent, input HookInput) HookDecision {
	var combined bytes.Buffer
	for _, cmd := range h.byEvent[e] {
		d := RunHook(ctx, cmd, input)
		if d.Blocked {
			return d
		}
		if d.Output != "" {
			combined.WriteString(d.Output)
		}
	}
	return HookDecision{Blocked: false, Output: combined.String()}
}

// Any reports whether any hook is registered (so the loop can skip the work when none are).
func (h *Hooks) Any() bool {
	for _, cmds := range h.byEvent {
		if len(cmds) > 0 {
			return true
		}
	}
	return false
}
