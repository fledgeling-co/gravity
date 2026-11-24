package main

import (
	"context"
	"os/exec"
	"strings"
	"time"

	"github.com/lprhodes/gravity/internal/model"
	"github.com/lprhodes/gravity/internal/runtime"
)

// runReview is VER-2's `--review`: after a run, a read-only review subagent reads
// the working-tree diff against the task and returns findings. It uses the same
// model as the run (a diff review, not an out-of-family grade), so it needs no
// extra credential. An empty diff is reported as nothing to review.
func runReview(transport model.Transport, cwd, modelID, task string) string {
	diff := workingDiff(cwd)
	if strings.TrimSpace(diff) == "" {
		return "review: no changes to review"
	}
	const diffCap = 60000
	if len(diff) > diffCap {
		diff = diff[:diffCap] + "\n…(diff truncated)"
	}
	d := makeDelegate(transport, cwd, modelID, runtime.ModePlan, nil, nil)
	prompt := "You are reviewing a code change against its task. List concrete findings; for each, say whether it is a real problem and why, or reply that the change looks correct.\n\nTask:\n" + task + "\n\nDiff:\n" + diff
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	out, err := d(ctx, "review", prompt)
	if err != nil {
		return "review failed: " + err.Error()
	}
	return "--- review ---\n" + out
}

// workingDiff returns the working-tree diff (staged + unstaged + new files), or ""
// when the directory is not a git tree or has no changes.
func workingDiff(cwd string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_ = exec.CommandContext(ctx, "git", "-C", cwd, "add", "-AN").Run() // intent-to-add so new files show
	out, err := exec.CommandContext(ctx, "git", "-C", cwd, "diff", "--no-ext-diff", "--no-textconv").Output()
	if err != nil {
		return ""
	}
	return string(out)
}
