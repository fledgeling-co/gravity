🫥 VERDICT: N
CONFIDENCE: high

### Ranking
N — Build privacy, theme support, and cache-safe MCP discovery; retain global account ceilings and verify existing profile failover wiring. This satisfies the explicit retrieval requirement without adding profile spending semantics (`docs/prd.md:438`; `internal/config/config.go:85`; `docs/open-questions.md:243`).
B — Closest listed option: correctly refreshes deferred discovery, but adds profile ceilings without an established requirement for that scope (`docs/prd.md:242,438`; `docs/open-questions.md:243`).
A — Sensible scope restraint, but log/ignore cannot satisfy “new tools are reached through retrieval” (`docs/prd.md:438`).
C — Covers the gaps but adds inline multimodal input despite its recorded deferral and Vertex despite unresolved project availability (`docs/open-questions.md:23,231`).
D — Leaves the advertised theme behavior and mandatory MCP retrieval behavior incomplete (`internal/config/config.go:78`; `internal/theme/theme.go:83-98`; `docs/prd.md:438,529`).

### Why
Ship the consolidated privacy statement and implement terminal-aware `auto` plus explicit light/dark selection: privacy is recorded as partial, while the theme constructor uses only dark palette values despite the configurable modes (`docs/open-questions.md:232`; `internal/config/config.go:78`; `internal/theme/theme.go:25-35,83-98`; `docs/prd.md:529`).
EXT-4 requires both fixed declarations and retrieval of newly added tools, making deferred-index refresh a completion of specified behavior; ensure a retrieval route exists from session start, including sessions below the current “above 20 MCP tools” deferral threshold (`docs/prd.md:309,438`; `docs/wiring-status.md:29-32`).
**Code-derived inference, high confidence:** an unsolicited notification arriving before a response can be consumed as that response because `rpcResponse` has no ID or method fields and `rpc` decodes one incoming line without correlation, so notification handling needs a transport correctness fix as well as index refresh (`internal/mcp/client.go:44-50,113-145`).
Keep account ceilings global, verify that profile-selected `failover` actually reaches execution rather than treating registry presence as proof, and explicitly defer Vertex until a usable project and acceptance case exist and inline attachments until their scope is reopened; the supplied configuration excerpt establishes the key but not its runtime consumption, and the open questions leave Vertex availability unresolved and inline attachments deferred (`internal/config/config.go:85`; `docs/open-questions.md:23,231,243`).
Do not promise unchanged resource use: the brief reports 13.69 MiB while wiring status reports 13.94 MiB, so rerun the existing resource gates and focused functional tests after changes, without reopening benchmark/eval sweeps (`/tmp/decision-panel/v1-remaining-open-questions/decision.md:7,9`; `docs/wiring-status.md:149`; `docs/prd.md:609-615,639`).

### What would change my mind
An explicit decision removing live retrieval from EXT-4 would move me toward A, provided notification interleaving remained safely handled. A concrete requirement for independently scoped profile spending would move me toward B.

### Risk if this is wrong
Refreshing discovery adds synchronization and stale-schema failure cases; mishandling them could break tool calls or alter the cached declaration prefix. Deferring profile ceilings, Vertex, or inline attachments could require another implementation pass when a concrete workflow needs them.

### Better option (only if one exists)
N: Ship `docs/privacy.md`, complete `theme=auto|light|dark`, and implement ID-correlated MCP response handling with notifications refreshing a bounded deferred discovery/invocation index while declared tools remain byte-identical; provide that retrieval route from session start and test notification interleaving, additions/removals, and declaration stability. Keep account ceilings global, verify and repair existing profile failover consumption if necessary, record Vertex and inline attachments as deferred with explicit reopening conditions, reconcile shipped documentation, and rerun focused functional and existing resource checks while leaving benchmark/eval sweeps deferred.