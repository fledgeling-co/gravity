package main

import (
	"context"
	"fmt"
	"os"

	"github.com/lprhodes/gravity/internal/agydrive"
	"github.com/lprhodes/gravity/internal/loop"
	"github.com/lprhodes/gravity/internal/outcome"
	"github.com/lprhodes/gravity/internal/runtime"
	"github.com/lprhodes/gravity/internal/toolserver"
)

// cmdACPTools serves gravity's tools over MCP on stdio (MODEL-9): the driven agy
// spawns `gty __acp-tools --cwd <dir> --mode <mode>` as the session's only MCP
// server, so agy's model calls gravity's tools and this process runs them through
// gravity's gate (GatedHost) and executor. It is internal (the `__` prefix) and
// not a user-facing command; the drive orchestration builds its argv.
//
// The surface is gravity's core action tools only (a zero ToolSurface) — no
// mcp_invoke, tool_search or delegate — so a driven session cannot reach the
// user's MCP servers or spawn subagents; it replaces agy's base file/shell tools
// and nothing more. Policy, sandbox, redaction and hooks are wired exactly as a
// normal run, so the gate here is the same gate the loop applies.
func cmdACPTools(args []string) int {
	cwd, mode := "", ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--cwd":
			if i+1 < len(args) {
				cwd = args[i+1]
				i++
			}
		case "--mode":
			if i+1 < len(args) {
				mode = args[i+1]
				i++
			}
		}
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	if mode == "" {
		mode = defaultPermission()
	}

	l, err := runtime.AssembleLoop(cwd, nil, "", "", loop.Budget{})
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return outcome.ExitError
	}
	applySandbox(l.Exec)               // sandbox.mode (SBX-5)
	l.Exec.Redactor = redactorFor(cwd) // WS-6/SEC-2: one redaction path
	l.Exec.Rescan = secretRescan(cwd)
	l.Policy = loadPolicy(cwd)            // POL-1
	l.Exec.Network = networkFor(l.Policy) // SBX-4
	l.Exec.LSP = lspServers()             // EDIT-8

	// No buildEnvironment here: it pulls plugin marketplaces and dials gty's own
	// MCP servers (tens of seconds), which would stall this server's first
	// tools/list past agy's MCP connect timeout, so agy would see no gravity tools.
	// The server must answer instantly and serve only gravity's core action tools;
	// hooks are not wired on this path for the same reason.
	host := agydrive.NewGatedHost(l.Exec, runtime.PermissionMode(mode), l.Policy, nil, runtime.ToolSurface{})
	if err := toolserver.Serve(context.Background(), os.Stdin, os.Stdout, host); err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return outcome.ExitError
	}
	return 0
}
