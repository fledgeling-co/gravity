package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/git"
	"github.com/fledgeling-co/gravity/internal/outcome"
)

func initCLIWorktreeRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found")
	}
	dir := filepath.Join(t.TempDir(), "cli-wt-repo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
			"GIT_TERMINAL_PROMPT=0",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-b", "main")
	_ = os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644)
	run("add", "main.go")
	run("commit", "-m", "init")
	return dir
}

func runWorktreeCLI(t *testing.T, repo, baseDir string, args []string) (int, string, string) {
	t.Helper()
	inv, err := cli.Parse(append([]string{"worktree"}, args...))
	if err != nil {
		t.Fatalf("cli.Parse(%v): %v", args, err)
	}
	var out, errOut bytes.Buffer
	code := cmdWorktreeIn(context.Background(), repo, baseDir, inv, &out, &errOut)
	return code, out.String(), errOut.String()
}

// GIT-5: CLI `gty worktree list|remove|prune` end-to-end verification.
func TestCmdWorktreeLifecycle(t *testing.T) {
	repo := initCLIWorktreeRepo(t)
	baseDir := filepath.Join(t.TempDir(), "worktrees")

	// 1. Empty list.
	code, out, errOut := runWorktreeCLI(t, repo, baseDir, []string{"list"})
	if code != outcome.ExitDone || !strings.Contains(out, "no managed worktrees") {
		t.Fatalf("empty list: code=%d out=%q err=%q", code, out, errOut)
	}

	// Create two managed worktrees.
	wt1, err := git.CreateSessionWorktreeIn(context.Background(), repo, baseDir, "task-one", "")
	if err != nil {
		t.Fatal(err)
	}
	wt2, err := git.CreateSessionWorktreeIn(context.Background(), repo, baseDir, "task-two", "")
	if err != nil {
		t.Fatal(err)
	}

	// 2. List shows both.
	code, out, errOut = runWorktreeCLI(t, repo, baseDir, []string{"list"})
	if code != outcome.ExitDone || !strings.Contains(out, "task-one") || !strings.Contains(out, "task-two") {
		t.Fatalf("list: code=%d out=%q err=%q", code, out, errOut)
	}

	// 3. Remove dirty refuses without --force, succeeds with --force.
	_ = os.WriteFile(filepath.Join(wt1.Path, "untracked.txt"), []byte("dirty"), 0o644)
	code, _, errOut = runWorktreeCLI(t, repo, baseDir, []string{"remove", "task-one"})
	if code != outcome.ExitError || !strings.Contains(errOut, "WORKTREE_CONFLICT") {
		t.Fatalf("remove dirty without --force: code=%d err=%q", code, errOut)
	}
	code, out, errOut = runWorktreeCLI(t, repo, baseDir, []string{"remove", "task-one", "--force"})
	if code != outcome.ExitDone || !strings.Contains(out, "removed worktree task-one") {
		t.Fatalf("remove --force: code=%d out=%q err=%q", code, out, errOut)
	}

	// 4. Prune cleans up missing worktree dir, then reports nothing to prune.
	_ = os.RemoveAll(wt2.Path)
	code, out, errOut = runWorktreeCLI(t, repo, baseDir, []string{"prune"})
	if code != outcome.ExitDone || !strings.Contains(out, "task-two") {
		t.Fatalf("prune: code=%d out=%q err=%q", code, out, errOut)
	}
	code, out, _ = runWorktreeCLI(t, repo, baseDir, []string{"prune"})
	if code != outcome.ExitDone || !strings.Contains(out, "nothing to prune") {
		t.Fatalf("second prune: code=%d out=%q", code, out)
	}

	// 5. Usage errors.
	code, _, _ = runWorktreeCLI(t, repo, baseDir, []string{"remove"})
	if code != outcome.ExitUsage {
		t.Fatalf("remove missing arg: code=%d, want ExitUsage", code)
	}
	code, _, _ = runWorktreeCLI(t, repo, baseDir, []string{"bogus"})
	if code != outcome.ExitUsage {
		t.Fatalf("unknown subcommand: code=%d, want ExitUsage", code)
	}

	// 6. Direct cmdWorktree entrypoint smoke test using isolated XDG_STATE_HOME.
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(repo); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	var directOut bytes.Buffer
	inv, err := cli.Parse([]string{"worktree", "list"})
	if err != nil {
		t.Fatal(err)
	}
	if got := cmdWorktree(inv, &directOut); got != outcome.ExitDone {
		t.Fatalf("cmdWorktree(list): code=%d out=%q", got, directOut.String())
	}
}

// Bug #3: gty worktree list must never truncate managed worktree paths > 120
// runes (or collapse spaces in parent directories).
func TestCmdWorktreeListLongPathNotTruncated(t *testing.T) {
	repo := initCLIWorktreeRepo(t)
	longBase := filepath.Join(
		t.TempDir(),
		"My  Workspaces",
		strings.Repeat("nested-segment-", 7),
		"state", "gravity", "worktrees",
	)
	if err := os.MkdirAll(longBase, 0o755); err != nil {
		t.Fatal(err)
	}
	wt, err := git.CreateSessionWorktreeIn(context.Background(), repo, longBase, "live-wt-long", "")
	if err != nil {
		t.Fatal(err)
	}
	if len([]rune(wt.Path)) <= 150 {
		t.Fatalf("expected worktree path > 150 runes, got %d (%q)", len([]rune(wt.Path)), wt.Path)
	}

	code, out, errOut := runWorktreeCLI(t, repo, longBase, []string{"list"})
	if code != outcome.ExitDone {
		t.Fatalf("worktree list failed: code=%d err=%q", code, errOut)
	}
	fields := strings.Split(strings.TrimSpace(out), "\t")
	if len(fields) < 4 {
		t.Fatalf("expected 4 tab-separated columns, got %q", out)
	}
	if fields[3] != wt.Path {
		t.Fatalf("worktree list truncated/altered path:\ngot:  %q (len=%d)\nwant: %q (len=%d)", fields[3], len(fields[3]), wt.Path, len(wt.Path))
	}
	if _, err := os.Stat(fields[3]); err != nil {
		t.Fatalf("printed worktree path does not exist on disk: %v", err)
	}
}
