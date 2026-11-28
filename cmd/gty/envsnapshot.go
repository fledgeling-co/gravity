package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/fledgeling-co/gravity/internal/config"
	"github.com/fledgeling-co/gravity/internal/edit"
	gloop "github.com/fledgeling-co/gravity/internal/loop"
	"github.com/fledgeling-co/gravity/internal/shell"
)

// envSnapshot runs the turn-0 environment probe (LOOP-7) in cwd and returns its
// capped output for the loop's first turn: pwd, dir listing, git branch/status
// and the toolchain versions present. A failure returns "" — the run proceeds
// without the snapshot rather than not running.
func envSnapshot(cwd string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	r := shell.New()
	res := r.Run(ctx, gloop.EnvSnapshotCommand(), shell.Options{Dir: cwd, Timeout: 10 * time.Second})
	out := res.Output
	const cap = 4000
	if len(out) > cap {
		out = out[:cap] + "…"
	}
	return out
}

// userLSPConfigPath returns the trusted user-only LSP override file under
// $XDG_CONFIG_HOME/gravity/lsp.json (EDIT-11). Untrusted repository files are
// never consulted for LSP binary paths.
func userLSPConfigPath() string {
	return filepath.Join(config.ConfigDir(), "lsp.json")
}

// lspServers returns the multi-language LSP servers detected on PATH merged
// with any user-only overrides (EDIT-8, EDIT-11). Returns nil when `lsp.enabled`
// is false. Performs PATH lookup only — zero LSP processes are spawned here
// (PERF-1..3).
func lspServers() []edit.LSPServer {
	enabled := setting("lsp.enabled") != "false"
	return resolveLSPServers(enabled, userLSPConfigPath(), exec.LookPath)
}

func resolveLSPServers(enabled bool, userOverridePath string, lookPath func(string) (string, error)) []edit.LSPServer {
	if !enabled {
		return nil
	}
	detected := edit.DetectLSPServersWithLookup(lookPath)
	custom, err := edit.LoadUserLSPConfig(userOverridePath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gty: ignoring invalid user LSP config %s: %v\n", userOverridePath, err)
		return detected
	}
	if len(custom) == 0 {
		return detected
	}
	merged, err := edit.MergeCustomLSPServers(detected, custom, lookPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gty: ignoring invalid user LSP override in %s: %v\n", userOverridePath, err)
		return detected
	}
	return merged
}
