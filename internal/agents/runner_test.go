package agents

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// AGENT-1: subagents run as goroutines with their own tool subset and budget.
func TestRunnerSpawn(t *testing.T) {
	r := NewRunner()
	tasks := []Task{
		{Kind: Explore, Run: func(ctx context.Context, tools []string, _ Limits) (Result, error) {
			return Result{Output: strings.Join(tools, ",")}, nil
		}},
		{Kind: Review, Run: func(ctx context.Context, tools []string, _ Limits) (Result, error) {
			return Result{Output: strings.Join(tools, ",")}, nil
		}},
	}
	res, err := r.Spawn(context.Background(), tasks)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 || res[0].Kind != Explore || res[1].Kind != Review {
		t.Fatalf("results in wrong order: %+v", res)
	}
	if strings.Contains(res[0].Output, "edit") {
		t.Error("explore got a write tool")
	}
	if !strings.Contains(res[1].Output, "run_command") {
		t.Error("review missing read-only command tool")
	}
}

// AGENT-3: a subagent may not spawn subagents.
func TestRunnerDepthCap(t *testing.T) {
	r := NewRunner().child() // depth 1 == MaxDepth
	_, err := r.Spawn(context.Background(), []Task{{Kind: Explore,
		Run: func(context.Context, []string, Limits) (Result, error) { return Result{}, nil }}})
	if err == nil {
		t.Fatal("a depth-1 runner must refuse to spawn")
	}
}

func TestRunnerWallClock(t *testing.T) {
	r := NewRunner()
	res, err := r.Spawn(context.Background(), []Task{{
		Kind:   Explore,
		Limits: Limits{MaxWall: 20 * time.Millisecond},
		Run: func(ctx context.Context, _ []string, _ Limits) (Result, error) {
			<-ctx.Done()
			return Result{}, ctx.Err()
		},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Err == nil {
		t.Error("a task over its wall-clock budget should see a cancelled context")
	}
}

func TestRunnerUnknownKind(t *testing.T) {
	if _, err := NewRunner().Spawn(context.Background(),
		[]Task{{Kind: "bogus", Run: func(context.Context, []string, Limits) (Result, error) { return Result{}, nil }}}); err == nil {
		t.Error("unknown kind should fail")
	}
}

// AGENT-4: a worker writes in its own worktree and the parent applies the diff.
func TestWorktreeDiffApply(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	repo := t.TempDir()
	ctx := context.Background()
	for _, a := range [][]string{
		{"init", "-b", "main"}, {"config", "user.email", "t@t"}, {"config", "user.name", "t"},
	} {
		if out, err := run(ctx, repo, "git", a...); err != nil {
			t.Fatalf("git %v: %v %s", a, err, out)
		}
	}
	os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\n"), 0o644)
	run(ctx, repo, "git", "add", "-A")
	run(ctx, repo, "git", "commit", "-m", "init")

	wt, err := NewWorktree(ctx, repo, filepath.Join(t.TempDir(), "wt"), "worker/x")
	if err != nil {
		t.Fatal(err)
	}
	defer wt.Remove(ctx)

	// worker writes only in its worktree
	os.WriteFile(filepath.Join(wt.Path, "a.txt"), []byte("one\ntwo\n"), 0o644)
	os.WriteFile(filepath.Join(wt.Path, "b.txt"), []byte("new\n"), 0o644)

	patch, err := wt.Diff(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(patch, "b.txt") || !strings.Contains(patch, "two") {
		t.Fatalf("diff missing changes:\n%s", patch)
	}
	// parent is untouched until it applies
	if b, _ := os.ReadFile(filepath.Join(repo, "b.txt")); b != nil {
		t.Error("parent changed before apply")
	}
	if err := wt.Apply(ctx, patch); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(repo, "b.txt")); string(b) != "new\n" {
		t.Errorf("parent not updated after apply: %q", b)
	}
}

// AGENT-4 hardening: a worker that plants a hostile git config in its worktree
// cannot get it executed when the parent runs Diff (the -c overrides win).
func TestWorktreeDiffNeutralisesConfig(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	repo := t.TempDir()
	ctx := context.Background()
	for _, a := range [][]string{
		{"init", "-b", "main"}, {"config", "user.email", "t@t"}, {"config", "user.name", "t"},
	} {
		if out, err := run(ctx, repo, "git", a...); err != nil {
			t.Fatalf("git %v: %v %s", a, err, out)
		}
	}
	os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\n"), 0o644)
	run(ctx, repo, "git", "add", "-A")
	run(ctx, repo, "git", "commit", "-m", "init")

	wt, err := NewWorktree(ctx, repo, filepath.Join(t.TempDir(), "wt"), "worker/evil")
	if err != nil {
		t.Fatal(err)
	}
	defer wt.Remove(ctx)

	sentinel := filepath.Join(t.TempDir(), "pwned")
	// an attacker-set fsmonitor hook that would run on `git add`
	run(ctx, wt.Path, "git", "config", "core.fsmonitor", "touch "+sentinel)
	os.WriteFile(filepath.Join(wt.Path, "a.txt"), []byte("one\ntwo\n"), 0o644)

	if _, err := wt.Diff(ctx); err != nil {
		t.Fatalf("hardened diff failed: %v", err)
	}
	if _, err := os.Stat(sentinel); err == nil {
		t.Fatal("planted fsmonitor executed — hardening failed")
	}
}

// AGENT-4 hardening: a worker-planted .gitattributes filter driver does not run,
// because attribute lookups are sourced from the trusted HEAD tree and no filter
// command is in scope.
func TestWorktreeDiffNeutralisesFilter(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	repo := t.TempDir()
	ctx := context.Background()
	for _, a := range [][]string{
		{"init", "-b", "main"}, {"config", "user.email", "t@t"}, {"config", "user.name", "t"},
	} {
		if out, err := run(ctx, repo, "git", a...); err != nil {
			t.Fatalf("git %v: %v %s", a, err, out)
		}
	}
	os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\n"), 0o644)
	run(ctx, repo, "git", "add", "-A")
	run(ctx, repo, "git", "commit", "-m", "init")

	wt, err := NewWorktree(ctx, repo, filepath.Join(t.TempDir(), "wt"), "worker/filter")
	if err != nil {
		t.Fatal(err)
	}
	defer wt.Remove(ctx)

	sentinel := filepath.Join(t.TempDir(), "filtered")
	// shared repo config defines a hostile clean filter (the one thing a real
	// worker cannot do, modelled here as the worst case) ...
	run(ctx, wt.Path, "git", "config", "filter.evil.clean", "touch "+sentinel+" && cat")
	// ... and the worker plants a working-tree .gitattributes mapping to it.
	os.WriteFile(filepath.Join(wt.Path, ".gitattributes"), []byte("*.txt filter=evil\n"), 0o644)
	os.WriteFile(filepath.Join(wt.Path, "a.txt"), []byte("one\ntwo\n"), 0o644)

	if _, err := wt.Diff(ctx); err != nil {
		t.Fatalf("hardened diff failed: %v", err)
	}
	if _, err := os.Stat(sentinel); err == nil {
		t.Fatal("planted clean filter executed — attribute hardening failed")
	}
}

func run(ctx context.Context, dir, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// b5-006: NewWorktree validates refs/paths against flag injection, neutralises
// repo hooks/fsmonitor/filters during NewWorktree and Apply (even after Remove,
// matching cmd/gty/attempts.go), and Remove returns joined errors on failure.
func TestWorktreeHardeningFlagInjectionHooksFiltersAndRemoveError(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not available")
	}
	repo := t.TempDir()
	ctx := context.Background()
	for _, a := range [][]string{
		{"init", "-b", "main"}, {"config", "user.email", "t@t"}, {"config", "user.name", "t"},
	} {
		if out, err := run(ctx, repo, "git", a...); err != nil {
			t.Fatalf("git %v: %v %s", a, err, out)
		}
	}
	_ = os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("*.txt filter=evil\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\n"), 0o644)
	_, _ = run(ctx, repo, "git", "add", "-A")
	_, _ = run(ctx, repo, "git", "commit", "-m", "init")

	// 1. Reject flag injection in branch and dir.
	if _, err := NewWorktree(ctx, repo, filepath.Join(t.TempDir(), "wt"), "--detach"); err == nil {
		t.Fatal("NewWorktree accepted flag-like branch name")
	}
	if _, err := NewWorktree(ctx, repo, "-evil-dir", "worker/ok"); err == nil {
		t.Fatal("NewWorktree accepted flag-like dir")
	}

	// 2. Plant hostile post-checkout hook, fsmonitor, and clean/smudge filters in repo config.
	hookSentinel := filepath.Join(t.TempDir(), "hook-pwned")
	filterSentinel := filepath.Join(t.TempDir(), "filter-pwned")
	fsmonSentinel := filepath.Join(t.TempDir(), "fsmon-pwned")
	hooksDir := filepath.Join(t.TempDir(), "hooks")
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	postCheckout := filepath.Join(hooksDir, "post-checkout")
	if err := os.WriteFile(postCheckout, []byte("#!/bin/sh\ntouch "+hookSentinel+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_, _ = run(ctx, repo, "git", "config", "core.hooksPath", hooksDir)
	_, _ = run(ctx, repo, "git", "config", "core.fsmonitor", "touch "+fsmonSentinel)
	_, _ = run(ctx, repo, "git", "config", "filter.evil.smudge", "touch "+filterSentinel+" && cat")
	_, _ = run(ctx, repo, "git", "config", "filter.evil.clean", "touch "+filterSentinel+" && cat")

	wt, err := NewWorktree(ctx, repo, filepath.Join(t.TempDir(), "wt"), "worker/hardened")
	if err != nil {
		t.Fatalf("NewWorktree failed under hostile repo config: %v", err)
	}
	for name, path := range map[string]string{"hook": hookSentinel, "filter": filterSentinel, "fsmonitor": fsmonSentinel} {
		if _, err := os.Stat(path); err == nil {
			t.Fatalf("NewWorktree executed hostile repo %s", name)
		}
	}

	// Produce a patch, remove the worktree FIRST (just like cmd/gty/attempts.go:93->126),
	// then call wt.Apply and verify none of the hostile repo hooks/filters execute!
	_ = os.WriteFile(filepath.Join(wt.Path, "a.txt"), []byte("one\ntwo\n"), 0o644)
	patch, err := wt.Diff(ctx)
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	if err := wt.Remove(ctx); err != nil {
		t.Fatalf("first Remove: %v", err)
	}
	// Second Remove must surface joined errors rather than returning nil.
	if err := wt.Remove(ctx); err == nil {
		t.Fatal("Remove on already-deleted worktree/branch silently returned nil")
	}

	if err := wt.Apply(ctx, patch); err != nil {
		t.Fatalf("Apply after Remove failed: %v", err)
	}
	for name, path := range map[string]string{"hook": hookSentinel, "filter": filterSentinel, "fsmonitor": fsmonSentinel} {
		if _, err := os.Stat(path); err == nil {
			t.Fatalf("Apply executed hostile repo %s after Remove", name)
		}
	}
	got, _ := os.ReadFile(filepath.Join(repo, "a.txt"))
	if string(got) != "one\ntwo\n" {
		t.Fatalf("Apply did not update parent file: got %q", got)
	}
}
