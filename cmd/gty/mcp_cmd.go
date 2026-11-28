package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/config"
	"github.com/fledgeling-co/gravity/internal/mcp"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/sandbox"
)

// mcpConfigPath returns the trusted user MCP config under the config dir.
// Untrusted repository `.gravity/mcp.json` files are never auto-loaded or
// allowed to replace the user's config, because stdio MCP entries spawn local
// executables (SBX-6, trust boundary).
func mcpConfigPath() string {
	return globalMCPConfigPath()
}

// globalMCPConfigPath is where `gty mcp add/remove` writes (the global config).
func globalMCPConfigPath() string { return filepath.Join(config.ConfigDir(), "mcp.json") }

// buildEnvironment composes the MCP servers, skills and hooks a run should see
// from the trusted user MCP config and every installed plugin (§15.2). Stdio
// MCP servers run under the active OS sandbox (SBX-6). The caller closes the
// returned environment.
func buildEnvironment(cwd string) *runtime.Environment {
	if cwd != "" {
		repoMCP := filepath.Join(config.RepoOverrideDir(cwd), "mcp.json")
		if _, err := os.Stat(repoMCP); err == nil {
			fmt.Fprintf(os.Stderr, "gty: ignoring untrusted repo MCP config %s (add trusted servers explicitly with gty mcp add)\n", repoMCP)
		}
	}
	store, _ := openPluginStore()
	if store != nil && store.AutoUpdate {
		uctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		if _, uerr := store.Update(uctx); uerr != nil && diagLog != nil {
			diagLog.Info("marketplace auto-update failed", map[string]string{"error": uerr.Error()})
		}
		cancel()
	}
	home, _ := os.UserHomeDir()
	ws := cwd
	if ws != "" {
		if real, err := filepath.EvalSymlinks(ws); err == nil {
			ws = real
		}
	}
	st, refusal := runtime.DecideSandbox(setting("sandbox.mode"))
	pol := loadPolicy(cwd)
	sbxOpts := mcp.SandboxOptions{
		Enforce:   true,
		Outcome:   sandbox.Outcome{State: st, CommandsAllowed: refusal == nil},
		Workspace: ws,
		Home:      home,
		Network:   networkFor(pol),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return runtime.AssembleEnvironmentWithSandbox(ctx, cwd, mcpConfigPath(), store, os.Environ(), sbxOpts)
}

// allModelDecls is every extra function declaration sent to the model beyond the
// core tool set: the MCP tools the environment dialed.
func allModelDecls(env *runtime.Environment) []runtime.MCPDecl {
	if env == nil {
		return nil
	}
	return env.MCPDecls
}

// webSearchEnabled resolves the tools.web_search setting (default true, TOOL-3):
// whether the Gemini built-in google_search / url_context tools are declared.
func webSearchEnabled() bool {
	v, err := configResolver().Get("tools.web_search")
	if err != nil {
		return true
	}
	return v != "false"
}

// cmdMCPManage handles `gty mcp list|status|add|remove` (§15.1).
func cmdMCPManage(inv cli.Invocation, w io.Writer) int {
	switch inv.Command {
	case "list", "status", "":
		cfg, err := mcp.LoadConfig(mcpConfigPath())
		if err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		if len(cfg.Servers) == 0 {
			fmt.Fprintln(w, "no MCP servers configured")
			fmt.Fprintf(w, "add one: gty mcp add <name> --http <url>   or   gty mcp add <name> --stdio <command>\n")
			return outcome.ExitDone
		}
		for _, s := range cfg.Servers {
			target := s.URL
			if s.Transport == mcp.Stdio {
				target = s.Command
			}
			fmt.Fprintf(w, "%s\t%s\t%s\n", s.Name, s.Transport, target)
		}
		return outcome.ExitDone
	case "add":
		if len(inv.Positionals) == 0 {
			fmt.Fprintln(os.Stderr, "gty mcp add: needs a name")
			return outcome.ExitUsage
		}
		name := inv.Positionals[0]
		cfg, _ := mcp.LoadConfig(globalMCPConfigPath())
		var sc mcp.ServerConfig
		if url := inv.Flags["http"]; url != "" {
			sc = mcp.ServerConfig{Name: name, Transport: mcp.HTTP, URL: url}
		} else if cmd := inv.Flags["stdio"]; cmd != "" {
			sc = mcp.ServerConfig{Name: name, Transport: mcp.Stdio, Command: cmd, Args: inv.Positionals[1:]}
		} else {
			fmt.Fprintln(os.Stderr, "gty mcp add: pass --http <url> or --stdio <command>")
			return outcome.ExitUsage
		}
		if err := cfg.AddServer(sc); err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitUsage
		}
		if err := cfg.Save(globalMCPConfigPath()); err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		fmt.Fprintf(w, "added MCP server %s\n", name)
		return outcome.ExitDone
	case "remove":
		if len(inv.Positionals) == 0 {
			fmt.Fprintln(os.Stderr, "gty mcp remove: needs a name")
			return outcome.ExitUsage
		}
		cfg, _ := mcp.LoadConfig(globalMCPConfigPath())
		if !cfg.RemoveServer(inv.Positionals[0]) {
			fmt.Fprintf(os.Stderr, "gty mcp remove: no server named %q\n", inv.Positionals[0])
			return outcome.ExitError
		}
		if err := cfg.Save(globalMCPConfigPath()); err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		fmt.Fprintf(w, "removed MCP server %s\n", inv.Positionals[0])
		return outcome.ExitDone
	default:
		fmt.Fprintf(os.Stderr, "gty mcp: unknown subcommand %q\n", inv.Command)
		return outcome.ExitUsage
	}
}
