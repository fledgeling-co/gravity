// Package git holds Gravity's git posture (PRD §9.4): Gravity does not touch git
// on its own (GIT-1); read-only git is always allowed (GIT-2); destructive or
// outward-facing git needs explicit confirmation and is refused headless unless a
// flag pre-authorises it (GIT-3); /commit is the one built-in commit path (GIT-4).
package git

import "strings"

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
var dangerousGitFlags = []string{"--output", "-o", "-O", "--ext-diff", "--textconv", "--exec", "--open-files-in-pager"}

// IsReadOnly reports whether a git command is read-only (GIT-2), by an allowlist
// of permitted forms per subcommand — not a denylist of mutating flags, which
// leaks (git branch <new>, git remote add, git config --unset).
func IsReadOnly(args []string) bool {
	if len(args) == 0 {
		return false
	}
	sub, rest := args[0], args[1:]
	if alwaysReadOnly[sub] {
		return !hasDangerousFlag(rest)
	}
	switch sub {
	case "branch", "tag":
		// read-only only as a listing: known listing flags, no positional
		return isListingFlags(rest)
	case "remote":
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
	for _, a := range args {
		for _, f := range dangerousGitFlags {
			if a == f || strings.HasPrefix(a, f+"=") {
				return true
			}
		}
	}
	return false
}

// IsDestructive reports whether a git command is destructive or outward-facing
// (GIT-3) and names the kind: push, force-push, branch/tag delete, hard reset,
// clean -f, a published-commit amend or an interactive rebase.
func IsDestructive(args []string) (bool, string) {
	if len(args) == 0 {
		return false, ""
	}
	switch args[0] {
	case "push":
		if hasAny(args[1:], "--force", "-f", "--force-with-lease", "--mirror", "--delete") {
			return true, "force-push"
		}
		return true, "push" // any push is outward-facing
	case "reset":
		if hasAny(args[1:], "--hard") {
			return true, "hard-reset"
		}
	case "branch":
		if hasAny(args[1:], "-D", "--delete") {
			return true, "branch-delete"
		}
	case "clean":
		if hasShortFlag(args[1:], 'f') {
			return true, "clean"
		}
	case "rebase":
		return true, "rebase"
	case "commit":
		if hasAny(args[1:], "--amend") {
			return true, "amend"
		}
	case "filter-branch", "reflog":
		return true, args[0]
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
	if len(args) > 0 {
		switch args[0] {
		case "commit", "add", "stage":
			return ClassCommit // only when the task asks (GIT-1)
		}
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
