package cli

import "sort"

// Command registry (CLI-4). Every 1.0 command and its purpose, so `gty help`, tab
// completion and dispatch read one source. A group with no subcommands is a leaf
// (e.g. `gty usage`); a group with subcommands requires one.

// Command is a top-level command group and its subcommands (CLI-4).
type Command struct {
	Group       string   // the first token after gty ("" is the bare interactive/headless entry)
	Subcommands []string // subcommands; empty for a leaf command
	Purpose     string
}

// Registry is every command Gravity ships at 1.0 (CLI-4), from §15.3's table.
var Registry = []Command{
	{"", nil, "interactive TUI in the current directory, or a headless run with -p"},
	{"sessions", []string{"list", "describe", "resume", "fork", "search", "delete", "archive", "unarchive", "export", "import"}, "manage sessions; search uses the FTS index"},
	{"models", []string{"list", "describe"}, "models the backend serves, with thinking levels and prices"},
	{"auth", []string{"login", "status", "revoke", "list", "switch", "failover", "ceiling"}, "sign in, report or revoke auth, list and switch accounts, failover and spend ceilings"},
	{"config", []string{"list", "get", "set", "unset", "configurations"}, "settings and named configurations"},
	{"mcp", []string{"list", "get", "add", "add-json", "remove", "status", "enable", "disable", "reset-project-choices", "login", "logout", "doctor", "import"}, "MCP servers"},
	{"plugin", []string{"list", "install", "uninstall", "update", "enable", "disable", "details", "search", "validate", "changelog", "doctor"}, "install and manage plugins from marketplaces"},
	{"marketplace", []string{"add", "list", "remove", "update", "changelog", "auto-update"}, "add and update plugin marketplaces"},
	{"skills", []string{"list", "search", "info", "install", "enable", "disable"}, "skills a run would see, from the workspace and installed plugins"},
	{"tools", []string{"list"}, "the live tool surface for the current config and model"},
	{"policy", []string{"check"}, "which rule would decide an action"},
	{"migrate", []string{"agy", "claude", "codex"}, "import settings, skills and MCP servers from agy, claude, or codex"},
	{"acp", nil, "ACP server on stdio"},
	{"eval", []string{"run", "report"}, "eval runner"},
	{"usage", nil, "remaining quota or rate-limit state; --explain prints the setup doc"},
	{"research", nil, "run Gemini Deep Research as a background job and return the cited report"},
	{"image", nil, "Gemini API image generation"},
	{"tts", nil, "Gemini API text-to-speech"},
	{"music", nil, "Gemini API music generation"},
	{"video", nil, "Gemini API video generation"},
	{"analyze", nil, "analyze a PDF, image or audio file"},
	{"transcribe", nil, "transcribe audio"},
	{"files", nil, "manage Gemini API files"},
	{"agent", []string{"run", "status", "cancel", "list"}, "managed agents, including deep research and custom agents"},
	{"worktree", []string{"list", "remove", "prune"}, "manage isolated session git worktrees"},
	{"memory", []string{"list", "view", "add", "forget", "recall", "toggle"}, "inspect and manage cross-project and per-repo persistent memory"},
	{"init", nil, "analyze this repository and draft AGENTS.md or GEMINI.md"},
	{"completions", []string{"bash", "zsh", "fish"}, "generate shell completion scripts"},
	{"update", nil, "check for or install verified Gravity releases"},
	{"attach", nil, "attach interactively to a running detached background session"},
	{"logs", nil, "stream redacted logs from a detached background session"},
	{"stop", nil, "stop a running detached background session"},
	{"queue", nil, "queue a follow-up prompt on a detached background session"},
	{"agents", nil, "inspect active and settled sessions and subagent threads"},
	{"info", nil, "version, paths, backend, sandbox and terminal capabilities"},
	{"doctor", nil, "checks with a pass or fail line each and a fix for each failure"},
}

var byGroup = func() map[string]Command {
	m := make(map[string]Command, len(Registry))
	for _, c := range Registry {
		m[c.Group] = c
	}
	return m
}()

// LookupCommand returns the command for a group (CLI-4).
func LookupCommand(group string) (Command, bool) {
	c, ok := byGroup[group]
	return c, ok
}

// KnownCommand reports whether an invocation names a real command (CLI-4). A leaf
// group ignores the command token; a group with subcommands requires a known one.
func KnownCommand(group, command string) bool {
	c, ok := byGroup[group]
	if !ok {
		return false
	}
	if len(c.Subcommands) == 0 {
		return true
	}
	if command == "" {
		return false
	}
	for _, s := range c.Subcommands {
		if s == command {
			return true
		}
	}
	return false
}

// Groups returns every command group, sorted (CLI-4).
func Groups() []string {
	out := make([]string, 0, len(Registry))
	for _, c := range Registry {
		out = append(out, c.Group)
	}
	sort.Strings(out)
	return out
}
