package runtime

import (
	"context"
	"encoding/json"

	"github.com/lprhodes/gravity/internal/mcp"
	"github.com/lprhodes/gravity/internal/tools"
)

// MCP integration (EXT-1/3). At loop assembly Gravity dials the configured MCP
// servers, lists their tools, and makes them part of the model's surface: each
// server tool becomes a function declaration sent to the model and a dispatch
// entry the executor routes to. A server tool name is namespaced "<server>__<tool>"
// so two servers' same-named tools do not collide.

// MCPConn is a live server connection plus its tools, kept so the loop can close
// it when the run ends.
type MCPConn struct {
	Name   string
	Client mcp.Client
}

// LoadMCP dials every configured server and returns the dispatch map (tool name →
// client+remote name), the function declarations for the model, and the
// connections to close. A server that fails to dial is skipped with no fatal
// error, so one broken server does not sink the run (EXT-1). Above the defer
// threshold the extra tools are returned deferred (EXT-3) — here they are still
// declared; the deferral policy is mcp.ShouldDefer.
func LoadMCP(ctx context.Context, cfg *mcp.Config, baseEnv []string) (dispatch map[string]mcpRoute, decls []tools.FunctionDeclaration, conns []MCPConn) {
	dispatch = map[string]mcpRoute{}
	if cfg == nil {
		return dispatch, nil, nil
	}
	for _, sc := range cfg.Servers {
		client, err := mcp.DialServer(ctx, sc, baseEnv)
		if err != nil {
			continue // skip a server that will not dial
		}
		defs, err := client.ListTools(ctx)
		if err != nil {
			client.Close()
			continue
		}
		conns = append(conns, MCPConn{Name: sc.Name, Client: client})
		for _, d := range defs {
			name := sc.Name + "__" + d.Name
			dispatch[name] = mcpRoute{client: client, remote: d.Name}
			decls = append(decls, tools.FunctionDeclaration{
				Name:        name,
				Description: "[mcp:" + sc.Name + "] " + d.Description,
				Parameters:  schemaFromRaw(d.InputSchema),
			})
		}
	}
	return dispatch, decls, conns
}

// mcpRoute points a namespaced tool name at its server and remote name.
type mcpRoute struct {
	client mcp.Client
	remote string
}

// MCPToolDoc is one deferred MCP tool's searchable record (EXT-3): its namespaced
// name, a one-line description, and its input schema, returned by tool_search so
// the model can then call it with mcp_invoke.
type MCPToolDoc struct {
	Name        string
	Description string
	Schema      tools.Schema
}

// DeferThreshold is the MCP tool count above which the tools are not declared
// individually but reached through tool_search / mcp_invoke (EXT-3). It mirrors
// mcp.DeferThreshold; Google advises deferral past roughly 20–30 tools.
const DeferThreshold = 20

// toolSearchDecl and mcpInvokeDecl are the two tools declared in place of a large
// MCP tool set (EXT-3). Declaring two stable tools instead of the whole set keeps
// the model's declared surface small and fixed (EXT-4) while every MCP tool stays
// reachable: search by intent, then invoke by name.
func toolSearchDecl() tools.FunctionDeclaration {
	return tools.FunctionDeclaration{
		Name:        "tool_search",
		Description: "Search the available MCP server tools by intent and return the matches with their input schemas. Use this before mcp_invoke when the tool you need is not in your declared tools.",
		Parameters: tools.Schema{Type: "object", Properties: map[string]tools.Schema{
			"query": {Type: "string", Description: "what you want the tool to do, in a few words"},
		}, Required: []string{"query"}},
	}
}

func mcpInvokeDecl() tools.FunctionDeclaration {
	return tools.FunctionDeclaration{
		Name:        "mcp_invoke",
		Description: "Call an MCP server tool by its exact name (as returned by tool_search), passing its arguments.",
		Parameters: tools.Schema{Type: "object", Properties: map[string]tools.Schema{
			"name":      {Type: "string", Description: "the exact tool name from tool_search, e.g. server__tool"},
			"arguments": {Type: "object", Description: "the tool's arguments, matching its schema"},
		}, Required: []string{"name"}},
	}
}

// applyMCPDeferral decides the model-facing MCP surface (EXT-3). Below the
// threshold every tool is declared directly (the dispatch map already routes
// them). At or above it, the full set is returned as a deferred index and the
// model gets tool_search + mcp_invoke instead, so its declared tool count stays
// small and stable.
func applyMCPDeferral(decls []tools.FunctionDeclaration) (modelDecls []tools.FunctionDeclaration, deferred []MCPToolDoc) {
	if len(decls) <= DeferThreshold {
		return decls, nil
	}
	for _, d := range decls {
		deferred = append(deferred, MCPToolDoc{Name: d.Name, Description: d.Description, Schema: d.Parameters})
	}
	return []tools.FunctionDeclaration{toolSearchDecl(), mcpInvokeDecl()}, deferred
}

// schemaFromRaw converts an MCP inputSchema (JSON Schema) to the declaration
// schema shape; an unparseable schema becomes an empty object so the tool is
// still declared.
func schemaFromRaw(raw json.RawMessage) tools.Schema {
	var s tools.Schema
	if len(raw) == 0 || json.Unmarshal(raw, &s) != nil {
		return tools.Schema{Type: "object"}
	}
	if s.Type == "" {
		s.Type = "object"
	}
	return s
}

// MCPRoute and MCPDecl are exported aliases so the command layer can hold the
// dispatch map and declarations without importing internal types directly.
type MCPRoute = mcpRoute

// MCPDecl is a function declaration for an MCP tool.
type MCPDecl = tools.FunctionDeclaration

// LoadMCPExported is LoadMCP with exported return types for the command layer.
func LoadMCPExported(ctx context.Context, cfg *mcp.Config, baseEnv []string) (map[string]MCPRoute, []MCPDecl, []MCPConn) {
	return LoadMCP(ctx, cfg, baseEnv)
}
