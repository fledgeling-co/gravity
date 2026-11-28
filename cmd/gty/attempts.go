package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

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
		if backend != "gateway" && driveAgyEnabled() {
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
	baseModel := defaultModelID()

	var winnerWT *agents.Worktree
	stamp := time.Now().UnixNano()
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
		branch := fmt.Sprintf("gravity-attempt-%d-%d", stamp, i+1)
		wtDir := filepath.Join(os.TempDir(), branch)
		if created, err := agents.NewWorktree(ctx, cwd, wtDir, branch); err == nil {
			wt = created
			dir = wt.Path
		}
		code, out := execOne(dir, m)
		patch := ""
		if wt != nil {
			if p, err := wt.Diff(ctx); err == nil {
				patch = p
			}
			_ = wt.Remove(ctx)
			if winnerWT == nil {
				winnerWT = wt // keeps repo reference for Apply
			}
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
