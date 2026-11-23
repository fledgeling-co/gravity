package agents

import (
	"context"
	"fmt"
	"sync"
)

// Task is one subagent to run (AGENT-1). Run does the subagent's work; the runner
// gives it its own context (cancelled on the kind's wall-clock budget), and the
// task is told its allowed tool subset and budget so it can enforce them.
type Task struct {
	Kind   Kind
	Limits Limits
	Run    func(ctx context.Context, tools []string, limits Limits) (Result, error)
}

// Result is what a subagent returns to the parent.
type Result struct {
	Kind   Kind
	Output string
	Tokens int
	Err    error
}

// Runner spawns subagents as goroutines in the Gravity process — no extra process
// (AGENT-1). It caps concurrency (AGENT-3) and refuses to spawn past the depth
// limit, so a subagent cannot spawn its own subagents.
type Runner struct {
	depth int
	sem   chan struct{}
}

// NewRunner builds a top-level runner.
func NewRunner() *Runner {
	return &Runner{depth: 0, sem: make(chan struct{}, MaxConcurrency)}
}

// child returns a runner one level deeper, sharing the concurrency semaphore so
// the cap is global across the tree.
func (r *Runner) child() *Runner {
	return &Runner{depth: r.depth + 1, sem: r.sem}
}

// Depth is the runner's current nesting depth (0 at the top).
func (r *Runner) Depth() int { return r.depth }

// Spawn runs tasks concurrently as goroutines, each with its own derived context
// and tool subset, and returns their results in task order (AGENT-1, AGENT-3). It
// refuses when the runner is already at MaxDepth, because subagents may not spawn
// subagents. Concurrency is bounded by the shared semaphore; a task waits for a
// slot rather than being dropped.
func (r *Runner) Spawn(ctx context.Context, tasks []Task) ([]Result, error) {
	if r.depth >= MaxDepth {
		return nil, fmt.Errorf("a subagent at depth %d may not spawn subagents (max depth %d)", r.depth, MaxDepth)
	}
	for i, t := range tasks {
		if !t.Kind.Valid() {
			return nil, fmt.Errorf("task %d has unknown subagent kind %q", i, t.Kind)
		}
	}

	results := make([]Result, len(tasks))
	var wg sync.WaitGroup
	for i, t := range tasks {
		wg.Add(1)
		go func(i int, t Task) {
			defer wg.Done()
			select {
			case r.sem <- struct{}{}:
				defer func() { <-r.sem }()
			case <-ctx.Done():
				results[i] = Result{Kind: t.Kind, Err: ctx.Err()}
				return
			}

			cctx := ctx
			var cancel context.CancelFunc
			if t.Limits.MaxWall > 0 {
				cctx, cancel = context.WithTimeout(ctx, t.Limits.MaxWall)
				defer cancel()
			}
			res, err := t.Run(cctx, ToolSubset(t.Kind), t.Limits)
			res.Kind = t.Kind
			if err != nil {
				res.Err = err
			}
			results[i] = res
		}(i, t)
	}
	wg.Wait()
	return results, nil
}
