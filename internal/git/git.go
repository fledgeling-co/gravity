// Package git holds Gravity's git posture (PRD §9.4): Gravity does not touch git
// on its own (GIT-1); read-only git is always allowed (GIT-2); destructive or
// outward-facing git needs explicit confirmation and is refused headless unless a
// flag pre-authorises it (GIT-3); /commit is the one built-in commit path (GIT-4).
package git

import (
	"strings"

	"github.com/fledgeling-co/gravity/internal/policy"
)

// Class is how a git command is gated.
type Class string

const (
	ClassReadOnly    Class = "read-only"   // always allowed (GIT-2)
	ClassCommit      Class = "commit"      // only when the task asks (GIT-1, GIT-4)
	ClassDestructive Class = "destructive" // needs confirmation / a flag (GIT-3)
	ClassOther       Class = "other"       // a mutating-but-local command, asks
)

// alwaysReadOnly subcommands are read-only whatever their positionals, but still
// reject flags that write a file or run a program.
var alwaysReadOnly = map[string]bool{
	"status": true, "diff": true, "log": true, "show": true, "blame": true,
	"shortlog": true, "cat-file": true, "describe": true, "rev-parse": true,
	"ls-files": true, "ls-tree": true, "reflog": false,
}

// dangerousGitFlags let a read-only-looking command write a file or run a program.
var dangerousGitFlags = []string{
	"--output", "-o", "-O", "--ext-diff", "--textconv", "--exec",
	"--open-files-in-pager", "--pager", "--paginate", "-p",
}

// dangerousConfigFlags let `git config` read arbitrary files or mutate config.
var dangerousConfigFlags = []string{
	"-f", "--file", "--blob", "--unset", "--unset-all", "--replace-all",
	"--add", "--remove-section", "--rename-section", "-e", "--edit",
}

// gitSubcommand skips git's global flags (e.g. -C dir, -c k=v, --git-dir=...)
// and returns the leading global flags, the subcommand, and the subcommand's
// remaining arguments so flags ahead of the subcommand cannot evade checks.
func gitSubcommand(args []string) (globals []string, sub string, rest []string) {
	takesValue := map[string]bool{
		"-C": true, "-c": true, "--git-dir": true, "--work-tree": true,
		"--namespace": true, "--super-prefix": true, "--config-env": true,
		"--attr-source": true, "--exec-path": true,
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") {
			return args[:i], a, args[i+1:]
		}
		if a == "--" {
			if i+1 < len(args) {
				return args[:i], args[i+1], args[i+2:]
			}
			return args[:i], "", nil
		}
		if takesValue[a] {
			i++ // skip the option's value token
		}
	}
	return args, "", nil
}

// hasDangerousGlobalFlag reports whether any global git flag preceding the
// subcommand injects config, hooks, pagers, or alternate git/exec paths.
func hasDangerousGlobalFlag(globals []string) bool {
	for _, a := range globals {
		switch {
		case a == "-c" || strings.HasPrefix(a, "-c"):
			return true
		case a == "-p" || a == "--paginate":
			return true
		case a == "--config-env" || strings.HasPrefix(a, "--config-env="):
			return true
		case a == "--exec-path" || strings.HasPrefix(a, "--exec-path="):
			return true
		case a == "--attr-source" || strings.HasPrefix(a, "--attr-source="):
			return true
		case a == "--git-dir" || strings.HasPrefix(a, "--git-dir="):
			return true
		case a == "--work-tree" || strings.HasPrefix(a, "--work-tree="):
			return true
		}
	}
	return false
}

// formatGitCommand renders `git <args...>` with POSIX single-quoting so it can
// be evaluated by the authoritative policy classifier without ambiguity.
func formatGitCommand(args []string) string {
	var b strings.Builder
	b.WriteString("git")
	for _, a := range args {
		b.WriteByte(' ')
		if a != "" && !strings.ContainsAny(a, " \t\r\n'\"\\$`|&;<>()*?[]{}!#~") {
			b.WriteString(a)
			continue
		}
		b.WriteByte('\'')
		b.WriteString(strings.ReplaceAll(a, "'", `'\''`))
		b.WriteByte('\'')
	}
	return b.String()
}

// IsReadOnly reports whether a git command is read-only (GIT-2), by an allowlist
// of permitted forms per subcommand — not a denylist of mutating flags, which
// leaks (git branch <new>, git remote add, git config --unset).
func IsReadOnly(args []string) bool {
	if len(args) == 0 {
		return false
	}
	if d, _ := IsDestructive(args); d {
		return false
	}
	globals, sub, rest := gitSubcommand(args)
	if sub == "" || hasDangerousGlobalFlag(globals) {
		return false
	}
	if alwaysReadOnly[sub] {
		return !hasDangerousFlag(rest)
	}
	switch sub {
	case "branch", "tag":
		// read-only only as a listing: known listing flags, no positional
		return isListingFlags(rest)
	case "remote":
		if hasDangerousFlag(rest) {
			return false
		}
		if len(rest) == 0 {
			return true
		}
		switch rest[0] {
		case "show":
			// `remote show` contacts the remote unless -n
			return hasAny(rest[1:], "-n")
		case "get-url":
			return true
		}
		return onlyFlags(rest, "-v", "--verbose")
	case "config":
		if hasDangerousFlag(rest) || hasFlagWithPrefix(rest, dangerousConfigFlags) {
			return false
		}
		return hasAny(rest, "--get", "--get-all", "--list", "-l", "--get-regexp", "--get-urlmatch")
	}
	return false
}

// listFlags are the branch/tag flags that keep the command a listing.
var listFlags = map[string]bool{
	"-a": true, "-r": true, "-l": true, "--list": true, "-v": true, "-vv": true,
	"--all": true, "--remotes": true, "--show-current": true, "--column": true,
	"--no-column": true, "-i": true, "--ignore-case": true, "-n": true,
}

var listPrefixFlags = []string{"--contains", "--no-contains", "--merged", "--no-merged", "--sort", "--format", "--points-at", "--color"}

// isListingFlags reports whether every arg is a known listing flag (no positional
// and no unknown flag), so a mutation like `git branch --edit-description` or a
// positional `git branch <new>` is not read-only.
func isListingFlags(args []string) bool {
	for _, a := range args {
		if !strings.HasPrefix(a, "-") {
			return false // a positional creates/renames
		}
		if listFlags[a] {
			continue
		}
		ok := false
		for _, p := range listPrefixFlags {
			if a == p || strings.HasPrefix(a, p+"=") {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

func onlyFlags(args []string, allowed ...string) bool {
	for _, a := range args {
		ok := false
		for _, f := range allowed {
			if a == f {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	return true
}

func hasDangerousFlag(args []string) bool {
	return hasFlagWithPrefix(args, dangerousGitFlags)
}

func hasFlagWithPrefix(args []string, flags []string) bool {
	for _, a := range args {
		for _, f := range flags {
			if a == f || strings.HasPrefix(a, f+"=") {
				return true
			}
		}
	}
	return false
}

// IsDestructive reports whether a git command is destructive or outward-facing
// (GIT-3) and names the kind: push, force-push, branch/tag delete, hard reset,
// clean -f/--force, a published-commit amend, rebase, filter-branch, or reflog.
// It delegates to the authoritative policy classifier first so destructive
// detection stays aligned across packages, then enforces GIT-3 outward-facing
// and subcommand-specific rules after skipping global flags.
func IsDestructive(args []string) (bool, string) {
	if len(args) == 0 {
		return false, ""
	}
	if d, kind := policy.IsDestructive(formatGitCommand(args)); d {
		return true, kind
	}
	_, sub, rest := gitSubcommand(args)
	switch sub {
	case "push":
		if hasAny(rest, "--force", "-f", "--force-with-lease", "--mirror", "--delete") ||
			hasShortFlag(rest, 'f') || hasFlagPrefix(rest, "--force") || hasFlagPrefix(rest, "--delete") {
			return true, "force-push"
		}
		return true, "push" // any push is outward-facing
	case "reset":
		if hasAny(rest, "--hard") {
			return true, "hard-reset"
		}
	case "branch":
		if hasShortFlag(rest, 'D') || hasShortFlag(rest, 'd') || hasFlagPrefix(rest, "--delete") {
			return true, "branch-delete"
		}
	case "tag":
		if hasShortFlag(rest, 'd') || hasFlagPrefix(rest, "--delete") {
			return true, "tag-delete"
		}
	case "clean":
		if hasShortFlag(rest, 'f') || hasFlagPrefix(rest, "--force") {
			return true, "clean"
		}
	case "rebase":
		return true, "rebase"
	case "commit":
		if hasAny(rest, "--amend") {
			return true, "amend"
		}
	case "filter-branch", "reflog":
		return true, sub
	}
	return false, ""
}

// Classify returns how a git command is gated (GIT-1/2/3).
func Classify(args []string) Class {
	if d, _ := IsDestructive(args); d {
		return ClassDestructive
	}
	if IsReadOnly(args) {
		return ClassReadOnly
	}
	_, sub, _ := gitSubcommand(args)
	switch sub {
	case "commit", "add", "stage":
		return ClassCommit // only when the task asks (GIT-1)
	}
	return ClassOther
}

func hasAny(args []string, flags ...string) bool {
	for _, a := range args {
		for _, f := range flags {
			if a == f {
				return true
			}
		}
	}
	return false
}

func hasFlagPrefix(args []string, flag string) bool {
	for _, a := range args {
		if a == flag || strings.HasPrefix(a, flag+"=") || strings.HasPrefix(a, flag+"-") {
			return true
		}
	}
	return false
}

func hasShortFlag(args []string, letter byte) bool {
	for _, a := range args {
		if len(a) >= 2 && a[0] == '-' && a[1] != '-' {
			for i := 1; i < len(a); i++ {
				if a[i] == letter {
					return true
				}
			}
		}
	}
	return false
}
