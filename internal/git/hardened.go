package git

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"strings"
)

// Hardened git invocation helpers shared by both session worktrees
// (internal/git/worktree.go) and subagent worker worktrees
// (internal/agents/worktree.go).
//
// Untrusted repositories may configure malicious core.hooksPath,
// core.fsmonitor, core.sshCommand, diff.external, core.attributesFile, or
// filter.<name>.{clean,smudge,process} drivers in `.git/config`. Running host
// git operations through these helpers isolates system/global config and
// neutralises every repo-defined hook and filter driver before execution.

var hardenedGitBaseFlags = []string{
	"-c", "core.hooksPath=/dev/null",
	"-c", "core.fsmonitor=false",
	"-c", "diff.external=",
	"-c", "core.pager=cat",
	"-c", "core.sshCommand=false",
	"-c", "core.attributesFile=/dev/null",
}

// HardenedGitFlags returns a fresh slice of `-c` overrides that neutralise
// repo-defined hooks, fsmonitor, external diff drivers, pagers, SSH commands,
// and attribute files.
func HardenedGitFlags() []string {
	out := make([]string, len(hardenedGitBaseFlags))
	copy(out, hardenedGitBaseFlags)
	return out
}

// IsolatedGitEnv returns an environment slice for hardened git invocations:
// non-interactive prompts disabled, system and global git config/attributes
// excluded, and attribute lookups pinned to the committed HEAD tree where
// supported (git >= 2.40).
func IsolatedGitEnv() []string {
	return append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_ATTR_NOSYSTEM=1",
		"GIT_ATTR_SOURCE=HEAD",
	)
}

// FilterOverridesForRepo enumerates every `filter.<name>.*` driver configured
// in repoDir under isolated git config and returns `-c` flags that blank its
// clean/smudge/process commands and clear required. Safe to run even after a
// worktree directory has been deleted, as long as repoDir still exists.
func FilterOverridesForRepo(ctx context.Context, repoDir string) []string {
	args := []string{"-C", repoDir}
	args = append(args, hardenedGitBaseFlags...)
	args = append(args, "config", "--name-only", "--get-regexp", `^filter\.`)
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Env = IsolatedGitEnv()
	out, _ := cmd.CombinedOutput()
	return parseFilterOverrideFlags(string(out))
}

// FilterOverridesPinned enumerates every `filter.<name>.*` driver visible for
// an explicitly pinned gitDir/workTree pair and returns `-c` flags that blank
// each driver.
func FilterOverridesPinned(ctx context.Context, gitDir, workTree string) []string {
	args := []string{"--git-dir=" + gitDir, "--work-tree=" + workTree}
	args = append(args, hardenedGitBaseFlags...)
	args = append(args, "config", "--name-only", "--get-regexp", `^filter\.`)
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = workTree
	cmd.Env = IsolatedGitEnv()
	out, _ := cmd.CombinedOutput()
	return parseFilterOverrideFlags(string(out))
}

func parseFilterOverrideFlags(raw string) []string {
	seen := map[string]bool{}
	var flags []string
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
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
			"-c", "filter."+name+".required=false",
		)
	}
	return flags
}

// RunHardenedGit runs git in dir with full hook, fsmonitor, config, and filter
// isolation, returning combined stdout+stderr.
func RunHardenedGit(ctx context.Context, dir string, args ...string) (string, error) {
	return RunHardenedGitWithStdin(ctx, dir, nil, args...)
}

// RunHardenedGitWithStdin runs git in dir with optional stdin and full hook,
// fsmonitor, config, and filter isolation, returning combined stdout+stderr.
func RunHardenedGitWithStdin(ctx context.Context, dir string, stdin io.Reader, args ...string) (string, error) {
	full := make([]string, 0, 2+len(hardenedGitBaseFlags)+len(args)+8)
	full = append(full, "-C", dir)
	full = append(full, hardenedGitBaseFlags...)
	full = append(full, FilterOverridesForRepo(ctx, dir)...)
	full = append(full, args...)

	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Env = IsolatedGitEnv()
	if stdin != nil {
		cmd.Stdin = stdin
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	return out.String(), err
}

// RunHardenedGitStdout runs git in dir with full isolation and returns stdout only.
func RunHardenedGitStdout(ctx context.Context, dir string, args ...string) (string, error) {
	full := make([]string, 0, 2+len(hardenedGitBaseFlags)+len(args)+8)
	full = append(full, "-C", dir)
	full = append(full, hardenedGitBaseFlags...)
	full = append(full, FilterOverridesForRepo(ctx, dir)...)
	full = append(full, args...)

	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Env = IsolatedGitEnv()
	out, err := cmd.Output()
	return string(out), err
}

// RunHardenedGitPinned runs git with explicitly pinned --git-dir and
// --work-tree (so a modified `.git` file inside an untrusted worktree cannot
// redirect git), plus full hook, fsmonitor, config, and filter isolation.
func RunHardenedGitPinned(ctx context.Context, gitDir, workTree string, args ...string) (string, error) {
	full := make([]string, 0, 2+len(hardenedGitBaseFlags)+len(args)+8)
	full = append(full, "--git-dir="+gitDir, "--work-tree="+workTree)
	full = append(full, hardenedGitBaseFlags...)
	full = append(full, FilterOverridesPinned(ctx, gitDir, workTree)...)
	full = append(full, args...)

	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Dir = workTree
	cmd.Env = IsolatedGitEnv()
	out, err := cmd.CombinedOutput()
	return string(out), err
}
