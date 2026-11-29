package agydrive

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/fledgeling-co/gravity/internal/ext"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/policy"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/tools"
)

// GatedHost serves gravity's tools to a driven agy and is the security boundary
// of MODEL-9: a tool call that reaches it is gated exactly as the loop gates its
// own calls — the same runtime.GateCall (permission mode + policy Deny/Allow +
// the POL-4 destructive-command check) and the same pre/post_tool hooks — before
// Executor.Execute, which still sandboxes commands and redacts output underneath.
// agy's --dangerously-skip-permissions auto-approval therefore cannot drive an
// edit, a command, a policy-denied action or a destructive delete the mode or
// policy forbids. It implements toolserver.Host.
//
// Driving is autonomous, so a NeedsApproval verdict (from the mode, a policy rule,
// or POL-4) is refused as an error result the model sees, exactly as a headless
// run refuses rather than blocking. Build it with NewGatedHost so the executor's
// own allowlist is pinned to the offered surface as a second layer.
type GatedHost struct {
	Exec    *runtime.Executor
	Mode    runtime.PermissionMode
	Policy  policy.Policy
	Hooks   *ext.Hooks
	Surface runtime.ToolSurface
	// Approve, when non-nil (interactive TUI driving agy), asks the user before
	// running a tool call that needs approval (TUI-10, POL-4/6). When nil
	// (headless driving), NeedsApproval is refused immediately.
	Approve func(ctx context.Context, call model.FunctionCall) bool
	// Reviewer, when non-nil, evaluates auto-mode shell commands that cross or
	// lack a full OS sandbox (POL-3/5), matching Loop.Reviewer.
	Reviewer  func(ctx context.Context, call model.FunctionCall) (policy.Review, error)
	ReviewAll bool

	declared map[string]bool
}

// NewGatedHost builds a host and pins the executor's allowlist to the offered
// surface, so even a bug that let an undeclared name reach Execute is refused
// there too (defense in depth).
func NewGatedHost(exec *runtime.Executor, mode runtime.PermissionMode, pol policy.Policy, hooks *ext.Hooks, surface runtime.ToolSurface) *GatedHost {
	h := &GatedHost{Exec: exec, Mode: mode, Policy: pol, Hooks: hooks, Surface: surface, declared: map[string]bool{}}
	for _, d := range surface.Declarations() {
		h.declared[d.Name] = true
	}
	allow := map[string]bool{}
	for name := range h.declared {
		allow[name] = true
	}
	exec.AllowedTools = allow
	return h
}

// Tools is the declarations agy is offered — gravity's own, from the surface.
func (h *GatedHost) Tools() []tools.FunctionDeclaration { return h.Surface.Declarations() }

// Call gates then runs one tool. A refusal is returned as an error result
// (isError true), not a transport error, so agy's model sees why and can adapt.
func (h *GatedHost) Call(ctx context.Context, name string, args map[string]any) (string, bool) {
	// Only a tool actually offered may run: refuse a name that is not in the
	// declared surface, so agy cannot reach a tool gravity did not advertise.
	if !h.isDeclared(name) {
		return fmt.Sprintf("refused: %q is not an offered tool", name), true
	}
	call := model.FunctionCall{Name: name, Args: args}
	verdict := runtime.GateCall(h.Mode, h.Policy, call)
	reviewReason := ""
	if verdict == runtime.Allow && h.Mode == runtime.ModeAuto && name == "run_command" && h.Reviewer != nil {
		cmd, _ := args["command"].(string)
		explicitAllow := false
		if dec, ok := h.Policy.Evaluate(policy.Action{Tool: name, Command: cmd}); ok && dec == policy.Allow {
			explicitAllow = true
		}
		if !explicitAllow && runtime.ShouldReviewAutoCommand(h.Exec, h.ReviewAll, cmd) {
			rev, rerr := h.Reviewer(ctx, call)
			dec := policy.FailClosed()
			if rerr == nil {
				dec = rev.Decide()
				reviewReason = rev.Reasoning
			} else {
				reviewReason = "auto-mode reviewer unavailable: " + rerr.Error()
			}
			switch dec {
			case policy.Deny:
				verdict = runtime.Deny
			case policy.Ask:
				verdict = runtime.NeedsApproval
			}
		}
	}
	switch verdict {
	case runtime.Deny:
		if reviewReason != "" {
			return fmt.Sprintf("refused by auto-mode reviewer (POL-3): %s", reviewReason), true
		}
		return fmt.Sprintf("refused: %q is not permitted in %s mode or by policy", name, h.Mode), true
	case runtime.NeedsApproval:
		if h.Approve == nil || !h.Approve(ctx, call) {
			if reviewReason != "" {
				return fmt.Sprintf("refused: %q needs approval (POL-3 reviewer: %s)", name, reviewReason), true
			}
			return fmt.Sprintf("refused: %q needs approval (mode, policy, or a destructive command), unavailable while driving agy autonomously; run with permission mode auto and an allowing policy to permit it", name), true
		}
	}
	// pre_tool hook (EXT-9): a blocking hook skips the call and tells the model why.
	// Respect SBX-5: when CommandRefusal is set (no OS sandbox available), refuse
	// rather than spawning unsandboxed hook processes.
	if h.Hooks != nil && h.Hooks.Any() {
		if h.Exec != nil && h.Exec.CommandRefusal != nil {
			return fmt.Sprintf("refused: pre_tool hook cannot run: %v", h.Exec.CommandRefusal), true
		}
		argsJSON, _ := json.Marshal(args)
		d := h.Hooks.Run(ctx, ext.PreTool, ext.HookInput{Event: ext.PreTool, Tool: name, Args: argsJSON})
		if d.Blocked {
			return "blocked by a pre_tool hook: " + h.scrubHookOutput(d.Output), true
		}
	}
	r := h.Exec.Execute(ctx, call)
	// post_tool hook (EXT-9): observe the result; a block is surfaced to the model.
	if h.Hooks != nil && h.Hooks.Any() {
		if h.Exec != nil && h.Exec.CommandRefusal != nil {
			return fmt.Sprintf("refused: post_tool hook cannot run: %v", h.Exec.CommandRefusal), true
		}
		if d := h.Hooks.Run(ctx, ext.PostTool, ext.HookInput{Event: ext.PostTool, Tool: name}); d.Blocked {
			return "flagged by a post_tool hook: " + h.scrubHookOutput(d.Output), true
		}
	}
	return r.Output, r.IsError
}

// scrubHookOutput applies SEC-2 secret redaction and TOOL-4 output capping
// before hook diagnostics are returned to the driven model.
func (h *GatedHost) scrubHookOutput(out string) string {
	if h.Exec != nil && h.Exec.Redactor != nil {
		out = h.Exec.Redactor.Redact(out)
	} else {
		out = redact.Redact(out)
	}
	return tools.CapOutput(out, tools.DefaultOutputCap).Shown
}

// isDeclared reports whether name is an offered tool. When the host was built with
// a struct literal rather than NewGatedHost, the set is computed on first use.
func (h *GatedHost) isDeclared(name string) bool {
	if h.declared == nil {
		h.declared = map[string]bool{}
		for _, d := range h.Surface.Declarations() {
			h.declared[d.Name] = true
		}
	}
	return h.declared[name]
}
