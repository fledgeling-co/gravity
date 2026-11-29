package policy

import (
	"regexp"
	"strings"
)

// rawDestructivePatterns run over the whole command string as the primary safety
// net (POL-4): they catch a destructive command however it is wrapped — inside
// `sh -c`, `xargs`, `nice`, a pipe — because the substring is still present. The
// argv checks below add precision; this backstop closes the wrapper bypasses.
var rawDestructivePatterns = []struct {
	name string
	re   *regexp.Regexp
}{
	{"recursive-delete", regexp.MustCompile(`\brm\b[^|;&\n]*?(\s-\S*[rR]\S*|\s--recursive)`)},
	{"force-push", regexp.MustCompile(`\bgit\b[^|;&\n]*?\bpush\b[^|;&\n]*?(--force|--mirror|--delete|\s-[fd]\b|\s:\S|\s\+\S)`)},
	{"git-hard-reset", regexp.MustCompile(`\bgit\b[^|;&\n]*?\breset\b[^|;&\n]*--hard\b`)},
	{"git-branch-delete", regexp.MustCompile(`\bgit\b[^|;&\n]*?\bbranch\b[^|;&\n]*\s(-[dDf]\b|--delete\b|--force\b)`)},
	{"git-clean", regexp.MustCompile(`\bgit\b[^|;&\n]*?\bclean\b[^|;&\n]*(\s-\S*f|--force\b)`)},
	{"git-rebase", regexp.MustCompile(`\bgit\b[^|;&\n]*?\brebase\b`)},
	{"git-amend", regexp.MustCompile(`\bgit\b[^|;&\n]*?\bcommit\b[^|;&\n]*--amend\b`)},
	{"git-stash-drop", regexp.MustCompile(`\bgit\b[^|;&\n]*?\bstash\b[^|;&\n]*?\b(drop|clear)\b`)},
	{"git-tag-delete", regexp.MustCompile(`\bgit\b[^|;&\n]*?\btag\b[^|;&\n]*\s(-d\b|--delete\b)`)},
	{"git-reflog", regexp.MustCompile(`\bgit\b[^|;&\n]*?\breflog\b[^|;&\n]*?\b(expire|delete)\b`)},
	{"git-worktree-remove", regexp.MustCompile(`\bgit\b[^|;&\n]*?\bworktree\b[^|;&\n]*?\bremove\b[^|;&\n]*(\s-\S*f|--force\b)`)},
	{"git-rewrite-history", regexp.MustCompile(`\bgit\b[^|;&\n]*?\b(filter-branch|filter-repo)\b|\bgit-filter-repo\b`)},
	{"drop-data", regexp.MustCompile(`(?i)\bdrop\s+(table|database|schema)\b`)},
	{"truncate-data", regexp.MustCompile(`(?i)\btruncate\s+table\b`)},
	{"process-kill", regexp.MustCompile(`\b(kill|killall|pkill)\b`)},
	{"disk-write", regexp.MustCompile(`\bmkfs\b|\bdd\b[^|;&\n]*\b(if|of)=|\bshred\b`)},
	{"shutdown", regexp.MustCompile(`\b(shutdown|reboot|halt|poweroff)\b`)},
	{"fork-bomb", regexp.MustCompile(`:\(\)\s*\{`)},
	{"guardrail-edit", regexp.MustCompile(`(?i)(?:>>?|\brm\b|\bmv\b|\bcp\b|\bchmod\b|\bchown\b|\btee\b|\bln\b|\btouch\b|\btruncate\b|sed\s+-i).*(?:(?:^|[/\s"'])\.git(?:/|\s|"|'|$)|(?:^|[/\s"'])\.gravity(?:/|\s|"|'|$)|(?:^|[/\s"'])\.mcp\.json\b|(?:^|[/\s"'])policy\.(?:yaml|json)\b)`)},
}

func rawDestructive(command string) (string, bool) {
	c := strings.TrimSpace(command)
	for _, p := range rawDestructivePatterns {
		if p.re.MatchString(c) {
			return p.name, true
		}
	}
	return "", false
}

// IsDestructive reports whether a command is destructive and the matched pattern
// (POL-4, POL-7). It delegates to IsDestructiveCompound so every caller shares
// the same wrapper/shell/heredoc/escape/guardrail AST precision.
func IsDestructive(command string) (bool, string) {
	return IsDestructiveCompound(command)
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
		if hasShortFlag(args, 'r') || hasShortFlag(args, 'R') || hasLongFlagPrefix(args, "recursive") {
			return "recursive-delete", true
		}
	case "git":
		sub, rest := gitSubcommand(args)
		switch sub {
		case "push":
			if hasLongFlagPrefix(rest, "force") || hasShortFlag(rest, 'f') ||
				hasLongFlag(rest, "mirror") || hasLongFlagPrefix(rest, "delete") || hasShortFlag(rest, 'd') ||
				hasPlusRefspec(rest) || hasColonRefspec(rest) {
				return "force-push", true
			}
		case "reset":
			if hasLongFlag(rest, "hard") {
				return "git-hard-reset", true
			}
		case "branch":
			if hasShortFlag(rest, 'D') || hasShortFlag(rest, 'd') || hasShortFlag(rest, 'f') ||
				hasLongFlagPrefix(rest, "delete") || hasLongFlagPrefix(rest, "force") {
				return "git-branch-delete", true
			}
		case "clean":
			if hasShortFlag(rest, 'f') || hasLongFlagPrefix(rest, "force") {
				return "git-clean", true
			}
		case "rebase":
			return "git-rebase", true
		case "commit":
			if hasLongFlag(rest, "amend") {
				return "git-amend", true
			}
		case "stash":
			action := firstPositional(rest)
			if action == "drop" || action == "clear" {
				return "git-stash-drop", true
			}
		case "tag":
			if hasShortFlag(rest, 'd') || hasLongFlagPrefix(rest, "delete") {
				return "git-tag-delete", true
			}
		case "reflog":
			action := firstPositional(rest)
			if action == "expire" || action == "delete" {
				return "git-reflog", true
			}
		case "worktree":
			action, wtRest := firstPositionalAndRest(rest)
			if action == "remove" && (hasShortFlag(wtRest, 'f') || hasLongFlagPrefix(wtRest, "force")) {
				return "git-worktree-remove", true
			}
		case "filter-branch", "filter-repo":
			return "git-rewrite-history", true
		}
	case "git-filter-repo":
		return "git-rewrite-history", true
	case "kill", "killall", "pkill":
		return "process-kill", true // any process kill needs approval (POL-4)
	case "mkfs", "shred":
		return "disk-write", true
	case "dd":
		for _, a := range args {
			if strings.HasPrefix(a, "if=") || strings.HasPrefix(a, "of=") {
				return "disk-write", true
			}
		}
	case "shutdown", "reboot", "halt", "poweroff":
		return "shutdown", true
	}
	return "", false
}

// destructiveDynamicArgv fails closed when a command whose destructiveness
// depends on flags or subcommands receives dynamic/non-literal arguments (e.g.
// `FLAGS=-rf; rm $FLAGS .`, `git $SUB --force`, `git push $FLAGS`, `dd $ARGS`),
// without falsely flagging benign variable args on commands like `echo $!`.
func destructiveDynamicArgv(argv []string) (string, bool) {
	if len(argv) == 0 {
		return "", false
	}
	switch argv[0] {
	case "rm", "dd":
		return "dynamic-destructive-args", true
	case "git":
		sub, _ := gitSubcommand(argv[1:])
		switch sub {
		case "", "push", "reset", "branch", "clean", "commit", "stash", "tag", "reflog", "worktree":
			return "dynamic-destructive-args", true
		}
	}
	return "", false
}

func firstPositional(args []string) string {
	pos, _ := firstPositionalAndRest(args)
	return pos
}

func firstPositionalAndRest(args []string) (string, []string) {
	for i, a := range args {
		if a == "--" {
			if i+1 < len(args) {
				return args[i+1], args[i+2:]
			}
			return "", nil
		}
		if !strings.HasPrefix(a, "-") {
			return a, args[i+1:]
		}
	}
	return "", nil
}

// gitSubcommand skips git's global flags (e.g. -C dir, -c k=v, --git-dir=...)
// and returns the git subcommand plus its remaining arguments so flags ahead of
// the subcommand cannot evade destructive or sandbox-crossing checks.
func gitSubcommand(args []string) (string, []string) {
	takesValue := map[string]bool{
		"-C": true, "-c": true, "--git-dir": true, "--work-tree": true,
		"--namespace": true, "--super-prefix": true, "--config-env": true,
		"--attr-source": true, "--exec-path": true,
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") {
			return a, args[i+1:]
		}
		if a == "--" {
			if i+1 < len(args) {
				return args[i+1], args[i+2:]
			}
			return "", nil
		}
		if takesValue[a] {
			i++ // skip the option's value token
		}
	}
	return "", nil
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

func hasLongFlag(args []string, name string) bool {
	for _, a := range args {
		if a == "--"+name {
			return true
		}
	}
	return false
}

// hasLongFlagPrefix matches --name and --name-anything (e.g. --force-with-lease).
func hasLongFlagPrefix(args []string, name string) bool {
	for _, a := range args {
		if a == "--"+name || strings.HasPrefix(a, "--"+name+"-") || strings.HasPrefix(a, "--"+name+"=") {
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

// hasColonRefspec matches a delete refspec like `git push origin :branch`.
func hasColonRefspec(args []string) bool {
	for _, a := range args {
		if strings.HasPrefix(a, ":") {
			return true
		}
	}
	return false
}

// readOnlyCommands are command names (or name+subcommand) treated as read-only
// for the plan-mode gate (§12.2). Commands that can write or execute (including
// `go vet`, which compiles packages and accepts `-vettool`/`-toolexec`) are absent.
var readOnlyCommands = [][]string{
	{"ls"}, {"cat"}, {"head"}, {"tail"}, {"grep"}, {"rg"}, {"pwd"}, {"echo"},
	{"wc"}, {"stat"}, {"which"}, {"tree"}, {"file"}, {"du"}, {"df"},
	{"git", "status"}, {"git", "diff"}, {"git", "log"}, {"git", "show"},
	{"go", "doc"},
}

// dangerousReadFlags make an otherwise read-only command able to run code or
// write files (including rg --pre/--pre-glob, git --textconv/--ext-diff, output
// flags, and go build/tool-exec flags).
var dangerousReadFlags = []string{
	"--output", "-o", "-O", "--ext-diff", "--textconv",
	"--open-files-in-pager", "--pager", "--exec",
	"--pre", "--pre-glob",
	"-vettool", "--vettool", "-toolexec", "--toolexec",
	"-overlay", "--overlay", "-modfile", "--modfile",
	"-fix", "--fix", "-http", "--http",
}

// hasDangerousReadFlag checks args for any dangerous read flag, including
// `--flag=value` and attached or clustered short flags (e.g. `-o/tmp/out`,
// `-ao /tmp/out`, `-O/tmp/out`).
func hasDangerousReadFlag(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			break
		}
		for _, bad := range dangerousReadFlags {
			if arg == bad || strings.HasPrefix(arg, bad+"=") {
				return true
			}
			if len(bad) == 2 && bad[0] == '-' && bad[1] != '-' {
				if len(arg) >= 2 && arg[0] == '-' && arg[1] != '-' {
					if strings.IndexByte(arg[1:], bad[1]) >= 0 {
						return true
					}
				}
			}
		}
	}
	return false
}

// IsReadOnly reports whether a command is a single simple read-only command
// (plan-mode gate, §12.2). It requires a bare command name (no path), rejects
// flags that let a read command write or execute, and never treats a destructive
// or non-simple command as read-only.
func IsReadOnly(command string) bool {
	a := analyze(command)
	if !a.parseOK || !a.simple || len(a.argvs) != 1 {
		return false
	}
	if d, _ := IsDestructive(command); d {
		return false
	}
	argv := a.argvs[0]
	if strings.Contains(argv[0], "/") {
		return false // a path-specified binary is not a trusted read-only tool
	}
	if hasDangerousReadFlag(argv[1:]) {
		return false
	}
	for _, p := range readOnlyCommands {
		if matchTokens(argv, p) {
			return true
		}
	}
	return false
}
