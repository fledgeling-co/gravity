package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lprhodes/gravity/internal/cli"
	"github.com/lprhodes/gravity/internal/eval"
	"github.com/lprhodes/gravity/internal/outcome"
	"github.com/lprhodes/gravity/internal/runtime"
)

func TestEvalRunAndReportWithPairedComparisonAndLeakScan(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	store := eval.NewFileStore(eval.DefaultStorePath())

	tasksPath := filepath.Join(t.TempDir(), "tasks.json")
	if err := os.WriteFile(tasksPath, []byte(`[
		{"id":"task-1","prompt":"solve 1"},
		{"id":"task-2","prompt":"solve 2","answer_tokens":["SECRET_ANSWER"]}
	]`), 0o600); err != nil {
		t.Fatal(err)
	}

	fakeRunner := func(_ context.Context, task evalTask, _ runtime.PermissionMode, _ string) (string, bool, eval.TokenCounts, float64, string) {
		if task.ID == "task-2" {
			// Contains leaked answer token -> must be flagged & marked unverified (EVAL-6).
			return "done", true, eval.TokenCounts{Input: 100, Output: 50}, 0.001, "found SECRET_ANSWER in git log"
		}
		return "done", true, eval.TokenCounts{Input: 200, Output: 80}, 0.002, "clean fix"
	}

	var out, errOut bytes.Buffer
	code := runEvalCmd(cli.Invocation{
		Group:       "eval",
		Command:     "run",
		Positionals: []string{"diolog-swe-bench"},
		Flags:       map[string]string{"tasks": tasksPath},
	}, store, fakeRunner, &out, &errOut)
	if code != outcome.ExitDone {
		t.Fatalf("runEvalCmd code = %d, err=%q", code, errOut.String())
	}
	if !strings.Contains(out.String(), "1/2 verified") {
		t.Fatalf("expected task-2 leak to drop verified count to 1/2:\n%s", out.String())
	}

	// Add a second config arm to exercise EVAL-2 paired report comparison.
	_ = store.Save(eval.Run{Suite: "diolog-swe-bench", TaskID: "task-1", ConfigHash: "armA", PromptHash: "p", Model: "m", ThinkingLevel: "low", Backend: "api-key", Verified: false, Timestamp: "2026-11-27"})
	_ = store.Save(eval.Run{Suite: "diolog-swe-bench", TaskID: "task-2", ConfigHash: "armA", PromptHash: "p", Model: "m", ThinkingLevel: "low", Backend: "api-key", Verified: false, Timestamp: "2026-11-27"})
	_ = store.Save(eval.Run{Suite: "diolog-swe-bench", TaskID: "task-1", ConfigHash: "armB", PromptHash: "p", Model: "m", ThinkingLevel: "low", Backend: "api-key", Verified: true, Timestamp: "2026-11-27"})
	_ = store.Save(eval.Run{Suite: "diolog-swe-bench", TaskID: "task-2", ConfigHash: "armB", PromptHash: "p", Model: "m", ThinkingLevel: "low", Backend: "api-key", Verified: true, Timestamp: "2026-11-27"})

	var rep bytes.Buffer
	if code := renderEvalReport(store, "diolog-swe-bench", "armA,armB", &rep); code != outcome.ExitDone {
		t.Fatalf("renderEvalReport code = %d", code)
	}
	got := rep.String()
	if !strings.Contains(got, "publishable: true") || !strings.Contains(got, "paired (armA -> armB): n=2 · mean=1.000") || !strings.Contains(got, "leak flags: 1") {
		t.Fatalf("unexpected eval report:\n%s", got)
	}
}
