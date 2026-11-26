package agydrive

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// ToolGuidance is the GEMINI.md the isolated config carries. agy reads GEMINI.md
// as context, so it reinforces the system-prompt addendum passed over ACP: the
// append capability is best-effort, this file is not. It tells the driven model
// to act only through gravity's provided tools, never agy's built-ins.
const ToolGuidance = `# Tools

Use only the tools provided to you over MCP for every action in this workspace —
reading files, editing, running commands, searching. Do not rely on any built-in
file, search, or shell tools; the provided tools are the only supported way to
act here, and they carry this workspace's permission and safety rules.
`

// baseToolDenylist names agy's (Gemini-CLI-derived) built-in tools explicitly, as
// a denylist alongside the empty coreTools allowlist. The empty allowlist should
// already disable them, but empty-allowlist semantics and workspace-settings
// precedence vary by version, so the denylist is a second, name-level layer that
// does not depend on how the allowlist is interpreted. Excluding a name a given
// version does not have is harmless.
var baseToolDenylist = []string{
	"run_shell_command", "run_command", "write_file", "replace", "edit",
	"read_file", "read_many_files", "list_directory", "glob",
	"search_file_content", "grep", "web_fetch", "web_search", "save_memory",
}

// authFilesToCarry are the files copied from the user's real ~/.gemini into the
// isolated dir so the driven agy can authenticate and resolve its Cloud Code
// project. They are identity/auth metadata only (the OAuth token itself lives in
// the keychain); the user's settings.json and MCP config are deliberately NOT
// copied, so agy's base tools stay disabled and none of the user's MCP servers are
// in scope.
var authFilesToCarry = []string{"google_accounts.json", "projects.json"}

// BuildConfigDir writes an isolated agy config directory for a driven session and
// returns it with a cleanup. It is the other half of the MODEL-9 security
// boundary (Spawn refuses to run without it): agy's base tools are disabled so
// every action must go through gravity's gated MCP server, and the directory
// declares ONLY gravity's server — none of the user's. It carries only enough of
// the user's real config for agy to authenticate — the account and project
// metadata — and trusts the workspace so a driven run is not blocked on a
// folder-trust prompt.
//
// gravity's tool server is declared here in settings.json, not only over ACP,
// because agy's tool-safety monitor treats a tool as supported only when its MCP
// server is a configured one; a server added over the session alone has its tools
// rejected as "unsupported_tool". serverName/command/args describe that server;
// an empty serverName writes no server (for callers that add it another way).
//
// Disabling built-ins here is defense in depth, not the sole control: the drive
// path also does not auto-approve permissions and allows only gravity's offered
// tool names at the permission layer.
func BuildConfigDir(cwd, serverName, command string, args []string) (dir string, cleanup func() error, err error) {
	dir, err = os.MkdirTemp("", "gty-agydrive-*")
	if err != nil {
		return "", nil, err
	}
	cleanup = func() error { return os.RemoveAll(dir) }

	// coreTools is Gemini-CLI's built-in-tool allowlist; an empty list enables
	// none, so agy's model has no built-in file/shell tools and must use the MCP
	// tools gravity serves. tools.core is the nested spelling agy also reads;
	// excludeTools / tools.exclude name every built-in as an explicit denylist, so
	// the restriction does not rest on allowlist semantics alone. mcpServers
	// declares ONLY gravity's server, so none of the user's real servers are in
	// scope but agy still treats gravity's tools as supported.
	servers := map[string]any{}
	if serverName != "" {
		servers[serverName] = map[string]any{"command": command, "args": args}
	}
	settings := map[string]any{
		"coreTools":    []string{},
		"excludeTools": baseToolDenylist,
		"tools":        map[string]any{"core": []string{}, "exclude": baseToolDenylist, "autoAccept": false},
		"mcpServers":   servers,
	}
	if err := writeJSON(filepath.Join(dir, "settings.json"), settings); err != nil {
		_ = cleanup()
		return "", nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "GEMINI.md"), []byte(ToolGuidance), 0o644); err != nil {
		_ = cleanup()
		return "", nil, err
	}
	// Trust the workspace so the driven agy is not blocked on a folder-trust prompt
	// (there is no interactive user). Only this cwd is trusted, nothing broader.
	if cwd != "" {
		if err := writeJSON(filepath.Join(dir, "trustedFolders.json"), map[string]string{cwd: "TRUST_FOLDER"}); err != nil {
			_ = cleanup()
			return "", nil, err
		}
	}
	// Carry the account + project metadata so agy can authenticate (the token is in
	// the keychain). Best-effort: a missing file is skipped, so a run without one
	// fails with agy's own auth error rather than here.
	if home, herr := os.UserHomeDir(); herr == nil {
		for _, name := range authFilesToCarry {
			_ = copyFileIfExists(filepath.Join(home, ".gemini", name), filepath.Join(dir, name))
		}
	}
	return dir, cleanup, nil
}

// copyFileIfExists copies src to dst when src exists; a missing src is not an error.
func copyFileIfExists(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return nil
	}
	return os.WriteFile(dst, b, 0o600)
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}
