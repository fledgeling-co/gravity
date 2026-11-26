package agydrive

import (
	"encoding/json"
	"strings"
)

// AllowOnly returns an OnPermission that allows a session/request_permission only
// when the tool it is about is one of the named gravity-offered tools, and rejects
// everything else. It is the runtime half of keeping agy to gravity's tools: even
// if the isolated config failed to disable a built-in, agy asking to run that
// built-in is refused here, because its name is not in the set. It fails closed —
// a request whose tool it cannot identify is rejected — so an unrecognised
// permission payload denies rather than opening a hole.
//
// Pass the gravity tool names the driven session offers (the MCP server's tools).
// Names are matched both bare and with the common MCP namespace separators, since
// an agent may present an MCP tool as server__tool or server/tool.
func AllowOnly(names ...string) func(json.RawMessage) bool {
	set := make(map[string]bool, len(names))
	for _, n := range names {
		set[n] = true
	}
	return func(params json.RawMessage) bool {
		name := permissionToolName(params)
		if name == "" {
			return false // fail closed: cannot identify the tool
		}
		return set[name] || set[stripMCPNamespace(name)]
	}
}

// permissionToolName best-effort extracts the tool name from an ACP
// session/request_permission payload, trying the fields agents use for it. An
// empty return means the name could not be found, which AllowOnly treats as a
// denial.
func permissionToolName(params json.RawMessage) string {
	var p struct {
		ToolCall struct {
			Name     string `json:"name"`
			Title    string `json:"title"`
			Kind     string `json:"kind"`
			RawInput struct {
				Name string `json:"name"`
			} `json:"rawInput"`
		} `json:"toolCall"`
		Tool struct {
			Name string `json:"name"`
		} `json:"tool"`
		Name string `json:"name"`
	}
	if json.Unmarshal(params, &p) != nil {
		return ""
	}
	switch {
	case p.ToolCall.Name != "":
		return p.ToolCall.Name
	case p.ToolCall.RawInput.Name != "":
		return p.ToolCall.RawInput.Name
	case p.Tool.Name != "":
		return p.Tool.Name
	case p.Name != "":
		return p.Name
	case p.ToolCall.Title != "":
		return p.ToolCall.Title
	}
	return ""
}

// stripMCPNamespace reduces server__tool or server/tool to tool, so a namespaced
// MCP tool name still matches a bare gravity tool name.
func stripMCPNamespace(name string) string {
	for _, sep := range []string{"__", "/", ":"} {
		if i := strings.LastIndex(name, sep); i >= 0 {
			return name[i+len(sep):]
		}
	}
	return name
}
