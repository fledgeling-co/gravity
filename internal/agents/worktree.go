package agents

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Worktree is a worker subagent's isolated checkout (AGENT-4). A worker writes
// only here; the parent reviews the returned diff and applies or rejects it. The
// feature is off by default — a worker is created only when the caller opts in.

// Worktree is a git worktree a worker owns.
type Worktree struct {
	repo   string // the parent repository root
	Path   string // the worktree directory
	Branch string // the worktree's branch
}

// NewWorktree creates a worktree at dir on a new branch off HEAD (AGENT-4). The
// repo must be a git work tree. The caller removes it with Remove.
func NewWorktree(ctx context.Context, repo, dir, branch string) (*Worktree, error) {
	if branch == "" {
		return nil, fmt.Errorf("a worker worktree needs a branch name")
	}
	if _, err := run(ctx, repo, "git", "rev-parse", "--is-inside-work-tree"); err != nil {
		return nil, fmt.Errorf("%s is not a git work tree: %w", repo, err)
	}
	if _, err := run(ctx, repo, "git", "worktree", "add", "-b", branch, dir, "HEAD"); err != nil {
		return nil, fmt.Errorf("create worktree: %w", err)
	}
	abs, _ := filepath.Abs(dir)
	return &Worktree{repo: repo, Path: abs, Branch: branch}, nil
}

// Diff returns the worker's changes as a unified patch against HEAD, including
// new files (AGENT-4). An empty string means the worker changed nothing.
func (w *Worktree) Diff(ctx context.Context) (string, error) {
	if _, err := w.git(ctx, "add", "-A"); err != nil {
		return "", err
	}
	// --cached so newly added files appear; --binary so the patch applies cleanly;
	// --no-ext-diff/--no-textconv so no attacker-planted diff driver runs.
	out, err := w.git(ctx, "diff", "--cached", "--binary", "--no-ext-diff", "--no-textconv", "HEAD")
	if err != nil {
		return "", err
	}
	return out, nil
}

// Apply applies the worker's patch to the parent repository (AGENT-4). The parent
// calls this only after reviewing the diff; rejecting is simply not calling it.
func (w *Worktree) Apply(ctx context.Context, patch string) error {
	if strings.TrimSpace(patch) == "" {
		return nil
	}
	cmd := exec.CommandContext(ctx, "git", "apply", "--index", "-")
	cmd.Dir = w.repo
	cmd.Stdin = strings.NewReader(patch)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("apply worker patch: %w: %s", err, out)
	}
	return nil
}

// Remove deletes the worktree and its branch (AGENT-4). It is safe to call even
// if the worktree no longer exists.
func (w *Worktree) Remove(ctx context.Context) error {
	_, _ = run(ctx, w.repo, "git", "worktree", "remove", "--force", w.Path)
	_, _ = run(ctx, w.repo, "git", "branch", "-D", w.Branch)
	return nil
}

func run(ctx context.Context, dir, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// hardenedGit is the config a worker's worktree runs git under, so a worker that
// plants hostile git config or hooks in its own checkout cannot turn a routine
// `git add`/`git diff` into command execution (the worktree is written by a
// model-driven worker, so its contents are untrusted). The edit engine already
// denies writes to `.git` paths (SBX-2); this neutralises the config that would
// matter even if one slipped through.
var hardenedGit = []string{
	"-c", "core.hooksPath=/dev/null",
	"-c", "core.fsmonitor=false",
	"-c", "diff.external=",
	"-c", "core.pager=cat",
	"-c", "core.sshCommand=false",
}

// git runs a hardened git subcommand inside the worktree.
func (w *Worktree) git(ctx context.Context, args ...string) (string, error) {
	full := append(append([]string{}, hardenedGit...), args...)
	return run(ctx, w.Path, "git", full...)
}
