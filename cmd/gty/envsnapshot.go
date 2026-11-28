package main

import (
	"context"
	"os/exec"
	"time"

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

// lspServers returns the language servers to diagnose edits with (EDIT-8),
// configured from what is present on PATH. gopls (for .go) is included when
// installed; the list is empty otherwise, so EDIT-8 is a no-op without a server.
func lspServers() []edit.LSPServer {
	var out []edit.LSPServer
	if p, err := exec.LookPath("gopls"); err == nil {
		out = append(out, edit.LSPServer{Langs: []string{".go"}, Command: p, LanguageID: "go"})
	}
	return out
}
