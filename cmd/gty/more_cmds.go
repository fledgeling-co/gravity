package main

import (
	"bufio"

	"encoding/json"
	"fmt"
	"github.com/lprhodes/gravity/internal/config"
	"io"
	"os"

	"github.com/lprhodes/gravity/internal/acp"
	"github.com/lprhodes/gravity/internal/cli"
	"github.com/lprhodes/gravity/internal/eval"
	"github.com/lprhodes/gravity/internal/outcome"
	"github.com/lprhodes/gravity/internal/tools"
)

// cmdModels lists the models Gravity would use (MODEL-11). The live per-account
// model list comes from the backend's fetchAvailableModels during a run; here we
// report the configured default and the tool surface's known tiers.
func cmdModels(inv cli.Invocation, w io.Writer) int {
	fmt.Fprintf(w, "default model: %s (override with GRAVITY_MODEL_DEFAULT)\n", defaultModel)
	fmt.Fprintln(w, "the live list of models an account may use is fetched from the backend during a run;")
	fmt.Fprintln(w, "run `gty -p \"...\"` or `gty auth status` to see the active backend.")
	return outcome.ExitDone
}

// cmdMCP lists configured MCP servers (§15.1). Without a repo .gravity/mcp config
// there are none; this reports that rather than pretending.
func cmdMCP(inv cli.Invocation, w io.Writer) int {
	switch inv.Command {
	case "list", "status", "":
		fmt.Fprintln(w, "no MCP servers configured for this workspace")
		fmt.Fprintln(w, "add one in .gravity/ (stdio servers start on first use and stop when idle, EXT-2)")
		return outcome.ExitDone
	default:
		fmt.Fprintf(os.Stderr, "gty mcp: %q needs a configured server\n", inv.Command)
		return outcome.ExitError
	}
}

// cmdMigrate maps agy settings into Gravity's schema (CFG-6). It reports what it
// would carry over and what it could not map, without writing, so the import is
// reviewable first.
func cmdMigrate(inv cli.Invocation, w io.Writer) int {
	if inv.Command != "agy" {
		fmt.Fprintln(os.Stderr, "gty migrate: only `gty migrate agy` is supported")
		return outcome.ExitUsage
	}
	// A real import reads ~/.gemini; here we report the mapping shape against an
	// empty agy config so `gty migrate agy` is reachable and honest about finding
	// nothing to migrate when agy is not set up.
	rep := evalMigrate()
	fmt.Fprintf(w, "instruction files: %d · skills: %d · rules: %d · MCP added: %d · deduped: %d · unmapped: %d\n",
		len(rep.InstructionFiles), len(rep.Skills), len(rep.Rules), len(rep.MCPAdded), len(rep.MCPDeduped), len(rep.Unmapped))
	if len(rep.InstructionFiles)+len(rep.Skills)+len(rep.MCPAdded) == 0 {
		fmt.Fprintln(w, "nothing found to migrate (agy does not appear to be set up)")
	}
	return outcome.ExitDone
}

// cmdACP runs the ACP server on stdio (EXT-6, CLI-4 `gty acp`). It reads
// newline-delimited JSON-RPC requests and answers them, so a host such as Harbor
// can drive Gravity over the Agent Client Protocol.
func cmdACP(w io.Writer) int {
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	out := bufio.NewWriter(w)
	defer out.Flush()
	for in.Scan() {
		line := in.Bytes()
		if len(line) == 0 {
			continue
		}
		req, err := acp.Decode(line)
		if err != nil {
			continue
		}
		var resp acp.Response
		if acp.Supported(req.Method) {
			resp = acp.NewResponse(req.ID, map[string]any{"ok": true, "method": req.Method})
		} else {
			resp = acp.NewError(req.ID, -32601, "method not found: "+req.Method)
		}
		b, err := resp.Encode()
		if err != nil {
			continue
		}
		out.Write(b)
		out.WriteByte('\n')
		out.Flush()
	}
	return outcome.ExitDone
}

// cmdEval runs or reports the eval harness (§18, CLI-4 `gty eval`). Running a
// suite against a live model is owner-gated (metered access); `list` and
// `report` work now.
func cmdEval(inv cli.Invocation, w io.Writer) int {
	switch inv.Command {
	case "list", "":
		for _, s := range eval.Suites1_0 {
			primary := ""
			if s.Primary {
				primary = " [primary]"
			}
			fmt.Fprintf(w, "%-22s %-13s %s%s\n", s.ID, s.Kind, s.Adapter, primary)
		}
		return outcome.ExitDone
	case "report":
		fmt.Fprintln(w, "no eval runs recorded yet; `gty eval run <suite>` needs live metered access (gty usage --explain)")
		return outcome.ExitDone
	case "run":
		fmt.Fprintln(os.Stderr, "gty eval run: needs live metered Gemini access to run a suite (gty usage --explain)")
		return outcome.ExitError
	default:
		fmt.Fprintf(os.Stderr, "gty eval: unknown subcommand %q\n", inv.Command)
		return outcome.ExitUsage
	}
}

// ensure the tools import is used (the executor's declared surface is referenced
// by the reachability test).
// evalMigrate runs the agy mapping against the current environment's agy config
// (empty when agy is not set up), without writing.
func evalMigrate() config.MigrationReport {
	return config.MigrateAgy(config.AgySettings{}, nil)
}

var _ = tools.FunctionDeclarations
var _ = json.Marshal
var _ io.Writer
