🫥
VERDICT: B
CONFIDENCE: high

### Ranking
- **B** — the only option that meets "start on first use, not at launch" (docs/prd.md:436), "1 process" at idle (docs/prd.md:611) and M5's "idle footprint unchanged with 18 configured servers" (docs/prd.md:669).
- **A** — a real saving on long runs, but every launch still forks every stdio server, so EXT-2's first clause, PERF-3 and the M5 acceptance all stay failed.
- **C** — EXT-2 is a must and nothing but work blocks it, so "documented refinement" is the same component-level "done" the earlier audits caught.

### Why
`LoadMCP` dials every configured server and holds each connection for the run (internal/runtime/mcp.go:35-45), and both the TUI and headless paths apply that environment (internal/runtime/environment.go:59, cmd/gty/main.go:162, cmd/gty/main.go:282). The `Manager` cited as EXT-2's evidence only flips a `started` bool and spawns or kills nothing (internal/mcp/mcp.go:51-61, 83-87); it has no non-test caller, and `mcp.idle_timeout_minutes` is defined but never read (internal/config/config.go:74). B is cheaper than it looks: above the threshold the declared surface is already just `tool_search` + `mcp_invoke` (internal/runtime/mcp.go:110-116), so a cached manifest only has to feed the search index (internal/runtime/executor.go:501) and the count. The dispatch route holds a live `client` (internal/runtime/mcp.go:60-63), so B must swap it for a lazy handle that dials on first call and that the idle sweep can close and reopen; the HTTP path stays as it is (internal/mcp/client.go:252). The honest verdict is that the PRD is not 100% implemented: the ledger marks EXT-2 `done` while its own evidence says the loop does not do it (docs/goals/requirements.tsv:83), and the wiring table's "genuine gaps" list of two rows (docs/wiring-status.md:67-68) is incomplete, as below.

### Gaps you found
Read in full: docs/prd.md, docs/goals/requirements.tsv, docs/wiring-status.md, internal/runtime/mcp.go, internal/mcp/mcp.go. Read in part: internal/runtime/environment.go, executor.go, internal/mcp/client.go, scripts/perf-check.sh. Caller claims come from a grep of non-test `.go` files.

- **EXT-2** — internal/mcp/mcp.go:51: `Manager` is bookkeeping with no process control and no caller.
- **EXT-3** — internal/runtime/executor.go:501: retrieval is substring word-count matching; the PRD asks for native `defer_loading` and a recall measurement on the owner's servers (docs/prd.md:437), and neither exists.
- **EXT-4** — internal/mcp/mcp.go:95: `Session` has no non-test caller, so there is no mid-session add path.
- **PERF-3 / PERF-9** — scripts/perf-check.sh:3: only binary size is measured; the script says PERF-1 and PERF-3 "need a process sampler". PERF-1..6 are marked done on a budget table (docs/goals/requirements.tsv:128-133).
- **CTX-3/4/5** — internal/ctx/ctx.go:53, internal/ctx/compact.go:14 and :24: `MaskBatch`, `ShouldCompact` and `CompactionSplit` have no non-test caller, so the loop never masks or compacts.
- **LOOP-3** — internal/loop/loop.go:26: `DeterministicNextSpeaker` has no caller; no next-speaker check or auto-continuation runs.
- **LOOP-5(b)** — internal/loop/loop.go:92: `RepeatedChunk` has no caller; only the identical-calls layer is wired.
- **LOOP-7** — internal/loop/turn.go:41: `EnvSnapshotCommand` has no caller; no turn-0 snapshot.
- **AGENT-1..4, VER-2/3, LOOP-10** — no non-test reference to `agents.` or `verify.` in internal/runtime or cmd/gty; `delegate`, `--review` and `--attempts` are not driven.
- **GAPI-1/2** — no non-test `gemapi.` caller anywhere, which is wider than the "in-loop dispatch" gap the wiring table records (docs/wiring-status.md:68).
- **EDIT-8** — internal/edit/lsp.go:24: `LSPServer` is never constructed outside tests.
- **TUI-13** — internal/tui/screenreader.go:21: `NewScreenReader` has no caller.
- **SBX-6** — internal/mcp/client.go:86: stdio servers start with a bare `exec.Command`; `MCPScope` (internal/sandbox/network.go:55) is not applied. This is a should.
- **EVAL-6** — `ScanForLeak` has no non-test caller.
- **Minor, matters for B** — internal/mcp/client.go:179-184: `Close` kills without `Wait`, so each idle-stop would leave a zombie until exit.

### What would change my mind
If the owner's 18 servers are all reached through the HTTP router in practice, so no stdio server is ever configured, A's residual cost is zero and B is over-building. Equally, if the "no non-test caller" findings turn out to be wired through names my grep missed, the 100% verdict gets closer to true, though EXT-2 still fails.

### Better option (only if one exists)
B with three refinements: key the manifest cache on a hash of the server's command, args and env; on a cache miss, dial, list and close immediately instead of holding the process; and re-list on the first real dial so drift lands in the deferred index, as EXT-4 requires (docs/prd.md:438). Add a PERF-3 process-count check with 18 configured stdio fixtures as EXT-2's evidence, so the ledger row rests on a measurement.
