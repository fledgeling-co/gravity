package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/fledgeling-co/gravity/internal/config"
	"github.com/fledgeling-co/gravity/internal/keyring"
	"github.com/fledgeling-co/gravity/internal/mcp"
	"github.com/fledgeling-co/gravity/internal/tools"
)

// MCP integration (EXT-1/2/3). At loop assembly Gravity makes each configured
// server's tools part of the model's surface: every server tool becomes a
// function declaration and a dispatch entry, namespaced "<server>__<tool>".
//
// Connection lifecycle (EXT-2): an HTTP server is dialed once at load (it never
// forks a process) and held. A stdio server is NOT dialed at load — its tools are
// declared from the manifest cache, and the process is forked only on the first
// tool call and stopped again after an idle period. A stdio server with no cached
// manifest is dialed once to learn its tools, cached, and closed immediately, so
// the launch still does not leave an idle child process holding memory.

// MCPConn is a per-server connection handle the loop keeps so it can be
// idle-stopped and closed at the end of the run.
type MCPConn struct {
	Name string
	conn *lazyConn
}

// Close releases the server's connection if one is open.
func (c MCPConn) Close() { c.conn.Close() }

// lazyConn is a per-server connection that dials on first use and can be
// idle-stopped (EXT-2). stdio servers dial on their first tool call and are
// closed after an idle period; HTTP servers are dialed at load and never
// idle-stopped (no process to reclaim).
type lazyConn struct {
	mu          sync.Mutex
	cfg         mcp.ServerConfig
	baseEnv     []string
	dialOpts    mcp.DialOptions
	trust       *mcp.TrustStore
	repoRoot    string
	manifestDir string
	cli         mcp.Client
	lastUsed    time.Time
	http        bool
	revalidated bool
	inFlight    int
	dialing     chan struct{}
	dialCancel  context.CancelFunc
	closeGen    uint64
	dialFn      func(context.Context) (mcp.Client, error) // optional test hook; nil uses default dial
}

func (lc *lazyConn) dial(ctx context.Context) (mcp.Client, error) {
	if lc.dialFn != nil {
		return lc.dialFn(ctx)
	}
	if lc.cfg.Scope == mcp.ScopeProject {
		return mcp.DialProjectServer(ctx, lc.trust, lc.repoRoot, lc.cfg, lc.baseEnv, lc.dialOpts)
	}
	return mcp.DialServerWithOptions(ctx, lc.cfg, lc.baseEnv, lc.dialOpts)
}

// acquire returns a live client with an incremented inFlight reservation so
// closeIfIdle cannot kill the child process mid-call (EXT-2). Blocking dial and
// ListTools I/O execute without holding lc.mu so Close() and the idle-sweep
// goroutine are never stalled by a slow or hung server startup.
func (lc *lazyConn) acquire(ctx context.Context) (mcp.Client, error) {
	for {
		lc.mu.Lock()
		if lc.cli != nil {
			cli := lc.cli
			lc.inFlight++
			lc.lastUsed = time.Now()
			lc.mu.Unlock()
			return cli, nil
		}
		if lc.dialing != nil {
			wait := lc.dialing
			lc.mu.Unlock()
			select {
			case <-wait:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}

		// We own the singleflight dial attempt.
		done := make(chan struct{})
		dialCtx, dialCancel := context.WithCancel(ctx)
		lc.dialing = done
		lc.dialCancel = dialCancel
		gen := lc.closeGen
		needRevalidate := !lc.http && !lc.revalidated && lc.manifestDir != ""
		lc.mu.Unlock()

		cli, err := lc.performDial(dialCtx, dialCancel, done, gen, needRevalidate)
		if err != nil {
			return nil, err
		}
		return cli, nil
	}
}

func (lc *lazyConn) performDial(dialCtx context.Context, dialCancel context.CancelFunc, done chan struct{}, gen uint64, needRevalidate bool) (mcp.Client, error) {
	finished := false
	defer func() {
		if !finished {
			lc.mu.Lock()
			lc.dialing = nil
			lc.dialCancel = nil
			close(done)
			lc.mu.Unlock()
		}
		dialCancel()
	}()

	c, err := lc.dial(dialCtx)
	if err == nil && needRevalidate {
		if defs, lerr := c.ListTools(dialCtx); lerr == nil {
			_ = mcp.SaveManifest(lc.manifestDir, lc.cfg, defs)
		}
	}

	lc.mu.Lock()
	lc.dialing = nil
	lc.dialCancel = nil
	close(done)
	finished = true
	if err != nil {
		lc.mu.Unlock()
		return nil, err
	}
	if lc.closeGen != gen {
		// Close() ran while dial was in flight: dispose of the new client
		// outside the lock so no child process is leaked.
		lc.mu.Unlock()
		c.Close()
		return nil, errors.New("mcp connection closed during dial")
	}
	lc.cli = c
	if needRevalidate {
		lc.revalidated = true
	}
	lc.inFlight++
	lc.lastUsed = time.Now()
	lc.mu.Unlock()
	return c, nil
}

func (lc *lazyConn) release() {
	lc.mu.Lock()
	if lc.inFlight > 0 {
		lc.inFlight--
	}
	lc.lastUsed = time.Now()
	lc.mu.Unlock()
}

// call dials the server if needed, marks it used, and runs the tool. On the first
// dial of a stdio server it re-lists and refreshes the manifest cache, so a tool
// change is picked up on the NEXT session's declarations (EXT-4 keeps this
// session's declared list fixed).
func (lc *lazyConn) call(ctx context.Context, remote string, args map[string]any) (string, bool, error) {
	cli, err := lc.acquire(ctx)
	if err != nil {
		return "", false, err
	}
	defer lc.release()
	return cli.Call(ctx, remote, args)
}

// closeIfIdle stops a stdio server idle at least d (EXT-2); the next call re-dials.
// Active in-flight calls and ongoing dials are never interrupted.
func (lc *lazyConn) closeIfIdle(now time.Time, d time.Duration) {
	lc.mu.Lock()
	if lc.http || lc.cli == nil || lc.inFlight > 0 || lc.dialing != nil {
		lc.mu.Unlock()
		return
	}
	var cli mcp.Client
	if now.Sub(lc.lastUsed) >= d {
		cli = lc.cli
		lc.cli = nil
	}
	lc.mu.Unlock()
	if cli != nil {
		cli.Close()
	}
}

// Close releases the connection and cancels any in-flight dial without blocking
// on dial I/O.
func (lc *lazyConn) Close() {
	lc.mu.Lock()
	lc.closeGen++
	cancel := lc.dialCancel
	cli := lc.cli
	lc.cli = nil
	lc.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if cli != nil {
		cli.Close()
	}
}

// LoadMCP builds the dispatch map and declarations for the configured servers
// (EXT-1/2). A server that fails to dial or list is skipped so one broken server
// does not sink the run. stdio tools are declared from the manifest cache without
// forking; HTTP servers are dialed now.
func LoadMCP(ctx context.Context, cfg *mcp.Config, baseEnv []string) (dispatch map[string]mcpRoute, decls []tools.FunctionDeclaration, conns []MCPConn) {
	return LoadMCPSandboxed(ctx, cfg, baseEnv, mcp.SandboxOptions{})
}

// LoadMCPSandboxed is LoadMCP with explicit OS sandbox options enforced on
// spawned stdio MCP servers (SBX-6).
func LoadMCPSandboxed(ctx context.Context, cfg *mcp.Config, baseEnv []string, opts mcp.SandboxOptions) (dispatch map[string]mcpRoute, decls []tools.FunctionDeclaration, conns []MCPConn) {
	var kr keyring.Keyring
	if k, err := keyring.OS(); err == nil {
		kr = k
	}
	return LoadMCPWithTrust(ctx, cfg, baseEnv, mcp.DialOptions{Sandbox: opts, Keyring: kr}, nil, "")
}

// LoadMCPWithTrust loads enabled MCP servers using explicit dial options
// (sandbox, keyring-backed header/OAuth resolution) and fails closed on any
// project-scoped server without hash-matched approval in trust (MCP-1..3, SBX-6).
func LoadMCPWithTrust(ctx context.Context, cfg *mcp.Config, baseEnv []string, dialOpts mcp.DialOptions, trust *mcp.TrustStore, repoRoot string) (dispatch map[string]mcpRoute, decls []tools.FunctionDeclaration, conns []MCPConn) {
	dispatch = map[string]mcpRoute{}
	if cfg == nil {
		return dispatch, nil, nil
	}
	manifestDir := config.ConfigDir()
	for _, sc := range cfg.Servers {
		if sc.Disabled {
			continue
		}
		if sc.Scope == mcp.ScopeProject {
			if err := mcp.CheckProjectApproval(trust, repoRoot, sc); err != nil {
				continue
			}
		}
		lc := &lazyConn{
			cfg:         sc,
			baseEnv:     baseEnv,
			dialOpts:    dialOpts,
			trust:       trust,
			repoRoot:    repoRoot,
			manifestDir: manifestDir,
		}
		var defs []mcp.ToolDef
		if sc.Transport == mcp.HTTP {
			// HTTP never forks: dial now, list, and hold the client live.
			client, err := lc.dial(ctx)
			if err != nil {
				continue
			}
			d, err := client.ListTools(ctx)
			if err != nil {
				client.Close()
				continue
			}
			defs = d
			lc.cli = client
			lc.http = true
		} else if cached, ok := mcp.LoadManifest(manifestDir, sc); ok {
			// stdio with a cached manifest: declare from it, do NOT fork now (EXT-2).
			defs = cached
		} else {
			// stdio cold: dial once to learn the tools, cache them, then close —
			// the process is re-forked lazily on the first tool call, not held.
			client, err := lc.dial(ctx)
			if err != nil {
				continue
			}
			d, err := client.ListTools(ctx)
			if err != nil {
				client.Close()
				continue
			}
			defs = d
			_ = mcp.SaveManifest(manifestDir, sc, defs)
			client.Close()
			lc.revalidated = true // just listed; no need to re-list on first dial
		}
		conns = append(conns, MCPConn{Name: sc.Name, conn: lc})
		for _, d := range defs {
			name := sc.Name + "__" + d.Name
			dispatch[name] = mcpRoute{conn: lc, remote: d.Name}
			decls = append(decls, tools.FunctionDeclaration{
				Name:        name,
				Description: "[mcp:" + sc.Name + "] " + d.Description,
				Parameters:  schemaFromRaw(d.InputSchema),
			})
		}
	}
	return dispatch, decls, conns
}

// mcpRoute points a namespaced tool name at its server connection and remote name.
type mcpRoute struct {
	conn   *lazyConn
	remote string
}

// Call runs the tool, dialing the server lazily if needed (EXT-2).
func (r mcpRoute) Call(ctx context.Context, args map[string]any) (string, bool, error) {
	return r.conn.call(ctx, r.remote, args)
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
