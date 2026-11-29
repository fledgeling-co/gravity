package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/fledgeling-co/gravity/internal/agents"
	"github.com/fledgeling-co/gravity/internal/ext"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/prompt"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/tools"
)

// makeDelegate wires AGENT-1/2/4 delegation: the delegate tool runs a subagent as
// a goroutine (agents.Runner, no process), with its kind's tool subset enforced by
// the subagent's executor (AGENT-2), its own loop over the same transport, a
// bounded budget (AGENT-3), the parent's lifecycle hooks (so a pre_tool gate is
// not bypassed), and a permission mode never looser than the parent's. A worker
// writes only inside its own git worktree and returns a diff for the parent to
// review (AGENT-4) — it never writes the parent's tree directly.
func makeDelegate(transport model.Transport, cwd, modelID string, parentMode runtime.PermissionMode, parentHooks *ext.Hooks, limiter *model.Limiter) func(ctx context.Context, kind, prompt string) (string, error) {
	runner := agents.NewRunner()
	return func(ctx context.Context, kindStr, promptText string) (string, error) {
		kind := agents.Kind(kindStr)
		if !kind.Valid() {
			return "", fmt.Errorf("unknown subagent kind %q (use explore, review or worker)", kindStr)
		}
		// A worker writes, so it requires a parent that itself may write; it is never
		// an escalation. explore/review are read-only whatever the parent mode is.
		if agents.CanWrite(kind) && parentMode != runtime.ModeAuto && parentMode != runtime.ModeAcceptEdits {
			return "", fmt.Errorf("a worker subagent needs the run in auto or accept-edits mode (this run is %s); use explore or review", parentMode)
		}
		results, err := runner.Spawn(ctx, []agents.Task{{
			Kind:   kind,
			Limits: agents.Limits{MaxWall: 5 * time.Minute},
			Run: func(cctx context.Context, toolNames []string, lim agents.Limits) (agents.Result, error) {
				runDir := cwd
				var wt *agents.Worktree
				if agents.CanWrite(kind) {
					// AGENT-4: a worker writes in its own worktree, not the parent tree.
					dir, err := os.MkdirTemp("", "gravity-worker-")
					if err != nil {
						return agents.Result{}, err
					}
					w, err := agents.NewWorktree(cctx, cwd, filepath.Join(dir, "wt"), "gravity-sub-"+newUUID()[:8])
					if err != nil {
						os.RemoveAll(dir)
						return agents.Result{}, fmt.Errorf("a worker needs an isolated git worktree: %w", err)
					}
					wt = w
					runDir = w.Path
					defer func() { _ = w.Remove(context.Background()); os.RemoveAll(dir) }()
				}
				// A subagent runs under the run's budgets — tightened to the active
				// account's AUTH-14 spend ceiling — with at most 30 turns (LOOP-4).
				budget := applyAccountCeiling(runBudgetIn(cwd), loadAccounts())
				if budget.MaxTurns == 0 || budget.MaxTurns > 30 {
					budget.MaxTurns = 30
				}
				sub, err := runtime.AssembleLoop(runDir, transport, prompt.Assemble(true), modelID, budget)
				if err != nil {
					return agents.Result{}, err
				}
				allow := map[string]bool{}
				for _, n := range toolNames {
					allow[n] = true
				}
				// The run's tool surface narrows the kind's tools further (TOOL-7): the
				// subagent shares the parent's transport, so it is offered the same set,
				// and --disallowed-tools binds it exactly as it binds the parent (CLI-9).
				surface := runSurface(nil, modelID)
				if narrow := surface.AllowedTools(); narrow != nil {
					for n := range allow {
						if !narrow[n] {
							delete(allow, n)
						}
					}
				}
				deny := surface.DisallowedTools()
				for n := range deny {
					delete(allow, n)
				}
				sub.Exec.AllowedTools = allow
				sub.Exec.DisallowedTools = deny
				sub.Price = modelPrice(modelID)
				sub.PromptHash = prompt.Hash(true)
				applySandboxIn(sub.Exec, cwd) // the parent's boundary (SBX-5)
				// Subagents share the one redaction path; a worker's own worktree is
				// scanned (and rescanned after every write) so a secret it creates
				// there is redacted too (WS-6).
				red := redactorFor(cwd)
				rescanSecrets(runDir, red)
				sub.Exec.Redactor = red
				sub.Exec.Rescan = func() { rescanSecrets(runDir, red) }
				pol, perr := loadPolicy(cwd) // and the same policy (POL-1), fail closed
				if perr != nil {
					return agents.Result{}, perr
				}
				sub.Policy = pol
				sub.Exec.Network = networkFor(sub.Policy)
				sub.Hooks = parentHooks // the parent's gates apply to the subagent too
				sub.Limiter = limiter   // share the MODEL-13 cap across the run tree
				// The subagent's mode is never looser than the parent's: read-only
				// kinds run in plan; a worker's writes are confined to its worktree.
				if agents.CanWrite(kind) {
					sub.Mode = runtime.ModeAcceptEdits
				} else {
					sub.Mode = runtime.ModePlan
				}
				res, runErr := sub.Run(cctx, promptText)
				out := res.Text
				if wt != nil {
					if diff, derr := wt.Diff(cctx); derr == nil && diff != "" {
						out += "\n\n<worker_diff review_before_applying=\"true\">\n" + diff + "\n</worker_diff>"
					}
				}
				return agents.Result{Output: out}, runErr
			},
		}})
		if err != nil {
			return "", err
		}
		if len(results) == 0 {
			return "", fmt.Errorf("subagent produced no result")
		}
		if results[0].Err != nil {
			return "", results[0].Err
		}
		return results[0].Output, nil
	}
}

// delegateDeclaration is the delegate tool as declared to the model when
// delegation is enabled (agents.enabled). It is off by default (GatingOff).
func delegateDeclaration() tools.FunctionDeclaration {
	return tools.FunctionDeclaration{
		Name:        "delegate",
		Description: "Start a subagent to handle an independent, read-heavy piece of work and return its result. Use for surveying a large codebase or parallel investigations; do not delegate work of a few tool calls, and never to check your own work. A worker returns a diff for you to review, not applied changes.",
		Parameters: tools.Schema{Type: "object", Properties: map[string]tools.Schema{
			"kind":   {Type: "string", Description: "explore (read/search only), review (read + the diff), or worker (writes in its own worktree, returns a diff)"},
			"prompt": {Type: "string", Description: "the self-contained task for the subagent"},
		}, Required: []string{"kind", "prompt"}},
	}
}

// delegationEnabled resolves the agents.enabled setting (default false, AGENT-5).
func delegationEnabled() bool {
	v, err := configResolver().Get("agents.enabled")
	return err == nil && v == "true"
}
