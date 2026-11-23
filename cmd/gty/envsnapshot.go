package main

import (
	"context"
	"time"

	gloop "github.com/lprhodes/gravity/internal/loop"
	"github.com/lprhodes/gravity/internal/shell"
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
