package main

import (
	"context"
	"fmt"
	"time"

	"github.com/lprhodes/gravity/internal/agents"
	gloop "github.com/lprhodes/gravity/internal/loop"
	"github.com/lprhodes/gravity/internal/model"
	"github.com/lprhodes/gravity/internal/prompt"
	"github.com/lprhodes/gravity/internal/runtime"
	"github.com/lprhodes/gravity/internal/tools"
)

// makeDelegate wires AGENT-1 delegation: the delegate tool runs a subagent as a
// goroutine (agents.Runner, no extra process), with its kind's tool subset
// enforced by the subagent's executor (AGENT-2, so a read-only explore/review
// subagent cannot write), its own loop over the same transport, and a bounded
// budget (AGENT-3). The subagent's result text returns to the parent.
func makeDelegate(transport model.Transport, cwd, modelID string) func(ctx context.Context, kind, prompt string) (string, error) {
	runner := agents.NewRunner()
	return func(ctx context.Context, kindStr, promptText string) (string, error) {
		kind := agents.Kind(kindStr)
		if !kind.Valid() {
			return "", fmt.Errorf("unknown subagent kind %q (use explore, review or worker)", kindStr)
		}
		results, err := runner.Spawn(ctx, []agents.Task{{
			Kind:   kind,
			Limits: agents.Limits{MaxWall: 5 * time.Minute},
			Run: func(cctx context.Context, toolNames []string, lim agents.Limits) (agents.Result, error) {
				sub, err := runtime.AssembleLoop(cwd, transport, prompt.Assemble(true), modelID, gloop.Budget{MaxTurns: 30})
				if err != nil {
					return agents.Result{}, err
				}
				allow := map[string]bool{}
				for _, n := range toolNames {
					allow[n] = true
				}
				sub.Exec.AllowedTools = allow
				// A subagent acts without prompting; a worker's writes are isolated by
				// its kind's worktree (AGENT-4). Non-writers get read-only tools only.
				if agents.CanWrite(kind) {
					sub.Mode = runtime.ModeAcceptEdits
				} else {
					sub.Mode = runtime.ModePlan
				}
				res, runErr := sub.Run(cctx, promptText)
				return agents.Result{Output: res.Text}, runErr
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
// delegation is enabled (agents.enabled). It is off by default (GatingOff), so it
// is only added to the model's surface when the config turns it on.
func delegateDeclaration() tools.FunctionDeclaration {
	return tools.FunctionDeclaration{
		Name:        "delegate",
		Description: "Start a subagent to handle an independent, read-heavy piece of work and return its result. Use for surveying a large codebase or parallel investigations; do not delegate work of a few tool calls, and never to check your own work.",
		Parameters: tools.Schema{Type: "object", Properties: map[string]tools.Schema{
			"kind":   {Type: "string", Description: "explore (read/search only), review (read + the diff), or worker (writes in its own worktree)"},
			"prompt": {Type: "string", Description: "the self-contained task for the subagent"},
		}, Required: []string{"kind", "prompt"}},
	}
}

// delegationEnabled resolves the agents.enabled setting (default false, AGENT-5).
func delegationEnabled() bool {
	r := configResolver()
	v, err := r.Get("agents.enabled")
	return err == nil && v == "true"
}
