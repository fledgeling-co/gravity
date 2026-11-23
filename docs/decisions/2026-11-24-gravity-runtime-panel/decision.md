# Decision: what "the Gravity PRD is 100% implemented" requires, and how to build the runtime

**Question (one sentence):** Given that all 211 PRD requirements exist as unit-tested Go components but no runtime assembles them into an agent that can run a coding task, does "the PRD is 100% implemented" require building that runtime now — and if so, with what architecture and how far in this pass?

## Context

Repo: `~/Dev/gravity` — an open-source Go coding-agent harness (`gty`) for Gemini, specified by `docs/prd.md` (211 requirement IDs, milestones M0–M6 in §23). Ledger: `docs/goals/requirements.tsv` (211/211 done). `go test ./...` green across 36 packages; macOS release signed/notarized/stapled.

**What exists:** 35 `internal/` packages of unit-tested components — pure decision logic (`loop`: next-speaker, budgets, loop-detection, completion gate; `policy`: deny-wins; `ctx`: masking/compaction), types and request/envelope builders (`model`: `StreamGenerateContentURL`, `NewEnvelope`, `Request`, retry, limiter, usage), real subsystems (`edit` engine, `shell` runner + job manager, `sandbox`, `workspace`, `session` store, `prompt` assembler, `agents` runner, `gemapi` clients, `protocol` stream-json writer), and a TUI that renders a splash animation + a static first-run mock.

**What does not exist (the gap):**
- No model transport that *sends*: nothing POSTs the Cloud Code envelope to `streamGenerateContent?alt=sse` and decodes the SSE `Content`/`Part` stream. `internal/model` only builds URLs/envelopes.
- No tool executor: nothing maps a tool name (`view_file`, `edit`, `run_command`, …) to its implementation.
- No loop driver: `internal/loop` is pure functions; nothing drives a turn (assemble context → call model → dispatch tools → record → decide → continue).
- No `gty -p` headless path; no live session writing during a run.
- `main.go` only launches the TUI; the 23-group CLI registry (`internal/cli`) is not wired to its packages.
- The TUI is not connected to a live loop.

In short, `gty` cannot perform a coding task today — it shows a splash screen. The PRD repeatedly calls the built components "the pure logic the runtime consults."

## Constraint (sourced)

- The runtime can be built and unit/integration-tested against **fakes** (fake SSE server, fake model returning scripted responses, temp workspaces) without live model access — the same way the rest of the codebase was built (e.g. `internal/edit/lsp_test.go` builds a fake LSP server; the subscription backend has no live subscription). Source: repo test conventions, and `docs/BRIEF-GUARDRAILS.md` / production-code rule in `CLAUDE.md`.
- Only a genuine **end-to-end run against live Gemini** needs the owner's Google metered access, which is currently unavailable — the same owner-gated boundary as the eval baselines (EVAL-3/4/5) and Deep Research (GAPI-3). Source: `docs/goals/requirements.tsv` blocked-item history; owner has not provided metered access.
- Owner's stated goal, quoted verbatim, four times across the session: **"keep going until the prd is 100% implemented"**, and this turn: **"compare the implemented harness against each of the prd points, resolve any gaps."**
- Reckon sizing (1,842-run corpus): the runtime is ~2.5–3h median single-session serial build, p90 ~6–8h, excluding live verification.

## Options

**A — Build the headless core now; defer the live-loop TUI and the live run.**
Build `internal/runtime` (or equivalent): an injectable model-transport interface (`Client.Stream(ctx, Request) -> stream of events`) with a real HTTP+SSE implementation and a fake for tests; a tool executor mapping every tool name to its existing implementation; a loop driver wiring context → transport → executor → session log → loop decisions → outcome; the `gty -p "<prompt>" --output-format=text|json|stream-json` entry with CLI-5 exit codes; and subcommand dispatch for the 23 CLI groups. All verified against fakes. The live-loop TUI (M4) and the single live-Gemini end-to-end run are the remaining owner-gated step. "100% implemented" = the agent runs end-to-end against fakes; live verification is explicitly the one owner-gated item left.

**B — Build the headless core *and* the live-loop TUI in this pass.**
Everything in A, plus connecting the Bubble Tea app to a real loop: rendering the streaming transcript, `⏺`/`⎿` tool receipts, the todo list, the status line and the live input against a running turn, replacing the static first-run mock. Larger (the TUI is the XL workstream, ~45m median alone) and the interactive surface is the hardest to verify without a human at a terminal.

**C — Stop at components; declare the tested-component library the completion state.**
Treat 211/211 done + green tests + signed release as "100% implemented." Record the runtime as explicitly out of scope / future milestone work. No further building this pass.

**D — Build only the model transport + loop driver + a minimal `gty -p`, as a thin vertical slice.**
A reduced A: prove one real turn runs end-to-end against a fake model (transport + executor for the core read/edit/run tools + loop driver + a bare headless entry), but do not wire all 12 tools, all 23 subcommands, or the output-format matrix. Smallest runnable proof; leaves breadth for a later pass.

## What each lane must read

- `~/Dev/gravity/docs/prd.md` — §5 (architecture, process model, components), §6 (system prompt), §7 (agent loop LOOP-1..10), §8.1/8.4 (transport, Cloud Code envelope), §9.0 (tool surface), §15.3 (CLI grammar), §23 (milestones M0–M6).
- `~/Dev/gravity/docs/goals/requirements.tsv` — the ledger (211 rows, status + evidence).
- `~/Dev/gravity/internal/loop/loop.go` and `internal/loop/turn.go` — the pure loop logic that a driver would consult.
- `~/Dev/gravity/internal/model/backend.go` — URL/envelope builders with no transport.
- `~/Dev/gravity/internal/tools/tools.go` — the declared tool surface with no executor.
- `~/Dev/gravity/cmd/gty/main.go` — the entry that only runs the TUI.
- `~/Dev/gravity/internal/edit/lsp_test.go` — an example of the fake-server test pattern the runtime would follow.

## Decision owner's lean (for the panel to accept, refine or reject)

Option **A**. The PRD's entire purpose — the M0–M6 milestones, and the §18 eval gates that must beat `agy` and `mini-swe-agent` on `diolog-swe-bench`/Terminal-Bench — describes a *running* agent, not a component library; a harness that cannot execute a turn has not implemented a loop requirement, only its decision function. Build the headless core behind an injectable transport seam so fake and live Gemini are swappable, verified against fakes to the codebase's existing bar; the live-loop TUI and the one live-Gemini run follow as the owner-gated remainder. The honest case *against* (what C is better at): the ledger already reads 211/211 and the owner may have meant "implemented" at the component level, so building the runtime is inferred scope — which is exactly why this is a panel decision.
