package agydrive

import (
	"encoding/json"
)

// AllowOnly returns an OnPermission that allows a session/request_permission only
// when it is for one of gravity's offered tools on gravity's own MCP server,
// identified by the exact server-qualified tool id (server__tool, server/tool or
// server.tool). It is the runtime half of keeping a driven agy to gravity's tools.
//
// It never matches a bare tool name: an agy built-in named run_command collides
// with gravity's run_command, so approving by bare name would approve the built-in
// — exactly the bypass this guards against. It never trusts a human-facing title
// or an echoed rawInput, only the structured tool id the agent assigns. And it
// fails closed: a request with no structured id, or any id outside gravity's
// server-qualified set, is rejected. Pass gravity's MCP server name and the tool
// names it offers.
func AllowOnly(server string, names ...string) func(json.RawMessage) bool {
	allowed := make(map[string]bool, len(names)*4)
	for _, n := range names {
		// agy namespaces an MCP tool as mcp_<server>_<tool> (measured); other
		// separators are accepted defensively. A bare name is never allowed —
		// it would collide with an agy built-in of the same name.
		allowed["mcp_"+server+"_"+n] = true
		for _, sep := range []string{"__", "/", "."} {
			allowed[server+sep+n] = true
		}
	}
	return func(params json.RawMessage) bool {
		id := permissionToolID(params)
		return id != "" && allowed[id]
	}
}

// permissionToolID returns the structured, agent-assigned tool id from an ACP
// session/request_permission payload (toolCall.name), and nothing else. A title
// or an echoed rawInput is attacker-influenceable or ambiguous, so it is not used:
// an empty return (no structured id) makes AllowOnly deny.
func permissionToolID(params json.RawMessage) string {
	var p struct {
		ToolCall struct {
			Name string `json:"name"`
		} `json:"toolCall"`
	}
	if json.Unmarshal(params, &p) != nil {
		return ""
	}
	return p.ToolCall.Name
}
