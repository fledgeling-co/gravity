package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/outcome"
)

// printHelp renders gcloud-shaped man-page help sections (CLI-7: NAME,
// SYNOPSIS, DESCRIPTION, FLAGS, GLOBAL FLAGS, EXAMPLES) backed by cli.Registry
// (CLI-4) so `gty help` and `gty help <group>` share one source of truth.
func printHelp(group string, w io.Writer) int {
	if group != "" {
		cmd, ok := cli.LookupCommand(group)
		if !ok {
			fmt.Fprintf(w, "unknown command group %q — run `gty help` to see all command groups\n", group)
			return outcome.ExitUsage
		}
		fmt.Fprintf(w, "NAME\n    gty %s — %s\n\n", cmd.Group, cmd.Purpose)
		if len(cmd.Subcommands) > 0 {
			fmt.Fprintf(w, "SYNOPSIS\n    gty %s <%s> [POSITIONAL...] [FLAGS]\n\n", cmd.Group, strings.Join(cmd.Subcommands, "|"))
		} else {
			fmt.Fprintf(w, "SYNOPSIS\n    gty %s [POSITIONAL...] [FLAGS]\n\n", cmd.Group)
		}
		fmt.Fprintf(w, "DESCRIPTION\n    %s.\n\n", cmd.Purpose)
		fmt.Fprintf(w, "FLAGS\n    Use --flag=value and --flag / --no-flag (long flags only).\n\n")
		fmt.Fprintf(w, "GLOBAL FLAGS\n    %s\n\n", formatGlobalFlags())
		fmt.Fprintf(w, "EXAMPLES\n    gty %s", cmd.Group)
		if len(cmd.Subcommands) > 0 {
			fmt.Fprintf(w, " %s", cmd.Subcommands[0])
		}
		fmt.Fprintln(w)
		return outcome.ExitDone
	}

	fmt.Fprintln(w, "NAME")
	fmt.Fprintln(w, "    gty — Gravity, a coding agent for Gemini models")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "SYNOPSIS")
	fmt.Fprintln(w, "    gty [FLAGS]")
	fmt.Fprintln(w, "    gty -p \"<prompt>\" [FLAGS]")
	fmt.Fprintln(w, "    gty GROUP [COMMAND] [POSITIONAL...] [FLAGS]")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "DESCRIPTION")
	fmt.Fprintln(w, "    Gravity runs an interactive terminal UI or a headless coding-agent loop in")
	fmt.Fprintln(w, "    one binary, with OS sandboxing, explicit permission modes, MCP tools, ACP")
	fmt.Fprintln(w, "    support, and Gemini API commands.")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "COMMANDS")
	for _, c := range cli.Registry {
		if c.Group == "" {
			continue
		}
		label := c.Group
		if len(c.Subcommands) > 0 {
			label += " (" + strings.Join(c.Subcommands, ", ") + ")"
		}
		fmt.Fprintf(w, "    %-38s %s\n", label, c.Purpose)
	}
	fmt.Fprintln(w)
	fmt.Fprintln(w, "FLAGS")
	fmt.Fprintln(w, "    -c, --continue                 Resume the most recent session in this directory")
	fmt.Fprintln(w, "    -r, --resume[=<id|title>]      Resume a session (opens picker when no target is given)")
	fmt.Fprintln(w, "    -p, --prompt=<text>            Run one task headless without the TUI")
	fmt.Fprintln(w, "    --output-format=<fmt>          Headless output: text, json, stream-json")
	fmt.Fprintln(w, "    --permission=<mode>            Permission mode: ask, accept-edits, auto, plan")
	fmt.Fprintln(w, "    --backend=<name>               Backend override: subscription, api-key, gateway")
	fmt.Fprintln(w, "    --review                       Run a read-only diff review pass after a passing run")
	fmt.Fprintln(w, "    --attempts=<1..5>              Run N independent attempts and report pass@1 vs selected")
	fmt.Fprintln(w, "    --attempts-models=<m1,m2>      Comma-separated models for multi-attempt runs")
	fmt.Fprintln(w, "    --screen-reader                Linear append-only accessible transcript mode")
	fmt.Fprintln(w, "    --no-sandbox                   Run commands without an OS sandbox (recorded)")
	fmt.Fprintln(w, "    --host-is-sandboxed            Declare an external container/VM sandbox")
	fmt.Fprintln(w, "    --no-splash                    Skip the TUI launch animation")
	fmt.Fprintln(w, "    --log-file=<path>              Write redacted JSON-line diagnostics to path")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "GLOBAL FLAGS")
	fmt.Fprintf(w, "    %s\n\n", formatGlobalFlags())
	fmt.Fprintln(w, "EXAMPLES")
	fmt.Fprintln(w, "    gty")
	fmt.Fprintln(w, "    gty -p \"fix the failing test in ./internal/edit\" --permission=auto")
	fmt.Fprintln(w, "    gty research \"compare Go 1.26 GC changes\" --max --timeout=90m")
	fmt.Fprintln(w, "    gty doctor --bundle")
	fmt.Fprintln(w, "    gty help research")
	return outcome.ExitDone
}

func formatGlobalFlags() string {
	parts := make([]string, len(cli.GlobalFlags))
	for i, f := range cli.GlobalFlags {
		parts[i] = "--" + f
	}
	return strings.Join(parts, ", ")
}
