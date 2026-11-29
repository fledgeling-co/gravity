package agents

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/fledgeling-co/gravity/internal/git"
)

// Worktree is a worker subagent's isolated checkout (AGENT-4). A worker writes
// only here; the parent reviews the returned diff and applies or rejects it. The
// feature is off by default — a worker is created only when the caller opts in.

// Worktree is a git worktree a worker owns.
type Worktree struct {
	repo   string // the parent repository root
	Path   string // the worktree directory
	Branch string // the worktree's branch
	gitDir string // the worktree's git dir, resolved once at creation (trusted)
}

// NewWorktree creates a worktree at dir on a new branch off HEAD (AGENT-4). The
// repo must be a git work tree. The caller removes it with Remove.
func NewWorktree(ctx context.Context, repo, dir, branch string) (*Worktree, error) {
	if strings.TrimSpace(branch) == "" {
		return nil, fmt.Errorf("a worker worktree needs a branch name")
	}
	if err := git.ValidateGitRef(branch); err != nil {
		return nil, fmt.Errorf("invalid worktree branch: %w", err)
	}
	if strings.TrimSpace(dir) == "" || strings.HasPrefix(dir, "-") || strings.ContainsRune(dir, '\x00') {
		return nil, fmt.Errorf("invalid worktree directory %q", dir)
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve worktree directory: %w", err)
	}
	if _, err := git.RunHardenedGit(ctx, repo, "rev-parse", "--is-inside-work-tree"); err != nil {
		return nil, fmt.Errorf("%s is not a git work tree: %w", repo, err)
	}
	if out, err := git.RunHardenedGit(ctx, repo, "worktree", "add", "-b", branch, "--", abs, "HEAD"); err != nil {
		return nil, fmt.Errorf("create worktree: %w: %s", err, strings.TrimSpace(out))
	}
	// Resolve the git dir ONCE, now, while the worktree is still trusted (before
	// any worker write). Later calls pin it explicitly rather than re-reading the
	// worktree's `.git` file, which a worker could rewrite to redirect git.
	gd, err := git.RunHardenedGit(ctx, abs, "rev-parse", "--absolute-git-dir")
	if err != nil {
		_, _ = git.RunHardenedGit(ctx, repo, "worktree", "remove", "--force", "--", abs)
		_, _ = git.RunHardenedGit(ctx, repo, "branch", "-D", "--", branch)
		return nil, fmt.Errorf("resolve worktree git dir: %w", err)
	}
	gitDir := strings.TrimSpace(gd)
	return &Worktree{repo: repo, Path: abs, Branch: branch, gitDir: gitDir}, nil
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
// Runs with hardened git flags, isolated env, and repo-scoped filter overrides
// so it stays safe even after Remove has deleted w.Path/w.gitDir.
func (w *Worktree) Apply(ctx context.Context, patch string) error {
	if strings.TrimSpace(patch) == "" {
		return nil
	}
	out, err := git.RunHardenedGitWithStdin(ctx, w.repo, strings.NewReader(patch), "apply", "--index", "-")
	if err != nil {
		return fmt.Errorf("apply worker patch: %w: %s", err, strings.TrimSpace(out))
	}
	return nil
}

// Remove deletes the worktree and its branch (AGENT-4), returning any errors
// encountered rather than silently swallowing them.
func (w *Worktree) Remove(ctx context.Context) error {
	var errs []error
	if strings.TrimSpace(w.Path) == "" || strings.HasPrefix(w.Path, "-") {
		errs = append(errs, fmt.Errorf("invalid worktree path %q", w.Path))
	} else if out, err := git.RunHardenedGit(ctx, w.repo, "worktree", "remove", "--force", "--", w.Path); err != nil {
		errs = append(errs, fmt.Errorf("remove worktree %q: %w: %s", w.Path, err, strings.TrimSpace(out)))
	}
	if strings.TrimSpace(w.Branch) == "" {
		errs = append(errs, fmt.Errorf("invalid worktree branch %q", w.Branch))
	} else if err := git.ValidateGitRef(w.Branch); err != nil {
		errs = append(errs, fmt.Errorf("invalid worktree branch %q: %w", w.Branch, err))
	} else if out, err := git.RunHardenedGit(ctx, w.repo, "branch", "-D", "--", w.Branch); err != nil {
		errs = append(errs, fmt.Errorf("delete worktree branch %q: %w: %s", w.Branch, err, strings.TrimSpace(out)))
	}
	return errors.Join(errs...)
}

// git runs a hardened, config-isolated git subcommand against the worktree, with
// the git dir and work tree pinned to the values resolved at creation so a
// rewritten `.git` file cannot redirect it, and every filter driver neutralised.
func (w *Worktree) git(ctx context.Context, args ...string) (string, error) {
	return git.RunHardenedGitPinned(ctx, w.gitDir, w.Path, args...)
}

// WorkingDiff returns dir's working-tree changes for a read-only review (VER-2):
// the tracked changes against HEAD plus the names of untracked files. It runs git
// with the hardened config and isolated environment so an untrusted working tree
// cannot inject a diff driver, attribute source or config, and it NEVER mutates
// the index. An empty result means no changes.
func WorkingDiff(ctx context.Context, dir string) (string, error) {
	tracked, err := git.RunHardenedGitStdout(ctx, dir, "diff", "--no-ext-diff", "--no-textconv", "HEAD")
	if err != nil {
		return "", err
	}
	others, _ := git.RunHardenedGitStdout(ctx, dir, "ls-files", "--others", "--exclude-standard")
	out := tracked
	if strings.TrimSpace(others) != "" {
		out += "\n--- untracked files ---\n" + others
	}
	return out, nil
}
