VERDICT: B
CONFIDENCE: high

### Ranking
- B: Closes every zero-dependency, locally testable gap (`PRIV-1`, `TUI-3`, `CFG-Q1`, `EXT-4`) while preserving `PERF-1` RSS headroom and deferring the unverified/post-1.0 pair (`OWN-7`, `MM-1`).
- A: Protects `PERF-1` and closes `PRIV-1`/`TUI-3`, but leaves the retrieval half of `EXT-4` unbuilt and leaves the config-vs-account failover/ceiling split unresolved.
- D: Avoids new code, but leaves the exposed `theme=auto|light|dark` key non-functional and skips zero-cost `docs/privacy.md`, conflicting with `ENG-7` and the owner's completion directive.
- C: Adds untested `OWN-7` Vertex AI auth without a GCP project and high-surface `MM-1` inline loop attachments already marked post-1.0, threatening `PERF-1`'s narrow RSS margin.

### Why
First, `PRIV-1` (`docs/open-questions.md:232`) and `TUI-3` light/auto theming are immediate `ENG-7` (`docs/prd.md:643`) honesty fixes: `internal/config/config.go:78` already exposes `theme=auto|light|dark` and `internal/theme/material.go:37-76` already computes light tones, yet `internal/theme/theme.go:83-98` hardcodes only dark styles. Second, Option B beats Option A on `EXT-4` because `docs/prd.md:438` requires that mid-session MCP additions reach the model through retrieval without mutating declared tools, and `internal/mcp/client.go:44-50,113-147` currently reads the next stdout line blindly without checking JSON-RPC `id` or `method`, meaning an unsolicited `notifications/tools/list_changed` would corrupt or desynchronize `stdioClient.rpc` unless notification demuxing is implemented anyway (general JSON-RPC 2.0 framing behaviour from my own knowledge, high confidence). Third, Option B beats Option A on `CFG-Q1` because failover is currently split between per-profile config (`internal/config/config.go:85`, `internal/config/store.go:37-42,135-142`) and global `accounts.json` (`internal/account/account.go:52`, `internal/account/persist.go:15-25`), and `internal/account/persist.go:15-25` omits `Store.ceilings` (`internal/account/account.go:53`) from persistence altogether. Fourth, deferring `OWN-7` (`docs/open-questions.md:23`) and `MM-1` (`docs/open-questions.md:40,231`) is necessary because `go.mod:1-32` has zero GCP SDKs, `PERF-1` sits at 13.69–13.94 MiB against a 15 MiB ceiling (`docs/prd.md:609`, `docs/wiring-status.md:149`), no GCP project is configured (`/tmp/decision-panel/v1-remaining-open-questions/decision.md:29`), and `gty analyze`/`gemini_analyze` already cover multimodal files (`docs/wiring-status.md:17,21`). Fifth, all four items in Option B require zero new dependencies, keep `TOOL-2` declared tool lists byte-identical (`docs/wiring-status.md:29-32`), and can be fully unit-tested locally without live credentials (the files are silent on whether `httpClient` at `internal/mcp/client.go:189-226` should ever open an SSE listener, so `list_changed` applies to stdio unless SSE is added later).

### What would change my mind
I would switch to A if `CFG-Q1` were constrained to forbid per-profile spend ceilings as a safety policy (strictly global per-account caps only) and the owner explicitly amended `EXT-4` (`docs/prd.md:438`) to drop mid-session retrieval. I would switch to C only if the owner had a live GCP Vertex project ready for end-to-end testing and prioritized inline multimodal coding prompts over `PERF-1`'s 15 MiB RSS margin.

### Risk if this is wrong
If per-profile spend ceilings in `CFG-Q1` replace rather than tighten global account caps, switching profiles could silently drop an account's spending guardrail (mitigated by persisting global account ceilings as a floor). Adding stdio notification demuxing and deferred-index refresh for `EXT-4` introduces modest concurrency surface in `internal/mcp/client.go` that could cause subtle races if not tested under `go test -race`.

### Better option (only if one exists)
none

Assumptions:
- Appended this `Assumptions` section after the requested decision-panel template to satisfy the global reporting rule while preserving the exact required headings above.
- Assumed Option B's `CFG-Q1` permits persisting global per-account ceilings in `accounts.json` as a safety floor alongside per-profile overrides rather than replacing global ceilings outright.
- Assumed Option B's `EXT-4` deferred-index refresh applies only when MCP deferral (`tool_search`) is active from session start and over `stdioClient`, because declaring `tool_search` mid-session would violate `TOOL-2` and `httpClient` (`internal/mcp/client.go:189-226`) is stateless POST-only.
- Assumed `docs/open-questions.md`, `README.md`, and `docs/config.md` will be updated alongside Option B's implementation to record the `OWN-7` and `MM-1` deferrals accurately under `ENG-7`.
