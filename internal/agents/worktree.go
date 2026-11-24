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
	gitDir string // the worktree's git dir, resolved once at creation (trusted)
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
	// Resolve the git dir ONCE, now, while the worktree is still trusted (before
	// any worker write). Later calls pin it explicitly rather than re-reading the
	// worktree's `.git` file, which a worker could rewrite to redirect git.
	gd, err := run(ctx, abs, "git", "rev-parse", "--absolute-git-dir")
	if err != nil {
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

// hardenedGit is the config a worker's worktree runs git under. A worker's
// worktree is written by a model-driven worker, so its contents are untrusted.
// Two layers protect the routine `git add`/`git diff`:
//
//  1. isolateEnv strips system and global git config and attributes from the
//     environment, so no user-level or machine-level config (and no planted
//     global filter/hook) is in scope at all.
//  2. these -c overrides neutralise the per-repo config that git worktrees share,
//     covering hooks, fsmonitor, external diff/pager, ssh and attribute files.
//
// An in-tree `.gitattributes` cannot trigger a clean/smudge filter: the filter
// *command* must be defined in git config, which (1) and (2) deny, which the edit
// engine refuses to write (SBX-2 denies any `.git` path), and which cannot be set
// by a worker that has no git of its own. git() pins --git-dir/--work-tree from
// the values resolved at creation, so a rewritten `.git` file cannot redirect
// git, and neutralises every filter driver still visible in config.
var hardenedGit = []string{
	"-c", "core.hooksPath=/dev/null",
	"-c", "core.fsmonitor=false",
	"-c", "diff.external=",
	"-c", "core.pager=cat",
	"-c", "core.sshCommand=false",
	"-c", "core.attributesFile=/dev/null",
}

// isolateEnv is the environment for a worktree git call: no system config, an
// empty global config, and no system attributes, so only the repo config (itself
// neutralised by hardenedGit and filterOverrides) is in scope. GIT_ATTR_SOURCE
// pins attribute lookups to the trusted committed tree where the git version
// supports it (≥2.40); it is ignored, harmlessly, by older gits, which the
// filter overrides cover regardless.
func isolateEnv() []string {
	return append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_ATTR_NOSYSTEM=1",
		"GIT_ATTR_SOURCE=HEAD",
	)
}

// filterOverrides enumerates every filter.<name> driver visible in the isolated
// config and returns -c flags that blank its clean/smudge/process and clear
// required, so no attribute mapping can invoke one. This is version-independent
// and does not touch the repo on disk.
func (w *Worktree) filterOverrides(ctx context.Context) []string {
	cmd := exec.CommandContext(ctx, "git",
		"--git-dir="+w.gitDir, "--work-tree="+w.Path,
		"config", "--name-only", "--get-regexp", `^filter\.`)
	cmd.Dir = w.Path
	cmd.Env = isolateEnv()
	out, _ := cmd.CombinedOutput()
	seen := map[string]bool{}
	var flags []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		parts := strings.Split(strings.TrimSpace(line), ".")
		if len(parts) < 3 || parts[0] != "filter" {
			continue
		}
		name := strings.Join(parts[1:len(parts)-1], ".")
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		flags = append(flags,
			"-c", "filter."+name+".clean=",
			"-c", "filter."+name+".smudge=",
			"-c", "filter."+name+".process=",
			"-c", "filter."+name+".required=false")
	}
	return flags
}

// git runs a hardened, config-isolated git subcommand against the worktree, with
// the git dir and work tree pinned to the values resolved at creation so a
// rewritten `.git` file cannot redirect it, and every filter driver neutralised.
func (w *Worktree) git(ctx context.Context, args ...string) (string, error) {
	head := []string{"--git-dir=" + w.gitDir, "--work-tree=" + w.Path}
	head = append(head, hardenedGit...)
	head = append(head, w.filterOverrides(ctx)...)
	full := append(head, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = w.Path
	cmd.Env = isolateEnv()
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// WorkingDiff returns dir's working-tree changes for a read-only review (VER-2):
// the tracked changes against HEAD plus the names of untracked files. It runs git
// with the hardened config and isolated environment (isolateEnv + hardenedGit) so
// an untrusted working tree cannot inject a diff driver, attribute source or
// config, and it NEVER mutates the index. An empty result means no changes.
func WorkingDiff(ctx context.Context, dir string) (string, error) {
	diff := func(args ...string) (string, error) {
		full := append(append([]string{}, hardenedGit...), args...)
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, full...)...)
		cmd.Env = isolateEnv()
		out, err := cmd.Output()
		return string(out), err
	}
	tracked, err := diff("diff", "--no-ext-diff", "--no-textconv", "HEAD")
	if err != nil {
		return "", err
	}
	others, _ := diff("ls-files", "--others", "--exclude-standard")
	out := tracked
	if strings.TrimSpace(others) != "" {
		out += "\n--- untracked files ---\n" + others
	}
	return out, nil
}
