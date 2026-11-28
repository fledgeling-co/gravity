package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/git"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/session"
)

// Wave 2C `gty worktree` CLI (`list | remove | prune`, PRD v2 GIT-5).

// cmdWorktree handles `gty worktree list|remove|prune` against the current
// working directory and git.DefaultWorktreeRoot().
func cmdWorktree(inv cli.Invocation, w io.Writer) int {
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty worktree:", err)
		return outcome.ExitError
	}
	return cmdWorktreeIn(context.Background(), cwd, git.DefaultWorktreeRoot(), inv, w, os.Stderr)
}

// cmdWorktreeIn executes `gty worktree <subcommand>` against an explicit repo
// directory, managed worktree base directory, and output streams (for tests).
func cmdWorktreeIn(ctx context.Context, repoDir, baseDir string, inv cli.Invocation, w, errW io.Writer) int {
	switch inv.Command {
	case "list", "":
		return cmdWorktreeList(ctx, repoDir, baseDir, w, errW)
	case "remove":
		return cmdWorktreeRemove(ctx, repoDir, baseDir, inv, w, errW)
	case "prune":
		return cmdWorktreePrune(ctx, repoDir, baseDir, w, errW)
	default:
		fmt.Fprintf(errW, "gty worktree: unknown subcommand %q (use list, remove, or prune)\n", inv.Command)
		return outcome.ExitUsage
	}
}

func cmdWorktreeList(ctx context.Context, repoDir, baseDir string, w, errW io.Writer) int {
	list, err := git.ListSessionWorktreesIn(ctx, repoDir, baseDir)
	if err != nil {
		fmt.Fprintln(errW, "gty worktree:", err)
		return outcome.ExitError
	}
	if len(list) == 0 {
		fmt.Fprintln(w, "no managed worktrees for this repository")
		return outcome.ExitDone
	}
	for _, wt := range list {
		branch := session.SanitizeWindowTitle(wt.Branch)
		if branch == "" {
			branch = "(detached)"
		}
		state := "clean"
		switch {
		case wt.Prunable:
			state = "prunable"
		case !wt.Status.Clean:
			state = fmt.Sprintf("dirty (%d changed)", wt.Status.ChangedFiles)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n",
			session.SanitizeWindowTitle(wt.Name),
			branch,
			state,
			session.SanitizePath(wt.Path))
	}
	return outcome.ExitDone
}

func cmdWorktreeRemove(ctx context.Context, repoDir, baseDir string, inv cli.Invocation, w, errW io.Writer) int {
	if len(inv.Positionals) == 0 {
		fmt.Fprintln(errW, "gty worktree remove: needs a worktree name or path")
		return outcome.ExitUsage
	}
	target := strings.TrimSpace(inv.Positionals[0])
	force := inv.Bools["force"]
	if err := git.RemoveSessionWorktreeIn(ctx, repoDir, baseDir, target, force); err != nil {
		fmt.Fprintln(errW, "gty worktree:", err)
		return outcome.ExitError
	}
	fmt.Fprintf(w, "removed worktree %s\n", session.SanitizePath(target))
	return outcome.ExitDone
}

func cmdWorktreePrune(ctx context.Context, repoDir, baseDir string, w, errW io.Writer) int {
	pruned, err := git.PruneSessionWorktreesIn(ctx, repoDir, baseDir)
	if err != nil {
		fmt.Fprintln(errW, "gty worktree:", err)
		return outcome.ExitError
	}
	if len(pruned) == 0 {
		fmt.Fprintln(w, "nothing to prune")
		return outcome.ExitDone
	}
	sanitized := make([]string, len(pruned))
	for i, name := range pruned {
		sanitized[i] = session.SanitizePath(name)
	}
	fmt.Fprintf(w, "pruned %d worktree(s): %s\n", len(pruned), strings.Join(sanitized, ", "))
	return outcome.ExitDone
}
