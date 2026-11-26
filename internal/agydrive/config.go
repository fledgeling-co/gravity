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

// BuildConfigDir writes an isolated agy config directory for a driven session and
// returns it with a cleanup. It is the other half of the MODEL-9 security
// boundary (Spawn refuses to run without it): agy's base tools are disabled so
// every action must go through gravity's gated MCP server, and the directory
// carries none of the user's real MCP servers, so a driven session cannot reach
// them. The gravity tool server itself is registered per-session over ACP
// (session/new), not here, so this directory is purely the restriction.
func BuildConfigDir() (dir string, cleanup func() error, err error) {
	dir, err = os.MkdirTemp("", "gty-agydrive-*")
	if err != nil {
		return "", nil, err
	}
	cleanup = func() error { return os.RemoveAll(dir) }

	// coreTools is Gemini-CLI's built-in-tool allowlist; an empty list enables
	// none, so agy's model has no built-in file/shell tools and must use the MCP
	// tools gravity serves. tools.core is the nested spelling agy also reads;
	// both are set so the restriction holds whichever the version honours.
	// mcpServers is empty here: the only server is added per-session over ACP, so
	// none of the user's real servers are in scope.
	settings := map[string]any{
		"coreTools":  []string{},
		"tools":      map[string]any{"core": []string{}, "autoAccept": true},
		"mcpServers": map[string]any{},
	}
	if err := writeJSON(filepath.Join(dir, "settings.json"), settings); err != nil {
		_ = cleanup()
		return "", nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "GEMINI.md"), []byte(ToolGuidance), 0o644); err != nil {
		_ = cleanup()
		return "", nil, err
	}
	return dir, cleanup, nil
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}
