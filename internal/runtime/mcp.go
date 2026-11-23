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
