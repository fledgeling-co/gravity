package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/fledgeling-co/gravity/internal/account"
	"github.com/fledgeling-co/gravity/internal/agents"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/verify"
)

// attemptOutcome holds one independent attempt's exit code, output, and patch.
type attemptOutcome struct {
	index  int
	model  string
	code   int
	output string
	patch  string
}

// runMultiAttempts executes cfg.N independent headless attempts (VER-3) — each
// in its own hardened git worktree when cwd is a git repository — selects the
// winner with verify.Select, applies only the winning patch (if any), and
// reports pass@1 separately from the selected attempt.
func runMultiAttempts(ctx context.Context, cwd, promptText string, format runtime.OutputFormat, mode runtime.PermissionMode, backend string, review bool, cfg verify.Attempts, w io.Writer) int {
	execOne := func(attemptDir, modelID string) (int, string) {
		var buf bytes.Buffer
		// Bypass driven agy whenever --attempts-models specifies explicit models,
		// because driven agy cannot override its model per attempt (VER-3).
		if len(cfg.Models) == 0 && canDriveAgyIn(attemptDir, backend) {
			store, _ := account.Load(accountsPath())
			active, hasActive := account.Account{}, false
			if store != nil {
				active, hasActive = store.Active()
			}
			if choice := resolveBackend(active, hasActive, backend); choice.Blocked == "" && choice.Mode == account.Subscription {
				code := runDriveAgy(attemptDir, promptText, string(mode), format, review, &buf)
				return code, buf.String()
			}
		}
		l, mcpEnv, code := prepareLoop(attemptDir, modelID, mode, backend)
		if code != 0 {
			return code, buf.String()
		}
		defer mcpEnv.Close()
		code = runtime.RunHeadless(ctx, l, promptText, format, &buf)
		if review && code == outcome.ExitDone {
			fmt.Fprintln(&buf, runReview(l.Transport, attemptDir, modelID, promptText))
		}
		return code, buf.String()
	}
	return executeAttempts(ctx, cwd, cfg, execOne, w)
}

// executeAttempts runs cfg.N attempts via execOne (injected for tests), scores
// and selects with verify.Select / verify.Pass1, applies the winning git patch
// when running in a git repository, and prints the report to w.
func executeAttempts(ctx context.Context, cwd string, cfg verify.Attempts, execOne func(dir, modelID string) (int, string), w io.Writer) int {
	results := make([]verify.AttemptResult, 0, cfg.N)
	outcomes := make([]attemptOutcome, 0, cfg.N)
	baseModel := defaultModelIDIn(cwd)

	var winnerWT *agents.Worktree
	for i := 0; i < cfg.N; i++ {
		m := baseModel
		if len(cfg.Models) > 0 {
			m = strings.TrimSpace(cfg.Models[i%len(cfg.Models)])
			if m == "" {
				m = baseModel
			}
		}
		dir := cwd
		var wt *agents.Worktree
		parentDir, mkErr := os.MkdirTemp("", "gravity-attempt-*")
		if mkErr != nil {
			fmt.Fprintln(os.Stderr, "gty --attempts: create attempt temp dir:", mkErr)
			return outcome.ExitError
		}
		branch := fmt.Sprintf("gravity-attempt-%s-%d", newUUID()[:8], i+1)
		wtDir := filepath.Join(parentDir, "wt")
		created, wtErr := agents.NewWorktree(ctx, cwd, wtDir, branch)
		if wtErr != nil {
			_ = os.RemoveAll(parentDir)
			if cfg.N > 1 {
				// VER-3 fail closed: never run multiple attempts sequentially on
				// the live workspace where failed edits leak across attempts.
				fmt.Fprintf(os.Stderr, "gty --attempts: isolated git worktree required for %d attempts: %v\n", cfg.N, wtErr)
				return outcome.ExitError
			}
		} else {
			wt = created
			dir = wt.Path
		}
		code, out := execOne(dir, m)
		patch := ""
		if wt != nil {
			p, derr := wt.Diff(ctx)
			_ = wt.Remove(ctx)
			_ = os.RemoveAll(parentDir)
			if derr != nil {
				// Fail closed when the attempt's diff cannot be captured so a
				// winning attempt never silently discards all of its edits.
				code = outcome.ExitError
				out = strings.TrimRight(out, "\n") + fmt.Sprintf("\nattempt %d diff failed: %v\n", i+1, derr)
			} else {
				patch = p
				if winnerWT == nil {
					winnerWT = wt // keeps repo reference for Apply
				}
			}
		} else {
			_ = os.RemoveAll(parentDir)
		}
		passed := code == outcome.ExitDone
		score := 0.0
		if passed {
			score = 1.0
		} else if code == outcome.ExitDoneUnverified {
			score = 0.5
		}
		results = append(results, verify.AttemptResult{
			Index:         i,
			TestsPassed:   passed,
			ReviewerScore: score,
		})
		outcomes = append(outcomes, attemptOutcome{
			index:  i,
			model:  m,
			code:   code,
			output: out,
			patch:  patch,
		})
	}

	selIdx, selPassed := verify.Select(results)
	pass1 := verify.Pass1(results)
	if selIdx < 0 || selIdx >= len(outcomes) {
		return outcome.ExitError
	}
	chosen := outcomes[selIdx]
	if chosen.patch != "" && winnerWT != nil {
		if err := winnerWT.Apply(ctx, chosen.patch); err != nil {
			fmt.Fprintln(os.Stderr, "gty --attempts: failed to apply selected patch:", err)
			return outcome.ExitError
		}
	}
	if chosen.output != "" {
		fmt.Fprint(w, chosen.output)
		if !strings.HasSuffix(chosen.output, "\n") {
			fmt.Fprintln(w)
		}
	}
	fmt.Fprintf(w, "attempts: %d · pass@1=%v · selected=attempt %d (%s, passed=%v)\n",
		cfg.N, pass1, selIdx+1, chosen.model, selPassed)
	return chosen.code
}
