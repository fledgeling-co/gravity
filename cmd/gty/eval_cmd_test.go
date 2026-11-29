package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/eval"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/runtime"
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

	fakeRunner := func(_ context.Context, task evalTask, _ runtime.PermissionMode, _, _ string) (string, bool, eval.TokenCounts, float64, string) {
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

	// `gty eval report --suite=<id>` must also work when the suite is passed as a flag.
	var flagRep bytes.Buffer
	if code := cmdEval(cli.Invocation{
		Group:   "eval",
		Command: "report",
		Flags:   map[string]string{"suite": "diolog-swe-bench", "compare": "armA,armB"},
	}, &flagRep); code != outcome.ExitDone {
		t.Fatalf("cmdEval report --suite code = %d", code)
	}
	if !strings.Contains(flagRep.String(), "paired (armA -> armB): n=2 · mean=1.000") {
		t.Fatalf("expected --suite flag to filter report:\n%s", flagRep.String())
	}
}

func TestEvalInheritsGlobalFlags(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	origBackend, origFlags := selectedBackend, flagLayer
	defer func() { selectedBackend, flagLayer = origBackend, origFlags }()
	selectedBackend = "api-key"
	flagLayer = map[string]string{
		"permission.mode": "auto",
		"model.default":   "gemini-4-hydrogen",
	}

	tasksPath := filepath.Join(t.TempDir(), "tasks.json")
	if err := os.WriteFile(tasksPath, []byte(`[{"id":"t1","prompt":"hi"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	var gotMode runtime.PermissionMode
	var gotBackend, gotModel string
	fakeRunner := func(_ context.Context, _ evalTask, mode runtime.PermissionMode, backend, modelID string) (string, bool, eval.TokenCounts, float64, string) {
		gotMode, gotBackend, gotModel = mode, backend, modelID
		return "done", true, eval.TokenCounts{}, 0, "ok"
	}
	store := eval.NewFileStore(eval.DefaultStorePath())
	var out, errOut bytes.Buffer
	code := runEvalCmd(cli.Invocation{
		Group:       "eval",
		Command:     "run",
		Positionals: []string{"diolog-swe-bench"},
		Flags:       map[string]string{"tasks": tasksPath},
	}, store, fakeRunner, &out, &errOut)
	if code != outcome.ExitDone {
		t.Fatalf("code=%d err=%q", code, errOut.String())
	}
	if gotMode != runtime.ModeAuto || gotBackend != "api-key" || gotModel != "gemini-4-hydrogen" {
		t.Fatalf("mode=%q backend=%q model=%q, want auto / api-key / gemini-4-hydrogen", gotMode, gotBackend, gotModel)
	}
	runs := store.BySuite("diolog-swe-bench")
	if len(runs) != 1 || runs[0].Model != "gemini-4-hydrogen" || runs[0].Backend != "api-key" {
		t.Fatalf("unexpected persisted run: %+v", runs)
	}
}
