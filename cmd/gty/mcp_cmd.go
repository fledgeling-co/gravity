package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/lprhodes/gravity/internal/cli"
	"github.com/lprhodes/gravity/internal/config"
	"github.com/lprhodes/gravity/internal/mcp"
	"github.com/lprhodes/gravity/internal/outcome"
	"github.com/lprhodes/gravity/internal/runtime"
)

// mcpConfigPath is the MCP server config: the repo's .gravity/mcp.json when
// present (per-project servers), else the global one under the config dir.
func mcpConfigPath() string {
	if cwd, err := os.Getwd(); err == nil {
		repo := filepath.Join(config.RepoOverrideDir(cwd), "mcp.json")
		if _, err := os.Stat(repo); err == nil {
			return repo
		}
	}
	return filepath.Join(config.ConfigDir(), "mcp.json")
}

// globalMCPConfigPath is where `gty mcp add/remove` writes (the global config).
func globalMCPConfigPath() string { return filepath.Join(config.ConfigDir(), "mcp.json") }

// loadMCPForLoop dials the configured MCP servers and returns the dispatch map,
// the model tool declarations, and a close func. It is best-effort: a server that
// will not dial is skipped (EXT-1).
func loadMCPForLoop() (map[string]runtime.MCPRoute, []runtime.MCPDecl, func()) {
	cfg, err := mcp.LoadConfig(mcpConfigPath())
	if err != nil || cfg == nil || len(cfg.Servers) == 0 {
		return nil, nil, func() {}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	dispatch, decls, conns := runtime.LoadMCPExported(ctx, cfg, os.Environ())
	cancel()
	closer := func() {
		for _, c := range conns {
			c.Client.Close()
		}
	}
	return dispatch, decls, closer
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
