package main

import (
	"context"
	"fmt"
	"os"

	"github.com/lprhodes/gravity/internal/agydrive"
	"github.com/lprhodes/gravity/internal/outcome"
	"github.com/lprhodes/gravity/internal/runtime"
)

// driveAgyEnabled reports whether the subscription path drives the real agy binary
// (MODEL-9) — the default — rather than the present-as-agy reconstruct transport.
// subscription.drive_agy=false selects the reconstruct fallback.
func driveAgyEnabled() bool { return setting("subscription.drive_agy") != "false" }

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
// agy's — real transport, real telemetry, nothing reconstructed. It drives agy
// against its REAL ~/.gemini (so auth, folder trust and MCP work natively) and
// adds gravity's tools over the ACP session, steering agy to them with the prompt
// addendum. The permission layer is the control: skip-permissions stays off and
// AllowOnly admits only gravity's own tools, so agy's built-ins and the user's
// other MCP tools are refused at approval even though they are present. It returns
// a gravity exit code.
func runDriveAgy(cwd, userPrompt, mode string) int {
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

	ctx := context.Background()
	// Real ~/.gemini (empty geminiDir), skip-permissions OFF: agy announces each
	// tool run as a permission request, and AllowOnly admits only gravity's tools.
	sess, err := agydrive.Spawn(ctx, agyPath, "", false)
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
	// gravity's tools are added over the ACP session (not the user's config), so
	// the user's real setup is untouched; the prompt addendum steers agy to them.
	servers := []agydrive.MCPServer{{
		Name:    "gravity",
		Command: gtyPath,
		Args:    []string{"__acp-tools", "--cwd", cwd, "--mode", mode},
	}}
	sid, err := c.NewSession(ctx, cwd, servers, agydrive.ToolGuidance)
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
