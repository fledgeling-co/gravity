VERDICT: C
CONFIDENCE: high

### Ranking
- C: Preserves single-binary reliability and unified auth/credit accounting for core coding tools (deep research, analyze, files, image) via the native Go SDK while offloading long-tail media maintenance to an optional `gemini-api` CLI.
- A: Maximizes single-binary purity and unified credit accounting across all endpoints, but burdens a solo developer with maintaining rapidly evolving long-tail media APIs (tts, music, video).
- B: Minimizes Go maintenance by delegating all tools to `gemini-api`, but turns an optional dependency into a hard requirement for high-value coding workflows and complicates auth/credit reconciliation on the hot path.

### Why
High-value coding workflows like deep research and multimodal `analyze` (plus `files` and `image`) are already first-class citizens in `google.golang.org/genai` (`client.Interactions`), making native implementation low-effort and guaranteeing zero external runtime dependency on the coding hot path (E1, E2, E5). Keeping these core tools in-process ensures deterministic account selection, unified Google AI plan credit accounting (§8.6), and strict compliance with the single-binary ethos and `PERF-3` one-process-at-idle budget (E1, E7). Conversely, long-tail media generation tools (`tts`, `music`, `video`, `transcribe`) change frequently and are rarely invoked during coding sessions, so reimplementing and tracking them in Go is a poor use of a solo developer's maintenance budget (E5, E6). By conditionally shelling out to `gemini-api` only when those media tools are called and the binary is detected—following the existing `agy` precedent (E3, E4)—Gravity gets zero-maintenance coverage for the long tail without compromising core reliability. Passing Gravity's active credential/token via environment variables to the stateless `gemini-api` subprocess bridges auth reconciliation cleanly when opt-in media tools are used (E3, E7).

### Interactive vs headless / default vs opt-in
By default, Gravity registers the native Go tools (`deep_research`, `analyze`, `files`, `image`) unconditionally in both interactive and headless modes, while auto-detecting `gemini-api` on `PATH` (or via `--gemini-api-bin`) to register the long-tail media tools only when present (or when explicitly enabled via `--enable-media-tools`). In headless/CI mode, if a workflow requests a shelled-out media tool when `gemini-api` is absent or its auth cannot be reconciled with the active Gravity account, Gravity fails fast with a structured actionable error rather than prompting interactively.

### What would change my mind
If `google.golang.org/genai` adds thin, stable, first-class helpers for `tts`, `music`, `video`, and `transcribe` such that wrapping them takes under a few hundred lines of Go with near-zero churn, I would switch to **A** (100% native). Conversely, if the Interactions API for Deep Research diverges from the Go SDK frequently enough that tracking it becomes a weekly maintenance burden for one developer (E6), I would move Deep Research to **B** as well.

### Better option (only if one exists)
none

Assumptions:
- Included `files` and `image` alongside `deep_research` and `analyze` in the native Go tier of Option C because E2 notes the Go SDK already ships them natively and `analyze`/`deep_research` routinely depend on the Files API.
- Assumed the `gemini-api` CLI accepts per-invocation credentials (via environment variable or flag) so Gravity can inject the currently active account's token to keep §8.6 credit accounting consistent.
- Assumed "one process at idle" (PERF-3, E7) permits short-lived child processes during active tool execution as long as no daemon or sidecar persists when the tool call finishes.
