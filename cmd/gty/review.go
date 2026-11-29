package main

import (
	"context"
	"strings"
	"time"

	"github.com/fledgeling-co/gravity/internal/agents"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/untrusted"
)

const reviewDiffCap = 60000

// prepareReviewPrompt scrubs workspace secrets from the diff and task
// (SEC-2/WS-6), truncates on a UTF-8 rune boundary, and frames the untrusted
// repository diff inside a randomized untrusted tag (SEC-3/SEC-4) before it is
// sent to a review model.
func prepareReviewPrompt(cwd, task, diff string) (string, *redact.Redactor, error) {
	red := redactorFor(cwd)
	rescanSecrets(cwd, red)
	cleanDiff := red.Redact(diff)
	cleanDiff = truncateUTF8Bytes(cleanDiff, reviewDiffCap, "\n…(diff truncated)")
	framed, err := untrusted.Wrap("git_diff", cleanDiff)
	if err != nil {
		return "", red, err
	}
	cleanTask := red.Redact(task)
	prompt := "You are reviewing a code change against its task. List concrete findings; for each, say whether it is a real problem and why, or reply that the change looks correct.\n\nTask:\n" + cleanTask + "\n\nDiff:\n" + framed
	return prompt, red, nil
}

// runReview is VER-2's `--review`: after a run, a read-only review subagent reads
// the working-tree diff against the task and returns findings. It uses the same
// model as the run (a diff review, not an out-of-family grade), so it needs no
// extra credential. An empty diff is reported as nothing to review.
func runReview(transport model.Transport, cwd, modelID, task string) string {
	diff := workingDiff(cwd)
	if strings.TrimSpace(diff) == "" {
		return "review: no changes to review"
	}
	prompt, red, err := prepareReviewPrompt(cwd, task, diff)
	if err != nil {
		return "review failed: " + red.Redact(err.Error())
	}
	d := makeDelegate(transport, cwd, modelID, runtime.ModePlan, nil, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	out, err := d(ctx, "review", prompt)
	if err != nil {
		return "review failed: " + red.Redact(err.Error())
	}
	return "--- review ---\n" + red.Redact(out)
}

// workingDiff returns the working-tree changes for the review, computed with the
// hardened, index-non-mutating git in internal/agents (an untrusted tree cannot
// inject a diff driver or config, and the user's index is left untouched).
func workingDiff(cwd string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := agents.WorkingDiff(ctx, cwd)
	if err != nil {
		return ""
	}
	return out
}
