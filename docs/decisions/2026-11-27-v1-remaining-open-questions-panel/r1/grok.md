I'll read the decision brief and the five open-question sources before ranking the options.

VERDICT: N
CONFIDENCE: high

### Ranking
N — Same builds as A, with the CFG-Q1 note corrected to how the chain actually resolves.
A — Right build set, but its CFG-Q1 sentence would record a per-profile override the code does not implement.
B — `tool_search` refresh matches EXT-4's second clause, at the cost of subscribing to `list_changed` and moving spend ceilings.
D — Closes the five questions on paper and leaves `theme=light` accepted while every style stays dark.
C — Adds Vertex and inline loop images with no GCP project to test, against a PERF-1 cap already nearly met.

### Why
`NewStyles` always paints the dark palette (`internal/theme/theme.go:83-98`) and `ResolveMode` maps `auto` to dark with no OSC 11 query (`internal/theme/caps.go:73-84`), while `theme` accepts `auto|light|dark` (`internal/config/config.go:78`) and TUI-3 requires light/dark plus that query (`docs/prd.md:529`); light tones already exist (`internal/theme/material.go:35-75`), so palette selection finishes a must. PRIV-1 is still open (`docs/open-questions.md:232`), `docs/privacy.md` is absent, and ENG-7's required list does not name it (`docs/prd.md:643`); a statement is still the docs-only close, ahead of the owner-gated public release (`docs/wiring-status.md:72`). CFG-Q1 should stay global, but not for A's reason: ceilings are per-account (`cmd/gty/failover.go:129-146`), and `failover` only seeds a chain when the store's chain is empty (`cmd/gty/failover.go:111-126`), so a profile key does not override `accounts.json`. EXT-4 is already build-once (`docs/wiring-status.md:150`, `docs/prd.md:309`, `docs/prd.md:438`); initialize advertises no capabilities (`internal/mcp/client.go:101-104`) and the next stdio line is parsed as the RPC result (`internal/mcp/client.go:127-144`), so subscribing to `notifications/tools/list_changed` would invite the mid-session declaration change TOOL-2 forbids. (Own knowledge, high confidence: a spec-compliant server sends that notification only after the client advertises the capability.) OWN-7 and MM-1 stay deferred: `go.mod` has no Google SDK (`go.mod:5-13`), `resolveBackend` has no vertex arm (`cmd/gty/backend.go:32-37`), RSS is already 13.69–13.94 MiB against the 15 MiB PERF-1 cap (`docs/prd.md:609`, `docs/wiring-status.md:149`), the files never mention a GCP project, and MM-1's default is post-1.0 (`docs/open-questions.md:40`, `docs/open-questions.md:231`).

### What would change my mind
A named GCP project with a live ADC check would add a lightweight Vertex transport, and a captured `notifications/tools/list_changed` from a server Gravity already dials that must be searchable before the next session would add an index-only refresh. Either fact would leave PRIV-1, theme, and the CFG-Q1 close as they are here.

### Risk if this is wrong
Tools a server adds mid-session stay out of `tool_search` until restart, and a stray notification can be consumed as the next RPC response (`internal/mcp/client.go:127-144`). Vertex stays unavailable on this release; only subscription and api-key are wired (`docs/wiring-status.md:33-43`).

### Better option
Ship `docs/privacy.md` (PRIV-1) and wire `theme=light`/`auto` through the existing light tones, including the OSC 11 detection TUI-3 names. Defer OWN-7 and MM-1, keep EXT-4 build-once with no `tools.listChanged` subscription, and close CFG-Q1 as ceilings staying per-account on `accounts.json` while `failover` only seeds an empty store chain and never overrides one already set.
