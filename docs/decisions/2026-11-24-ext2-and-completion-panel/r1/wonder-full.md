VERDICT: B
CONFIDENCE: high

### Ranking
B — Only option meeting both no-launch-dial and fixed declarations; the cache is the necessary prior knowledge.
A — Captures long-run memory savings, but still forks every stdio server at launch, so it does not meet EXT-2 or the idle budget.
C — Leaves a must-requirement unimplemented while the ledger says done; documentation is not implementation.

### Why
Declarations are fixed in content and order for the whole session ([docs/prd.md](docs/prd.md:309)) and mid-session MCP changes must not alter them ([docs/prd.md](docs/prd.md:438)), so the only way to declare a stdio server's tools without dialing it at launch, as EXT-2 requires ([docs/prd.md](docs/prd.md:436)), is to have learned them earlier — that is B's manifest cache. Today `LoadMCP` dials every configured server and calls `ListTools` at assembly, holding the connections for the run ([internal/runtime/mcp.go](internal/runtime/mcp.go:35)), so A keeps `agy`'s launch-fork behaviour for every short or idle session and breaches PERF-3's one-process idle budget ([docs/prd.md](docs/prd.md:611)), even though its 10-minute sweep would eventually reclaim memory. A already needs most of B's work — a lazy route that can reopen a server on call, replacing the live-client dispatch at [internal/runtime/mcp.go](internal/runtime/mcp.go:48) and the flag-only `Manager` bookkeeping at [internal/mcp/mcp.go](internal/mcp/mcp.go:51) — so B adds only persisting the tool definitions from a successful `ListTools`, keyed by a hash of the server config, revalidated on the next actual dial with any changes taking effect the following session. HTTP servers are untouched: they never fork ([internal/mcp/mcp.go](internal/mcp/mcp.go:22)) and are already excluded from idle-stop ([internal/mcp/mcp.go](internal/mcp/mcp.go:71)), and a cache miss falls back to today's assembly dial, so the working MCP path cannot regress. The honest verdict is therefore not "PRD 100% implemented": the ledger itself says done means component-built, not reachable ([docs/wiring-status.md](docs/wiring-status.md:5)), EXT-2 is marked done while admitting the loop lifecycle is a remaining refinement ([docs/goals/requirements.tsv](docs/goals/requirements.tsv:83)), and the accurate claim is "all components built; EXT-2 and in-loop GAPI-2 wiring outstanding, plus owner-gated live verifications."

### Gaps you found
- EXT-2 — [internal/mcp/mcp.go](internal/mcp/mcp.go:51): `Manager` only flips `started`/`lastUsed` flags; it holds no client, starts no process, and runs no sweep, so even the component is thinner than [docs/prd.md](docs/prd.md:436).
- EXT-3 — [internal/runtime/mcp.go](internal/runtime/mcp.go:109): deferral is a custom `tool_search`/`mcp_invoke` pair, not Gemini's native `defer_loading` retrieval, and no recall measurement is recorded, both of which [docs/prd.md](docs/prd.md:437) requires.
- GAPI-2 — [docs/goals/requirements.tsv](docs/goals/requirements.tsv:93): marked done yet component-only for in-loop agent dispatch, against the two-way reachability required at [docs/prd.md](docs/prd.md:250).
- PERF-1..6 — [docs/goals/requirements.tsv](docs/goals/requirements.tsv:128): evidence is budget constants plus a `WithinBudget` test, not measurements against the budgets at [docs/prd.md](docs/prd.md:609).
- EVAL-3/4/5 — [docs/goals/requirements.tsv](docs/goals/requirements.tsv:76): evidence is suite definitions and validators, not the adapters and runs required at [docs/prd.md](docs/prd.md:573).
- EDIT-6/EDIT-7 — [docs/goals/requirements.tsv](docs/goals/requirements.tsv:58): repair ladder lacks the fast-model fixer rung and the syntax gate uses `go/parser`+JSON rather than Tree-sitter, against [docs/prd.md](docs/prd.md:347) and [docs/prd.md](docs/prd.md:348).
- SESS-4 — [docs/goals/requirements.tsv](docs/goals/requirements.tsv:168): search scans the JSONL log; the SQLite FTS index at [docs/prd.md](docs/prd.md:489) is absent.
- Subscription wiring — [docs/wiring-status.md](docs/wiring-status.md:35) says backend selection is wired into both entry points, but [docs/wiring-status.md](docs/wiring-status.md:109) says the binary builds only the api-key transport; both cannot be current.
- Files actually read: [docs/prd.md](docs/prd.md:1), [internal/runtime/mcp.go](internal/runtime/mcp.go:1), [internal/mcp/mcp.go](internal/mcp/mcp.go:1), [docs/wiring-status.md](docs/wiring-status.md:1), [docs/goals/requirements.tsv](docs/goals/requirements.tsv:1).

### What would change my mind
Evidence that the owner's real configuration is HTTP-router-only with negligible stdio servers would make B's cache unnecessary complexity and A (or C) proportionate. Measured manifest churn causing frequent stale-cache call failures despite config-hash keying and revalidation on dial would also push me to A.

### Better option (only if one exists)
none
