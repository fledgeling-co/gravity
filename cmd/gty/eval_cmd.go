package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/fledgeling-co/gravity/internal/account"
	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/eval"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/prompt"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/shell"
)

// evalTask is one task in a `--tasks=<file.json>` benchmark dataset for
// `gty eval run` (EVAL-1..8).
type evalTask struct {
	ID           string   `json:"id"`
	Prompt       string   `json:"prompt"`
	Workdir      string   `json:"workdir,omitempty"`
	VerifyCmd    string   `json:"verify_cmd,omitempty"`
	AnswerTokens []string `json:"answer_tokens,omitempty"`
}

// cmdEval implements `gty eval list|run|report` (§18, EVAL-1..8).
func cmdEval(inv cli.Invocation, w io.Writer) int {
	store := eval.NewFileStore(eval.DefaultStorePath())
	switch inv.Command {
	case "list", "":
		for _, s := range eval.Suites1_0 {
			primary := ""
			if s.Primary {
				primary = " [primary]"
			}
			fmt.Fprintf(w, "%-22s %-13s %s%s\n", s.ID, s.Kind, s.Adapter, primary)
		}
		return outcome.ExitDone
	case "report":
		suite := ""
		if len(inv.Positionals) > 0 {
			suite = inv.Positionals[0]
		}
		if suite == "" {
			suite = strings.TrimSpace(inv.Flags["suite"])
		}
		return renderEvalReport(store, suite, inv.Flags["compare"], w)
	case "run":
		return runEvalCmd(inv, store, nil, w, os.Stderr)
	default:
		fmt.Fprintf(os.Stderr, "gty eval: unknown subcommand %q (use list, run, or report)\n", inv.Command)
		return outcome.ExitUsage
	}
}

// renderEvalReport reads persisted runs from store and prints an EVAL-7 report
// header, summary accounting, and (when compare="cfgA,cfgB") EVAL-2 paired
// statistics (mean + 95% confidence interval).
func renderEvalReport(store *eval.FileStore, suite, compare string, w io.Writer) int {
	runs := store.BySuite(suite)
	if len(runs) == 0 {
		if suite != "" {
			fmt.Fprintf(w, "no eval runs recorded for suite %q yet (store: %s)\n", suite, eval.DefaultStorePath())
		} else {
			fmt.Fprintf(w, "no eval runs recorded yet (store: %s)\n", eval.DefaultStorePath())
		}
		return outcome.ExitDone
	}

	last := runs[len(runs)-1]
	hdr := eval.ReportHeader{
		SuiteVersion:   last.Suite,
		GravityVersion: version,
		PromptHash:     last.PromptHash,
		Model:          last.Model,
		ThinkingLevel:  last.ThinkingLevel,
		Backend:        last.Backend,
		RunCount:       len(runs),
		Date:           last.Timestamp,
	}
	if hdr.Date == "" {
		hdr.Date = time.Now().UTC().Format("2006-01-02")
	}
	if hdr.ThinkingLevel == "" {
		hdr.ThinkingLevel = "default"
	}

	passed, totalTok, totalWall := 0, 0, int64(0)
	var totalDollars float64
	leaks := 0
	for _, r := range runs {
		if r.Verified {
			passed++
		}
		totalTok += r.Tokens.Input + r.Tokens.Output + r.Tokens.Thought
		totalDollars += r.Dollars
		totalWall += r.WallMS
		if len(r.LeakFlags) > 0 {
			leaks++
		}
	}

	fmt.Fprintf(w, "suite: %s · gravity %s · model: %s (%s) · backend: %s · date: %s\n",
		hdr.SuiteVersion, hdr.GravityVersion, hdr.Model, hdr.ThinkingLevel, hdr.Backend, hdr.Date)
	fmt.Fprintf(w, "prompt_hash: %s · config_hash: %s · publishable: %v\n",
		hdr.PromptHash, last.ConfigHash, hdr.Complete())
	fmt.Fprintf(w, "runs: %d · verified: %d/%d (%.1f%%) · tokens: %d · cost: $%.4f · mean wall: %dms · leak flags: %d\n",
		len(runs), passed, len(runs), 100*float64(passed)/float64(len(runs)),
		totalTok, totalDollars, totalWall/int64(len(runs)), leaks)

	if compare != "" {
		parts := strings.Split(compare, ",")
		if len(parts) != 2 {
			fmt.Fprintln(w, "compare requires two config hashes: --compare=<hashA>,<hashB>")
			return outcome.ExitUsage
		}
		aHash, bHash := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		byTaskA, byTaskB := map[string]float64{}, map[string]float64{}
		for _, r := range runs {
			val := 0.0
			if r.Verified {
				val = 1.0
			}
			if strings.HasPrefix(r.ConfigHash, aHash) {
				byTaskA[r.TaskID] = val
			} else if strings.HasPrefix(r.ConfigHash, bHash) {
				byTaskB[r.TaskID] = val
			}
		}
		var diffs []float64
		for tid, va := range byTaskA {
			if vb, ok := byTaskB[tid]; ok {
				diffs = append(diffs, vb-va)
			}
		}
		stats := eval.Paired(diffs)
		fmt.Fprintf(w, "paired (%s -> %s): n=%d · mean=%.3f · 95%% CI [%.3f, %.3f]\n",
			aHash, bHash, stats.N, stats.Mean, stats.Lower, stats.Upper)
	}
	return outcome.ExitDone
}

type evalTaskRunner func(ctx context.Context, task evalTask, mode runtime.PermissionMode, backend, modelID string) (outcomeStr string, verified bool, tokens eval.TokenCounts, dollars float64, trace string)

// runEvalCmd runs a benchmark suite from `--tasks=<file.json>` (EVAL-1/3/6),
// persisting every task's eval.Run record into store.
func runEvalCmd(inv cli.Invocation, store *eval.FileStore, runner evalTaskRunner, w, errW io.Writer) int {
	if len(inv.Positionals) == 0 {
		fmt.Fprintln(errW, "gty eval run: needs a suite id (run `gty eval list` to see suites)")
		return outcome.ExitUsage
	}
	suiteID := inv.Positionals[0]
	tasksPath := strings.TrimSpace(inv.Flags["tasks"])
	if tasksPath == "" {
		if s, ok := eval.LookupSuite(suiteID); ok && strings.Contains(s.Adapter, "Harbor") {
			if _, err := exec.LookPath("harbor"); err != nil {
				fmt.Fprintf(errW, "gty eval run %s: Harbor CLI is not installed (`%s`). Install harbor or pass --tasks=<tasks.json> to run a local task set.\n", suiteID, s.Adapter)
				return outcome.ExitError
			}
			fmt.Fprintf(errW, "gty eval run %s: run via Harbor (`harbor run -a acp:gty --dataset %s`) or pass --tasks=<tasks.json>.\n", suiteID, suiteID)
			return outcome.ExitUsage
		}
		fmt.Fprintf(errW, "gty eval run %s: pass --tasks=<tasks.json> containing [{id, prompt, workdir, verify_cmd}] tasks\n", suiteID)
		return outcome.ExitUsage
	}

	raw, err := os.ReadFile(tasksPath)
	if err != nil {
		fmt.Fprintln(errW, "gty eval run:", err)
		return outcome.ExitError
	}
	var tasks []evalTask
	if err := json.Unmarshal(raw, &tasks); err != nil {
		fmt.Fprintf(errW, "gty eval run: parse %s: %v\n", tasksPath, err)
		return outcome.ExitUsage
	}
	if len(tasks) == 0 {
		fmt.Fprintln(errW, "gty eval run: tasks file is empty")
		return outcome.ExitUsage
	}
	if limStr := strings.TrimSpace(inv.Flags["limit"]); limStr != "" {
		if lim, err := strconv.Atoi(limStr); err == nil && lim > 0 && lim < len(tasks) {
			tasks = tasks[:lim]
		}
	}

	mode := runtime.PermissionMode(defaultPermission())
	if p := strings.TrimSpace(inv.Flags["permission"]); p != "" {
		mode = runtime.PermissionMode(p)
	}
	backend := strings.TrimSpace(inv.Flags["backend"])
	if backend == "" {
		backend = selectedBackend
	}
	modelID := strings.TrimSpace(inv.Flags["model"])
	if modelID == "" {
		modelID = defaultModelID()
	}
	think := string(sessionThinking())
	if think == "" {
		think = "default"
	}
	pHash := prompt.Hash(true)
	backendLabel := backend
	if backendLabel == "" {
		backendLabel = "default"
	}
	cfgHash := eval.ConfigHash(modelID, think, backendLabel, pHash, string(mode))

	if runner == nil {
		runner = defaultEvalTaskRunner
	}

	verifiedCount := 0
	for _, task := range tasks {
		start := time.Now()
		outStr, verified, toks, dollars, trace := runner(context.Background(), task, mode, backend, modelID)
		wallMS := time.Since(start).Milliseconds()
		leaks := eval.ScanForLeak(trace, task.AnswerTokens)
		if len(leaks) > 0 {
			verified = false
		}
		rec := eval.Run{
			Suite:         suiteID,
			TaskID:        task.ID,
			ConfigHash:    cfgHash,
			PromptHash:    pHash,
			Model:         modelID,
			ThinkingLevel: think,
			Backend:       backendLabel,
			Outcome:       outStr,
			Verified:      verified,
			Tokens:        toks,
			Dollars:       dollars,
			WallMS:        wallMS,
			ProcessCount:  1,
			LeakFlags:     leaks,
			Timestamp:     time.Now().UTC().Format("2006-01-02"),
		}
		if err := store.Save(rec); err != nil {
			fmt.Fprintln(errW, "gty eval run: save record:", err)
			return outcome.ExitError
		}
		if verified {
			verifiedCount++
		}
		fmt.Fprintf(w, "%-16s  outcome=%-16s  verified=%-5v  wall=%dms\n", task.ID, outStr, verified, wallMS)
	}
	fmt.Fprintf(w, "eval %s complete: %d/%d verified (config_hash=%s)\n", suiteID, verifiedCount, len(tasks), cfgHash[:12])
	return outcome.ExitDone
}

func defaultEvalTaskRunner(ctx context.Context, task evalTask, mode runtime.PermissionMode, backend, modelID string) (string, bool, eval.TokenCounts, float64, string) {
	dir := task.Workdir
	if dir == "" {
		dir, _ = os.Getwd()
	}
	if strings.TrimSpace(modelID) == "" {
		modelID = defaultModelIDIn(dir)
	}
	var out bytes.Buffer
	var code int
	var toks eval.TokenCounts
	var dollars float64

	useDrive := false
	// MODEL-14 + CFG-3: check canDriveAgyIn(dir, backend) so routing.zdr_only
	// and target-workspace settings are honoured before launching driven agy;
	// bypass driven agy when an explicit non-default model was requested.
	if canDriveAgyIn(dir, backend) && (modelID == "" || modelID == defaultModelIDIn(dir)) {
		store, _ := account.Load(accountsPath())
		active, hasActive := account.Account{}, false
		if store != nil {
			active, hasActive = store.Active()
		}
		if choice := resolveBackend(active, hasActive, backend); choice.Blocked == "" && choice.Mode == account.Subscription {
			useDrive = true
		}
	}
	if useDrive {
		code = runDriveAgy(dir, task.Prompt, string(mode), runtime.FormatJSON, false, &out)
		var jr driveJSONResult
		if json.Unmarshal(out.Bytes(), &jr) == nil {
			toks = eval.TokenCounts{Input: jr.Usage.Input, CachedInput: jr.Usage.Cached, Output: jr.Usage.Output, Thought: jr.Usage.Thought}
			if jr.CostUSD != nil {
				dollars = *jr.CostUSD
			}
		}
	} else {
		l, env, prepCode := prepareLoop(dir, modelID, mode, backend)
		if prepCode != 0 {
			return "error", false, toks, 0, ""
		}
		defer env.Close()
		code = runtime.RunHeadless(ctx, l, task.Prompt, runtime.FormatJSON, &out)
		var jr driveJSONResult
		if json.Unmarshal(out.Bytes(), &jr) == nil {
			toks = eval.TokenCounts{Input: jr.Usage.Input, CachedInput: jr.Usage.Cached, Output: jr.Usage.Output, Thought: jr.Usage.Thought}
			if jr.CostUSD != nil {
				dollars = *jr.CostUSD
			}
		}
	}
	if dollars == 0 && (toks.Input+toks.Output+toks.Thought) > 0 {
		if m, ok := model.NewRegistry().Get(modelID); ok {
			dollars = model.Usage{
				InputTokens:       toks.Input,
				CachedInputTokens: toks.CachedInput,
				OutputTokens:      toks.Output,
				ThoughtTokens:     toks.Thought,
			}.Cost(m.Price)
		}
	}

	verified := code == outcome.ExitDone
	if verified && strings.TrimSpace(task.VerifyCmd) != "" {
		if ok, reason := runEvalVerifyCmd(ctx, dir, task.VerifyCmd); !ok {
			verified = false
			if reason != "" {
				fmt.Fprintln(&out, reason)
			}
		}
	}
	outStr := "error"
	switch code {
	case outcome.ExitDone:
		outStr = "done"
	case outcome.ExitDoneUnverified:
		outStr = "done_unverified"
	case outcome.ExitNeedsApproval:
		outStr = "needs_approval"
	case outcome.ExitBudgetExhausted:
		outStr = "budget_exhausted"
	case outcome.ExitStalled:
		outStr = "stalled"
	}
	return outStr, verified, toks, dollars, out.String()
}

// runEvalVerifyCmd executes a dataset task's verify_cmd inside Gravity's OS
// sandbox and allowlisted environment (SBX-5/SBX-6), failing closed when no
// sandbox is available and no override is declared.
func runEvalVerifyCmd(ctx context.Context, dir, verifyCmd string) (bool, string) {
	wrap, refusal := sandboxWrapFor(dir)
	if refusal != nil {
		return false, "verify_cmd refused (sandbox unavailable): " + refusal.Error()
	}
	res := shell.New().Run(ctx, verifyCmd, shell.Options{
		Dir:     dir,
		Timeout: 2 * time.Minute,
		Wrap:    wrap,
	})
	if res.TimedOut {
		return false, "verify_cmd timed out"
	}
	if res.ExitCode != 0 {
		return false, fmt.Sprintf("verify_cmd exited %d", res.ExitCode)
	}
	return true, ""
}
