🫥 VERDICT: F
CONFIDENCE: high

### Changed from round one
No—retaining the quoted N → F hybrid, with the verified ceiling-persistence bug explicitly included.

### Why
`EXT-4` requires newly added tools to become retrievable, not merely declarations to remain fixed (`docs/prd.md:438`); the existing `tool_search`/`mcp_invoke` pair permits stdio discovery refresh without changing declarations (`internal/runtime/mcp.go:185–222`), so E leaves a specified behavior unfinished.

Implement refresh alongside ID-correlated stdio reading, updating discovery and dispatch consistently, coalescing notifications, and retaining retrieval when the index becomes empty; index-only refresh would expose tools that cannot execute (`internal/mcp/client.go:113–147`; `internal/runtime/executor.go:754–755,800–813`), while HTTP and sessions initially without deferred retrieval should remain explicitly recorded limitations rather than claiming complete `EXT-4` compliance.

Fix ceiling persistence and close `CFG-Q1` as global per-account ceilings with seed-only config failover: persistence currently omits ceilings, existing chains win, and profile-specific ceilings remain an unresolved option rather than an established requirement (`internal/account/persist.go:15–24`; `cmd/gty/failover.go:115–127`; `docs/open-questions.md:243`).

Ship the privacy statement and complete light/auto theming—including corrected primary/status/diff colors and background detection—while deferring Vertex pending access and inline attachments under the existing post-1.0 decision (`docs/open-questions.md:23,231–232`; `internal/theme/material.go:63–74`; `internal/theme/theme.go:83–106`; `docs/prd.md:529`).