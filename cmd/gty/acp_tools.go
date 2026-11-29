package main

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/fledgeling-co/gravity/internal/agydrive"
	"github.com/fledgeling-co/gravity/internal/ext"
	"github.com/fledgeling-co/gravity/internal/loop"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/policy"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/sandbox"
	"github.com/fledgeling-co/gravity/internal/toolserver"
)

// buildACPToolsArgs constructs the argv for `gty __acp-tools`, forwarding
// repeatable `--add-dir` companion directories so the child tool server sees
// the exact same MultiWorkspace roots as the parent session (WS-7), and the
// run's boundary flags — the --config profile (CFG-2) and an explicit
// --no-sandbox / --host-is-sandboxed declaration (SBX-5) — so the tool server
// enforces the same configuration and sandbox decision as the parent.
func buildACPToolsArgs(cwd, mode, approvalSock string, addDirs []string) []string {
	args := []string{"__acp-tools", "--cwd", cwd, "--mode", mode}
	if approvalSock != "" {
		args = append(args, "--approval-sock", approvalSock)
	}
	for _, d := range addDirs {
		if d = strings.TrimSpace(d); d != "" {
			args = append(args, "--add-dir", d)
		}
	}
	if c := strings.TrimSpace(selectedConfig); c != "" {
		args = append(args, "--config="+c)
	}
	switch flagLayer["sandbox.mode"] {
	case "none":
		args = append(args, "--no-sandbox")
	case "host":
		args = append(args, "--host-is-sandboxed")
	}
	return args
}

// acpToolsBoundary is the boundary a parent forwarded to `gty __acp-tools`.
type acpToolsBoundary struct {
	Config          string
	NoSandbox       bool
	HostIsSandboxed bool
}

// parseACPToolsBoundary reads the forwarded --config / --no-sandbox /
// --host-is-sandboxed flags from __acp-tools argv.
func parseACPToolsBoundary(args []string) acpToolsBoundary {
	var b acpToolsBoundary
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--config":
			if i+1 < len(args) {
				b.Config = strings.TrimSpace(args[i+1])
				i++
			}
		case strings.HasPrefix(a, "--config="):
			b.Config = strings.TrimSpace(strings.TrimPrefix(a, "--config="))
		case a == "--no-sandbox":
			b.NoSandbox = true
		case a == "--host-is-sandboxed":
			b.HostIsSandboxed = true
		}
	}
	return b
}

// apply records the forwarded boundary as this process's settings, exactly
// as the parent's top-level flags would have.
func (b acpToolsBoundary) apply() {
	if b.Config != "" {
		selectedConfig = b.Config
	}
	if flagLayer == nil {
		flagLayer = map[string]string{}
	}
	switch {
	case b.NoSandbox:
		flagLayer["sandbox.mode"] = "none"
	case b.HostIsSandboxed:
		flagLayer["sandbox.mode"] = "host"
	}
}

// parseACPToolsArgs parses argv passed to `gty __acp-tools`.
func parseACPToolsArgs(args []string) (cwd, mode, approvalSock string, addDirs []string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--cwd":
			if i+1 < len(args) {
				cwd = args[i+1]
				i++
			}
		case strings.HasPrefix(a, "--cwd="):
			cwd = strings.TrimPrefix(a, "--cwd=")
		case a == "--mode":
			if i+1 < len(args) {
				mode = args[i+1]
				i++
			}
		case strings.HasPrefix(a, "--mode="):
			mode = strings.TrimPrefix(a, "--mode=")
		case a == "--approval-sock":
			if i+1 < len(args) {
				approvalSock = args[i+1]
				i++
			}
		case strings.HasPrefix(a, "--approval-sock="):
			approvalSock = strings.TrimPrefix(a, "--approval-sock=")
		case a == "--add-dir":
			if i+1 < len(args) {
				if d := strings.TrimSpace(args[i+1]); d != "" {
					addDirs = append(addDirs, d)
				}
				i++
			}
		case strings.HasPrefix(a, "--add-dir="):
			if d := strings.TrimSpace(strings.TrimPrefix(a, "--add-dir=")); d != "" {
				addDirs = append(addDirs, d)
			}
		}
	}
	return cwd, mode, approvalSock, addDirs
}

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
	cwd, mode, approvalSock, addDirs := parseACPToolsArgs(args)
	parseACPToolsBoundary(args).apply()
	if len(addDirs) == 0 && len(runAddDirs) > 0 {
		addDirs = append([]string(nil), runAddDirs...)
	}
	if cwd == "" {
		cwd, _ = os.Getwd()
	}
	// The tool server serves one workspace: settings resolve against its --cwd
	// (CFG-3 narrowing of the target repo), not this process's launch directory.
	defer useSettingsDir(cwd)()
	if mode == "" {
		mode = defaultPermission()
	}
	pol, perr := loadPolicy(cwd) // POL-1: fail closed on an unreadable policy
	if perr != nil {
		fmt.Fprintln(os.Stderr, "gty:", perr)
		return outcome.ExitError
	}

	l, err := runtime.AssembleLoop(cwd, nil, "", "", loop.Budget{})
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return outcome.ExitError
	}
	applySandboxIn(l.Exec, cwd)        // sandbox.mode (SBX-5)
	l.Exec.Redactor = redactorFor(cwd) // WS-6/SEC-2: one redaction path
	l.Exec.Rescan = secretRescan(cwd)
	l.Policy = pol                        // POL-1
	l.Exec.Network = networkFor(l.Policy) // SBX-4
	l.Exec.LSP = lspServers()             // EDIT-8/11
	l.Exec.CollapsePassingTests = collapsePassingTestsEnabled()
	wave2Close, werr := wireWave2Loop(l, cwd, addDirs, nil)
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
		// SBX-6: the full outcome distinguishes an explicit --no-sandbox from an
		// unavailable sandbox, and hooks refuse to run unwrapped otherwise.
		hooks.SetSandboxOutcome(sandbox.Outcome{State: l.Exec.Sandbox, CommandsAllowed: l.Exec.CommandRefusal == nil}, true, l.Exec.WS.Root, l.Exec.Home)
	}
	host := agydrive.NewGatedHost(l.Exec, runtime.PermissionMode(mode), l.Policy, hooks, runtime.ToolSurface{})
	if approvalSock != "" {
		host.Approve = agydrive.ApprovalClient(approvalSock)
	}
	// Wire POL-3 auto-mode reviewer onto driven agy's GatedHost too: local
	// sandboxed commands run directly under crossing mode, while boundary-
	// crossing commands are reviewed by the model when an API key is available
	// or fail closed to approval otherwise.
	if revMode := autoReviewerModeIn(cwd); revMode != "false" {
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
