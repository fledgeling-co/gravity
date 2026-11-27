# Decision: Scope of the five remaining non-benchmark open questions for Gravity 1.0

**Question:** With benchmark/eval sweeps explicitly deferred by the owner, which of the five remaining non-benchmark open questions from `docs/open-questions.md` and `docs/wiring-status.md` (`PRIV-1` data-handling statement `docs/privacy.md`, `CFG-Q1` profile-scoped vs global failover/ceilings, `EXT-4` MCP `notifications/tools/list_changed`, `MM-1` inline multimodal image attachments in the coding loop, and `OWN-7` Vertex AI auth path) should Gravity build now versus explicitly close/defer as recorded decisions?

## Context

The owner stated: *"i dont need a benchmark/evals for the harness yet. utilise /decision-panel to resolve any open questions. the ensure all remaining work is complete and all possible testing has been performed"*.

All 211/211 PRD requirements are marked done, all 7 §19 performance budgets pass (`PERF-1` 6.03 ms / 13.69 MiB, `PERF-7` 10 MiB binary), and both live backends (`MODEL-9` subscription and billed direct API key) are verified. Reviewing `docs/open-questions.md` and `docs/wiring-status.md` surfaces five remaining non-benchmark open questions with no recorded decision yet:
1. **`PRIV-1` (`docs/open-questions.md:232`):** Ship a consolidated data-handling statement (`docs/privacy.md`: what leaves the machine to Google/MCP/telemetry, what is stored locally and at what permissions, and how to purge).
2. **`CFG-Q1` (`docs/open-questions.md:243`):** Keep account failover chain and spend ceilings global on `~/.config/gravity/accounts.json`, or scope them per named configuration profile (`CFG-2`, note `failover` is already a config key in `internal/config/config.go:85`).
3. **`EXT-4` (`docs/wiring-status.md:146`, `docs/prd.md` `EXT-4`):** Gravity builds its declared MCP tool list once at session start and never mutates mid-session declarations (`TOOL-2`). MCP servers can send `notifications/tools/list_changed`; today Gravity does not subscribe/handle it.
4. **`MM-1` (`docs/open-questions.md:40,231`):** Allow attaching images/files directly to coding-loop prompts, or keep multimodal analysis in `gty analyze` / `gemini_analyze` (`GAPI-1/2`) and defer inline loop attachments post-1.0.
5. **`OWN-7` (`docs/open-questions.md:23`):** Implement a third `vertex` (Google Cloud ADC / Vertex AI) transport now, or keep `subscription`, `api-key`, and `gateway` for 1.0 and defer `vertex` until a GCP project is needed.

Additionally, `internal/theme/material.go` computes light-mode Material tones and `internal/config/config.go:78` exposes `theme=auto|light|dark`, while `internal/theme/theme.go:83-98` currently builds only the dark working palette in `NewStyles`.

## Constraints

- Owner, in conversation: *"i dont need a benchmark/evals for the harness yet. utilise /decision-panel to resolve any open questions. the ensure all remaining work is complete and all possible testing has been performed"*
- `docs/prd.md:609-615` (`PERF-1..7`): Stay under ≤ 15 MiB `PERF-1` peak RSS and ≤ 60 MiB binary (currently 13.69 MiB / 10 MiB — adding heavy GCP/Vertex SDKs risks breaking `PERF-1`!).
- `docs/prd.md` `TOOL-2` & `EXT-4`: Declared tool list must remain byte-identical mid-session for prompt-cache stability.
- `docs/prd.md:643` (`ENG-7`): Shipped docs must accurately match the code.

## Options

- **A. Ship `PRIV-1` (`docs/privacy.md`) + wire `theme=light`/`auto` palette selection (`TUI-3`); explicitly close/defer `OWN-7` (Vertex AI), `MM-1` (use `gty analyze`/`gemini_analyze`), `CFG-Q1` (keep ceilings per-account global while `failover` config key already supports per-profile override), and `EXT-4` (preserve fixed mid-session tool declarations, log/ignore `list_changed`):** Zero dependency bloat (protects 13.69 MiB `PERF-1` RSS), closes every open question cleanly in `docs/open-questions.md`, and ships honest privacy docs + real light/dark theme support.
- **B. Ship `PRIV-1` (`docs/privacy.md`), `theme=light`/`auto`, `CFG-Q1` (explicit per-profile failover + spend ceilings), and `EXT-4` (handle MCP `notifications/tools/list_changed` by refreshing only the deferred `tool_search` index, never mutating declared tools); defer `OWN-7` (Vertex AI) and `MM-1` (multimodal loop attachments):** Closes all zero-SDK-bloat runtime gaps while keeping `PERF-1` RSS safe and prompt prefixes stable.
- **C. Build all five now (including `OWN-7` lightweight HTTP Vertex AI ADC transport and `MM-1` inline image attachments on coding prompts, plus `PRIV-1`, `CFG-Q1`, `EXT-4`, and `theme=light`):** Delivers maximum capability for 1.0, accepting larger surface area and unverified live Vertex/ADC behavior (no GCP project configured).
- **D. Defer all five post-1.0 with recorded notes in `docs/open-questions.md` and make no scope additions.**

## Files to read

- `/Users/lukerhodes/Dev/gravity/docs/open-questions.md` (lines 15-41, 222-243)
- `/Users/lukerhodes/Dev/gravity/docs/wiring-status.md`
- `/Users/lukerhodes/Dev/gravity/internal/config/config.go` (lines 65-100)
- `/Users/lukerhodes/Dev/gravity/internal/theme/theme.go`
- `/Users/lukerhodes/Dev/gravity/internal/mcp/client.go` (lines 1-120)
