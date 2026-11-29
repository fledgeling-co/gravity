package runtime

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/fledgeling-co/gravity/internal/config"
	"github.com/fledgeling-co/gravity/internal/ext"
	"github.com/fledgeling-co/gravity/internal/keyring"
	"github.com/fledgeling-co/gravity/internal/mcp"
	"github.com/fledgeling-co/gravity/internal/plugins"
	"github.com/fledgeling-co/gravity/internal/sandbox"
	"github.com/fledgeling-co/gravity/internal/tools"
)

// Environment is everything a run draws from the user's configuration, the
// workspace and installed plugins (§15.2): MCP servers (from the config file and
// every installed plugin's .mcp.json), skills (the workspace skill dirs plus each
// plugin's skill dirs), and lifecycle hooks (each plugin's hook file). It is the
// one place the three extension systems are composed, so the TUI and the headless
// path wire the same surface. AssembleEnvironment builds it; ApplyTo attaches it
// to a Loop.
type Environment struct {
	MCPDispatch map[string]mcpRoute
	MCPDecls    []tools.FunctionDeclaration
	MCPDeferred []MCPToolDoc
	mcpConns    []MCPConn
	Skills      []ext.Skill
	SkillsText  string
	Commands    []ext.Command // Markdown slash commands (EXT-8)
	Hooks       *ext.Hooks
	stopSweep   chan struct{}
	closers     []func()
}

// AddCloser registers an additional cleanup callback executed by Close (for
// example shutting down a lazy LSPPool tied to this run's lifecycle).
func (e *Environment) AddCloser(fn func()) {
	if e == nil || fn == nil {
		return
	}
	e.closers = append(e.closers, fn)
}

// AssembleEnvironment composes the MCP servers, skills and hooks a run should see
// from the MCP config at mcpCfgPath and every plugin installed in store (§15.2).
// Stdio MCP children run under the active OS sandbox (SBX-6).
func AssembleEnvironment(cctx context.Context, cwd, mcpCfgPath string, store *plugins.Store, baseEnv []string) *Environment {
	home, _ := os.UserHomeDir()
	ws := cwd
	if ws != "" {
		if real, err := filepath.EvalSymlinks(ws); err == nil {
			ws = real
		}
	}
	st, refusal := DecideSandbox("auto")
	opts := mcp.SandboxOptions{
		Enforce:   ws != "",
		Outcome:   sandbox.Outcome{State: st, CommandsAllowed: refusal == nil},
		Workspace: ws,
		Home:      home,
	}
	return AssembleEnvironmentWithSandbox(cctx, cwd, mcpCfgPath, store, baseEnv, opts)
}

// AssembleEnvironmentWithSandbox composes the run environment using explicit
// SBX-6 sandbox options for stdio MCP children with the active configuration.
func AssembleEnvironmentWithSandbox(cctx context.Context, cwd, mcpCfgPath string, store *plugins.Store, baseEnv []string, sbxOpts mcp.SandboxOptions) *Environment {
	return AssembleEnvironmentWithConfig(cctx, cwd, "", mcpCfgPath, store, baseEnv, sbxOpts)
}

// AssembleEnvironmentWithConfig composes the run environment using explicit
// named configuration profile (empty uses the active configuration) and SBX-6
// sandbox options for stdio MCP children.
func AssembleEnvironmentWithConfig(cctx context.Context, cwd, configName, mcpCfgPath string, store *plugins.Store, baseEnv []string, sbxOpts mcp.SandboxOptions) *Environment {
	env := &Environment{Hooks: ext.NewHooks()}
	home, _ := os.UserHomeDir()

	var contribs []plugins.Contribution
	if store != nil {
		contribs = store.Contributions()
	}

	// MCP: the user config file's servers, plus every enabled plugin's .mcp.json
	// servers, plus ONLY explicitly hash-approved project `.mcp.json` /
	// `.gravity/mcp.json` servers (MCP-1..3). Disabled or unapproved project
	// servers are never auto-connected.
	cfg, err := mcp.LoadConfig(mcpCfgPath)
	if err != nil || cfg == nil {
		cfg = &mcp.Config{}
	}
	for i := range cfg.Servers {
		if cfg.Servers[i].Scope == "" {
			cfg.Servers[i].Scope = mcp.ScopeUser
		}
	}
	for _, c := range contribs {
		if c.MCPFile == "" {
			continue
		}
		if pc, err := mcp.LoadConfig(c.MCPFile); err == nil {
			for _, s := range pc.Servers {
				if s.Scope == "" {
					s.Scope = mcp.ScopePlugin
				}
				_ = cfg.AddServer(s) // AddServer replaces on name collision
			}
		}
	}
	var trust *mcp.TrustStore
	if cwd != "" {
		if proj, perr := mcp.DiscoverProjectServers(cwd); perr == nil && len(proj) > 0 {
			if ts, terr := mcp.LoadTrustStore(mcp.DefaultTrustPath()); terr == nil {
				trust = ts
				for _, ps := range proj {
					if ps.Config.Disabled {
						continue
					}
					if mcp.CheckProjectApproval(trust, cwd, ps.Config) == nil {
						ps.Config.Scope = mcp.ScopeProject
						_ = cfg.AddServer(ps.Config)
					}
				}
			}
		}
	}
	var kr keyring.Keyring
	if k, kerr := keyring.OS(); kerr == nil {
		kr = k
	}
	dialOpts := mcp.DialOptions{Sandbox: sbxOpts, Keyring: kr}
	env.MCPDispatch, env.MCPDecls, env.mcpConns = LoadMCPWithTrust(cctx, cfg, baseEnv, dialOpts, trust, cwd)
	resolvedCfg, _ := config.Load(cwd, configName)
	env.startIdleSweep(mcpIdleTimeout(resolvedCfg)) // EXT-2: stop idle stdio servers
	// Above the defer threshold the full MCP set is not declared; the model gets
	// tool_search + mcp_invoke and the tools move to a searchable index (EXT-3).
	env.MCPDecls, env.MCPDeferred = applyMCPDeferral(env.MCPDecls)

	// Skills: configured user/repo/extra/other-harness skill dirs, then each
	// enabled plugin's skill dirs (EXT-13). DiscoverSkills keeps the first of a
	// duplicated name, so a workspace/user skill wins over a plugin's.
	var extraSkillDirs []string
	discoverOther := false
	if resolvedCfg != nil {
		if raw, gerr := resolvedCfg.Get("skills.extra_dirs"); gerr == nil {
			extraSkillDirs = ext.ParseExtraSkillDirs(raw)
		}
		if raw, gerr := resolvedCfg.Get("skills.discover_other_harnesses"); gerr == nil && raw == "true" {
			discoverOther = true
		}
	}
	var pluginSkillDirs []string
	for _, c := range contribs {
		pluginSkillDirs = append(pluginSkillDirs, c.SkillDirs...)
	}
	skillDirs := ext.SkillDirsWithPlugins(cwd, home, extraSkillDirs, discoverOther, pluginSkillDirs)
	env.Skills = ext.DiscoverSkills(skillDirs)
	env.SkillsText = ext.FormatSkills(env.Skills)

	// Markdown slash commands (EXT-8): the workspace and user command dirs, then
	// each plugin's command dirs. A user command wins over a repo or plugin one.
	cmdDirs := ext.CommandDirs(cwd, home)
	for _, c := range contribs {
		cmdDirs = append(cmdDirs, c.CommandDirs...)
	}
	env.Commands = ext.DiscoverCommands(cmdDirs)

	// Hooks: each plugin's hook file, registered into one set. A relative hook
	// command is resolved against the plugin's own root (not the user's cwd).
	for _, c := range contribs {
		if c.HooksFile != "" {
			_ = ext.LoadHooksInto(env.Hooks, c.HooksFile, c.Root)
		}
	}
	return env
}

// ApplyTo wires the environment onto a loop: the MCP dispatch map onto the
// executor, the hooks onto the loop, and the skills section appended to the loop's
// first-turn instructions (after any GEMINI.md/CLAUDE.md/AGENTS.md content).
func (e *Environment) ApplyTo(l *Loop) {
	if l == nil {
		return
	}
	if len(e.MCPDispatch) > 0 {
		l.Exec.MCP = e.MCPDispatch
	}
	if len(e.MCPDeferred) > 0 {
		l.Exec.MCPDeferred = e.MCPDeferred
	}
	if e.Hooks != nil && e.Hooks.Any() {
		if l.Exec != nil && l.Exec.WS != nil {
			e.Hooks.SetSandboxOutcome(
				sandbox.Outcome{State: l.Exec.Sandbox, CommandsAllowed: l.Exec.CommandRefusal == nil},
				true,
				l.Exec.WS.Root,
				l.Exec.Home,
			)
		} else {
			// Fail closed (SBX-6): never leave hooks unsandboxed when Executor or WS is nil.
			e.Hooks.SetSandboxOutcome(sandbox.Outcome{CommandsAllowed: false}, true, "", "")
		}
		l.Hooks = e.Hooks
	}
	if e.SkillsText != "" {
		if strings.TrimSpace(l.Instructions) == "" {
			l.Instructions = e.SkillsText
		} else {
			l.Instructions = l.Instructions + "\n\n" + e.SkillsText
		}
	}
}

// Close releases every MCP connection and registered closer the environment opened.
func (e *Environment) Close() {
	if e == nil {
		return
	}
	if e.stopSweep != nil {
		close(e.stopSweep)
		e.stopSweep = nil
	}
	for _, c := range e.mcpConns {
		c.Close()
	}
	for i := len(e.closers) - 1; i >= 0; i-- {
		e.closers[i]()
	}
	e.closers = nil
}

// startIdleSweep stops idle stdio MCP servers after the configured timeout
// (EXT-2), re-dialed lazily on the next call. HTTP servers are never swept.
func (e *Environment) startIdleSweep(idle time.Duration) {
	if len(e.mcpConns) == 0 || idle <= 0 {
		return
	}
	e.stopSweep = make(chan struct{})
	stop := e.stopSweep
	conns := e.mcpConns
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case now := <-t.C:
				for _, c := range conns {
					c.conn.closeIfIdle(now, idle)
				}
			}
		}
	}()
}

// mcpIdleTimeout reads the configured stdio-MCP idle-stop timeout (EXT-2,
// mcp.idle_timeout_minutes, default 10) from user/repo config and env overrides.
// A bad or non-positive value falls back to 10 minutes.
func mcpIdleTimeout(r *config.Resolver) time.Duration {
	if r == nil {
		r = config.New().WithEnv(os.Getenv)
	}
	v, err := r.Get("mcp.idle_timeout_minutes")
	if err != nil {
		return 10 * time.Minute
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n <= 0 {
		return 10 * time.Minute
	}
	return time.Duration(n) * time.Minute
}
