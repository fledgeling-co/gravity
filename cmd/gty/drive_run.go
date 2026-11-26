package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/lprhodes/gravity/internal/agydrive"
	"github.com/lprhodes/gravity/internal/outcome"
	"github.com/lprhodes/gravity/internal/runtime"
)

// driveAgyEnabled reports whether the subscription path drives the real agy binary
// (MODEL-9) — the default — rather than the present-as-agy reconstruct transport.
// subscription.drive_agy=false selects the reconstruct fallback.
func driveAgyEnabled() bool { return setting("subscription.drive_agy") != "false" }

// projectGeminiConfigPresent reports whether the workspace carries a project-level
// .gemini/ directory. agy reads project config in addition to its --gemini-dir, so
// a workspace .gemini/settings.json could re-enable agy's base tools or inject an
// MCP server, defeating the isolated config the drive path relies on. When it is
// present the drive path declines (the caller falls back to reconstruct), because
// the restriction on agy's tools can no longer be guaranteed — and because, with
// no project config, the only MCP server in scope is the one gravity injects over
// the session, so AllowOnly matching gravity's server-qualified names is sound.
func projectGeminiConfigPresent(cwd string) bool {
	_, err := os.Stat(filepath.Join(cwd, ".gemini"))
	return err == nil
}

// coreToolNames is the names of gravity's core action surface: what __acp-tools
// offers to the driven agy and what the permission allowlist admits.
func coreToolNames() []string {
	decls := runtime.ToolSurface{}.Declarations()
	names := make([]string, 0, len(decls))
	for _, d := range decls {
		names = append(names, d.Name)
	}
	return names
}

// runDriveAgy carries out a headless run by driving the real agy binary over ACP
// (MODEL-9). agy makes the model calls, so the request to Google is genuinely
// agy's — real transport, real telemetry, nothing reconstructed — while gravity
// supplies the tools through a gated MCP server (`gty __acp-tools`) and answers
// agy's permission prompts with an allowlist of only gravity's own tools, so a
// built-in that slipped agy's isolated config is refused. It returns a gravity
// exit code.
func runDriveAgy(cwd, userPrompt, mode string) int {
	// Defensive: never drive agy in a workspace with project config that could lift
	// the tool restrictions (the caller also checks this and falls back).
	if projectGeminiConfigPresent(cwd) {
		fmt.Fprintln(os.Stderr, "gty: refusing to drive agy: a project .gemini/ could re-enable agy's tools (set subscription.drive_agy=false or remove it)")
		return outcome.ExitError
	}
	agyPath := agyBinaryPath()
	if agyPath == "" {
		fmt.Fprintln(os.Stderr, "gty: cannot drive agy: the agy binary was not found (set subscription.drive_agy=false to use the reconstruct path)")
		return outcome.ExitError
	}
	gtyPath, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return outcome.ExitError
	}

	dir, cleanup, err := agydrive.BuildConfigDir(cwd, "gravity", gtyPath, []string{"__acp-tools", "--cwd", cwd, "--mode", mode})
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return outcome.ExitError
	}
	defer func() { _ = cleanup() }()

	ctx := context.Background()
	// skip-permissions OFF: agy announces each tool run as a permission request,
	// and AllowOnly admits only gravity's server-qualified tools.
	sess, err := agydrive.Spawn(ctx, agyPath, dir, false)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return outcome.ExitError
	}
	defer func() { _ = sess.Close() }()

	c := sess.Client
	c.OnPermission = agydrive.AllowOnly("gravity", coreToolNames()...)

	if _, err := c.Initialize(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "gty: agy initialize failed:", err)
		return outcome.ExitError
	}
	// gravity's MCP server is declared in the isolated settings.json (so agy's
	// tool-safety monitor treats its tools as supported), not over the session.
	sid, err := c.NewSession(ctx, cwd, nil, agydrive.ToolGuidance)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty: agy session failed:", err)
		return outcome.ExitError
	}
	text, _, err := c.Prompt(ctx, sid, userPrompt)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty: agy prompt failed:", err)
		return outcome.ExitError
	}
	fmt.Fprintln(os.Stdout, text)
	return outcome.ExitDone
}
