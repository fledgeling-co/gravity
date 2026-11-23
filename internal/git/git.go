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

var readOnlySubcommands = map[string]bool{
	"status": true, "diff": true, "log": true, "show": true, "blame": true,
	"branch": true, "remote": true, "describe": true, "rev-parse": true,
	"ls-files": true, "shortlog": true, "cat-file": true, "config": true, "tag": true,
}

// IsReadOnly reports whether a git subcommand is read-only (GIT-2). `branch` and
// `tag` are read-only only without a mutating flag, handled by IsDestructive.
func IsReadOnly(args []string) bool {
	if len(args) == 0 {
		return false
	}
	return readOnlySubcommands[args[0]] && !mutatesReadonlyLooking(args)
}

// mutatesReadonlyLooking catches a flag that turns a read-only-looking command
// into a mutation (git branch -D, git tag -d, git config --global x y).
func mutatesReadonlyLooking(args []string) bool {
	switch args[0] {
	case "branch":
		return hasAny(args[1:], "-d", "-D", "--delete", "-m", "-M", "--move", "-c", "-C")
	case "tag":
		return hasAny(args[1:], "-d", "--delete", "-f", "--force")
	case "config":
		// a config read has one key; a write has a key and a value (len > 2 non-flag)
		nonFlag := 0
		for _, a := range args[1:] {
			if !strings.HasPrefix(a, "-") {
				nonFlag++
			}
		}
		return nonFlag >= 2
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
