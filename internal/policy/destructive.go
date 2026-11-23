package policy

import (
	"regexp"
	"strings"
)

// destructivePatterns mark a command destructive (POL-4): recursive deletes,
// truncation, dropping data, force-pushes, process kills, disk writes and edits
// to Gravity's own guardrails. A destructive command always needs explicit
// approval or an explicit policy rule, in every mode.
var destructivePatterns = []struct {
	name string
	re   *regexp.Regexp
}{
	{"recursive-delete", regexp.MustCompile(`\brm\s+(-[a-zA-Z]*r[a-zA-Z]*f|-[a-zA-Z]*f[a-zA-Z]*r|-r\b|-rf\b|-fr\b)`)},
	{"force-push", regexp.MustCompile(`\bgit\s+push\b.*(--force\b|-f\b)`)},
	{"git-hard-reset", regexp.MustCompile(`\bgit\s+reset\s+--hard\b`)},
	{"git-branch-delete", regexp.MustCompile(`\bgit\s+branch\s+-D\b`)},
	{"git-clean", regexp.MustCompile(`\bgit\s+clean\b.*-[a-zA-Z]*f`)},
	{"drop-data", regexp.MustCompile(`(?i)\bdrop\s+(table|database|schema)\b`)},
	{"truncate-data", regexp.MustCompile(`(?i)\btruncate\s+table\b|\btruncate\s+-s\b`)},
	{"kill", regexp.MustCompile(`\b(kill\s+-9|kill\s+-KILL|killall|pkill)\b`)},
	{"disk-write", regexp.MustCompile(`\bmkfs\b|\bdd\s+if=|\bdd\s+of=/dev/|\bshred\b`)},
	{"shutdown", regexp.MustCompile(`\b(shutdown|reboot|halt|poweroff)\b`)},
	{"fork-bomb", regexp.MustCompile(`:\(\)\s*\{`)},
	{"guardrail-edit", regexp.MustCompile(`(?:>>?|\brm\b|\bmv\b|\bcp\b|\bchmod\b|\bchown\b|\btee\b|sed\s+-i).*(?:\.git/hooks|\.git/config|\.gravity/|policy\.yaml)`)},
}

// IsDestructive reports whether a command is destructive and the matched pattern
// name (POL-4). The check is deterministic and runs before the reviewer.
func IsDestructive(command string) (bool, string) {
	c := strings.TrimSpace(command)
	for _, p := range destructivePatterns {
		if p.re.MatchString(c) {
			return true, p.name
		}
	}
	return false, ""
}

// readOnlyCommands are command prefixes the classifier treats as read-only, for
// the plan-mode command gate (§12.2). Conservative: only well-known inspectors.
var readOnlyCommands = []string{
	"ls", "cat", "head", "tail", "grep", "rg", "find", "pwd", "echo", "wc", "stat",
	"git status", "git diff", "git log", "git show", "git branch", "which", "env",
	"go vet", "go build", "go doc", "tree", "file", "du", "df",
}

// IsReadOnly reports whether a command looks read-only (plan-mode gate, §12.2).
// It is conservative: an unknown command is not read-only. A destructive command
// is never read-only.
func IsReadOnly(command string) bool {
	c := strings.TrimSpace(command)
	if d, _ := IsDestructive(c); d {
		return false
	}
	// reject shell metacharacters that could chain a write
	if strings.ContainsAny(c, ";&|><`$") {
		return false
	}
	for _, p := range readOnlyCommands {
		if c == p || strings.HasPrefix(c, p+" ") {
			return true
		}
	}
	return false
}
