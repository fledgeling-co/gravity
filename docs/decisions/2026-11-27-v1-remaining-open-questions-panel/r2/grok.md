I'll read the cited Gravity sources directly and decide from those lines, without writing anything.

Gravity is at `~/Dev/gravity`. I'll read the lines the reviewers cite before choosing.

The ceiling persistence lines disagree between the first read and the search. I'll re-read `persist.go` and the test that claims ceilings survive a load.

VERDICT: E
CONFIDENCE: high

### Changed from round one
No. A re-read shows `internal/account/persist.go:20-38,82-84` now writes and restores global `Ceilings`, and `internal/account/account_test.go:122-125` expects that round trip. That is the persistence fix E already included, and it does not make ceilings per-profile.

### Why
`docs/prd.md:529` and `docs/prd.md:546` are unmet: `ResolveMode` maps `auto` to dark (`internal/theme/caps.go:73-84`, locked by `internal/theme/caps_test.go:62`), `NewStyles` hardcodes the dark palette (`internal/theme/theme.go:83-98`), and `Resolve(RolePrimary, ModeLightK)` returns dark `Accent` `#8AB4F8` (`internal/theme/material.go:68-69`) on a tone-98 surface, about 2:1, while `TestRoleContrastBothModes` never checks that pair. `stdioClient.rpc` takes the next stdout line with no `id` or `method` (`internal/mcp/client.go:44-50,113-145`) after `initialize` sends `capabilities: {}` (`client.go:101-104`), so the fix is an ID-correlated read that skips unsolicited notifications. A `list_changed` refresh would still miss the preferred HTTP transport (`client.go:201-226`), the deferred index is updated only into the next session's manifest (`internal/runtime/mcp.go:50-67`), and `AddMidSession` is called only from `internal/mcp/mcp_test.go`. `CFG-Q1` stays global because `applyConfigFailover` returns when a chain already exists (`cmd/gty/failover.go:116-118`), `AUTH-14` is per-account (`docs/prd.md:242`), and `CFG-2` names only the default account and model (`docs/prd.md:496`). Ship `docs/privacy.md` for `PRIV-1` (`docs/open-questions.md:232`); leave `OWN-7` and `MM-1` deferred (`docs/open-questions.md:23,231`, `docs/prd.md:248`).
