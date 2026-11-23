package policy

import (
	"regexp"
	"strings"
)

// rawDestructivePatterns catch destructive things that are arguments rather than
// shell commands (SQL DDL), or whole-string shapes (fork bomb, writes to
// guardrail files). argv checks (destructiveArgv) handle the shell commands.
var rawDestructivePatterns = []struct {
	name string
	re   *regexp.Regexp
}{
	{"drop-data", regexp.MustCompile(`(?i)\bdrop\s+(table|database|schema)\b`)},
	{"truncate-data", regexp.MustCompile(`(?i)\btruncate\s+table\b`)},
	{"fork-bomb", regexp.MustCompile(`:\(\)\s*\{`)},
	{"guardrail-edit", regexp.MustCompile(`(?:>>?|\brm\b|\bmv\b|\bcp\b|\bchmod\b|\bchown\b|\btee\b|sed\s+-i).*(?:\.git/hooks|\.git/config|\.gravity/|policy\.yaml)`)},
}

// IsDestructive reports whether a command is destructive and the matched pattern
// (POL-4). It parses the command and checks each simple command's argv, so flag
// spellings and chaining cannot evade it; an unparseable command fails toward
// destructive. The classifier is deterministic and runs before the reviewer.
func IsDestructive(command string) (bool, string) {
	a := analyze(command)
	if !a.parseOK {
		return true, "unparseable" // fail toward destructive when we cannot reason
	}
	for _, argv := range a.argvs {
		if name, ok := destructiveArgv(stripEnvAndPath(argv)); ok {
			return true, name
		}
	}
	c := strings.TrimSpace(command)
	for _, p := range rawDestructivePatterns {
		if p.re.MatchString(c) {
			return true, p.name
		}
	}
	return false, ""
}

// destructiveArgv checks one normalised argv for a destructive command.
func destructiveArgv(argv []string) (string, bool) {
	if len(argv) == 0 {
		return "", false
	}
	cmd := argv[0]
	args := argv[1:]
	switch cmd {
	case "rm":
		if hasShortFlag(args, 'r') || hasShortFlag(args, 'R') || hasLongFlag(args, "recursive") {
			return "recursive-delete", true
		}
	case "git":
		if len(args) >= 1 {
			switch args[0] {
			case "push":
				rest := args[1:]
				if hasLongFlag(rest, "force") || hasShortFlag(rest, 'f') ||
					hasLongFlag(rest, "mirror") || hasLongFlag(rest, "delete") || hasPlusRefspec(rest) {
					return "force-push", true
				}
			case "reset":
				if hasLongFlag(args[1:], "hard") {
					return "git-hard-reset", true
				}
			case "branch":
				if hasShortFlag(args[1:], 'D') {
					return "git-branch-delete", true
				}
			case "clean":
				if hasShortFlag(args[1:], 'f') {
					return "git-clean", true
				}
			}
		}
	case "kill":
		if hasShortFlag(args, '9') || hasLongFlag(args, "KILL") || containsArg(args, "-KILL") || containsArg(args, "-s") {
			return "kill", true
		}
	case "killall", "pkill":
		return "kill", true
	case "mkfs", "shred":
		return "disk-write", true
	case "dd":
		for _, a := range args {
			if strings.HasPrefix(a, "if=") || strings.HasPrefix(a, "of=/dev/") {
				return "disk-write", true
			}
		}
	case "shutdown", "reboot", "halt", "poweroff":
		return "shutdown", true
	}
	return "", false
}

// hasShortFlag reports whether any arg is a short flag bundle containing letter.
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

func hasLongFlag(args []string, name string) bool {
	for _, a := range args {
		if a == "--"+name {
			return true
		}
	}
	return false
}

func containsArg(args []string, want string) bool {
	for _, a := range args {
		if a == want {
			return true
		}
	}
	return false
}

func hasPlusRefspec(args []string) bool {
	for _, a := range args {
		if strings.HasPrefix(a, "+") {
			return true
		}
	}
	return false
}

// readOnlyCommands are command names (or name+subcommand) treated as read-only
// for the plan-mode gate (§12.2). Commands that can write or execute — env,
// find, go build, git branch — are deliberately absent: a false "read-only" in
// plan mode would run a write, so this list is conservative.
var readOnlyCommands = [][]string{
	{"ls"}, {"cat"}, {"head"}, {"tail"}, {"grep"}, {"rg"}, {"pwd"}, {"echo"},
	{"wc"}, {"stat"}, {"which"}, {"tree"}, {"file"}, {"du"}, {"df"},
	{"git", "status"}, {"git", "diff"}, {"git", "log"}, {"git", "show"},
	{"go", "vet"}, {"go", "doc"},
}

// IsReadOnly reports whether a command is a single simple read-only command
// (plan-mode gate, §12.2). It is conservative: a chained, substituted,
// redirected or unknown command is not read-only, and a destructive one never is.
func IsReadOnly(command string) bool {
	a := analyze(command)
	if !a.parseOK || !a.simple || len(a.argvs) != 1 {
		return false
	}
	if d, _ := IsDestructive(command); d {
		return false
	}
	argv := stripEnvAndPath(a.argvs[0])
	for _, p := range readOnlyCommands {
		if matchTokens(argv, p) {
			return true
		}
	}
	return false
}
