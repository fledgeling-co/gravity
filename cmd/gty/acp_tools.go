package main

import (
	"context"
	"fmt"
	"os"

	"github.com/fledgeling-co/gravity/internal/agydrive"
	"github.com/fledgeling-co/gravity/internal/ext"
	"github.com/fledgeling-co/gravity/internal/loop"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/policy"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/toolserver"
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
	cwd, mode, approvalSock := "", "", ""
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
		case "--approval-sock":
			if i+1 < len(args) {
				approvalSock = args[i+1]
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
	l.Exec.LSP = lspServers()             // EDIT-8/11
	l.Exec.CollapsePassingTests = collapsePassingTestsEnabled()
	wave2Close, werr := wireWave2Loop(l, cwd, runAddDirs, nil)
	if werr != nil {
		fmt.Fprintln(os.Stderr, "gty:", werr)
		return outcome.ExitError
	}
	defer wave2Close()

	// Load lifecycle hooks (EXT-9) the light way: enumerate the local plugin store
	// and read each plugin's hook file. This is the hook half of buildEnvironment
	// without its slow parts (no marketplace pull, no MCP dialing), so the server
	// still answers tools/list instantly while pre/post_tool hooks still gate the
	// driven agy's tool calls. A hook file that fails to parse is reported on
	// stderr rather than silently skipped, so a missing gate is visible.
	hooks := acpToolHooks()
	if l.Exec != nil && l.Exec.WS != nil {
		hooks.SetSandbox(l.Exec.Sandbox, l.Exec.WS.Root, l.Exec.Home)
	}
	host := agydrive.NewGatedHost(l.Exec, runtime.PermissionMode(mode), l.Policy, hooks, runtime.ToolSurface{})
	if approvalSock != "" {
		host.Approve = agydrive.ApprovalClient(approvalSock)
	}
	// Wire POL-3 auto-mode reviewer onto driven agy's GatedHost too: local
	// sandboxed commands run directly under crossing mode, while boundary-
	// crossing commands are reviewed by the model when an API key is available
	// or fail closed to approval otherwise.
	if revMode := autoReviewerMode(); revMode != "false" {
		host.ReviewAll = revMode == "all"
		if apiKey := resolveAPIKey(); apiKey != "" {
			mid := defaultModelID()
			if tr, err := runtime.BuildAPIKeyTransport(nil, apiHost(), mid, apiKey, false, runtime.ToolSurface{}); err == nil {
				tr.Retry = retryPolicy()
				host.Reviewer = runtime.ModelReviewer(tr, mid)
			}
		}
		if host.Reviewer == nil {
			host.Reviewer = func(context.Context, model.FunctionCall) (policy.Review, error) {
				return policy.Review{}, fmt.Errorf("no API-key reviewer configured for sandbox-crossing command in auto mode")
			}
		}
	}
	if err := toolserver.Serve(context.Background(), os.Stdin, os.Stdout, host); err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return outcome.ExitError
	}
	return 0
}

// acpToolHooks loads plugin lifecycle hooks from the local plugin store only — no
// marketplace pull and no MCP dialing — so the tool server starts instantly while
// still running the pre/post_tool hooks that gate tool calls on a normal run.
func acpToolHooks() *ext.Hooks {
	h := ext.NewHooks()
	store, err := openPluginStore()
	if err != nil || store == nil {
		return h
	}
	for _, c := range store.Contributions() {
		if c.HooksFile == "" {
			continue
		}
		if err := ext.LoadHooksInto(h, c.HooksFile, c.Root); err != nil {
			fmt.Fprintf(os.Stderr, "gty: a plugin hook file failed to load, its gate will not run: %v\n", err)
		}
	}
	return h
}
