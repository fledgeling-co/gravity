# Wiring status — end-to-end vs component-only

This file is the honest map of what is reachable in the running `gty` binary and
driven by the agent loop, versus what is built and unit-tested as a component but
not yet wired. It exists because the requirement ledger (`docs/goals/
requirements.tsv`) records a requirement as done when its *component* is built and
tested, which is not the same as the capability being reachable by a user or
callable by the model. `TestEveryCommandReachable` (cmd/gty) gates the command
side; this document covers the in-loop tool surface the gate cannot see.

Last reviewed: 2026-11-24.

## End-to-end (reachable in the binary / driven by the loop, verified)

- Headless `gty -p` — model transport (live Gemini), the 11 core tools, edit,
  shell (sandboxed), the loop (next-speaker, budgets, loop-detect, completion
  gate), permission gating, output formats, CLI-5 exit codes.
- Live-loop TUI — typing, streaming transcript, tool receipts, Esc/ctrl+c.
- Subcommands: `info`, `doctor`, `tools`, `config`, `policy`, `auth`
  (status/list/switch/login --import-agy), `usage [--explain]`, `sessions`
  (list/describe/fork/search/resume), `models list`, `mcp list`, `migrate agy`,
  `acp` (stdio ACP server), `eval list|report`, `plugin list|install|uninstall|update`,
  `marketplace add|list|update|auto-update`, `skills list`.
- Account persistence, usage failover in the loop (AUTH-13), EXT-9 lifecycle
  hooks (pre_tool can block a call).
- MCP (EXT-1/3): configured servers are dialed at run start, their tools are
  declared to the model as `<server>__<tool>`, and calls are routed to the
  server (`TestLoopMCPToolCallable`).
- Instruction files (CTX-7): GEMINI.md / AGENTS.md / CLAUDE.md at global and
  project scope are read into the first user turn.
- MCP deferral (EXT-3): above 20 MCP tools the model is given tool_search +
  mcp_invoke instead of the full set, which move to a searchable index, so the
  declared surface stays small and stable (EXT-4); tool_search ranks by intent
  and mcp_invoke routes by name (TestApplyMCPDeferral, TestToolSearchAndInvoke).
- Backend selection (decision 2026-11-24, option N): the active account's mode
  selects subscription vs api-key (resolveBackend), --backend overrides, and a
  subscription account latched for a ToS violation is blocked before any network
  call (AUTH-13a) — the latch fires on a TOS 403 from either the bootstrap or a
  generation turn (loop Failover), is checked before any network call, and lifts
  only on re-import; wired into both runHeadless and the TUI. The subscription
  transport is composed from the agy token + identity + loadCodeAssist bootstrap +
  the fetchAvailableModels model_enum. Decision: docs/decisions/2026-11-24-agy-subscription-wiring.html.
  Live generation stays BLOCKED on a non-banned account (M1 exit).
- Web search (TOOL-3): the api-key request declares the Gemini built-in
  `google_search` and `url_context` tool blocks alongside the function
  declarations, gated by the `tools.web_search` setting (default on). A model
  that rejects the combination needs tool_config.includeServerSideToolInvocations,
  which the request now sets; verified live 2026-11-24 — the api-key endpoint
  stopped rejecting the combination and returned only a transient load error
  (`TestBuildAPIKeyTransport` / `TestBuildAPIKeyTransportNoWebSearch`).
- Plugins and skills (§15.2, EXT-7): one composition root
  (`runtime.AssembleEnvironment`) merges each installed plugin's `.mcp.json`
  servers, skill dirs and hook file with the user's own config, and both the
  TUI and `gty -p` apply it. Skills reach the model as an availability list it
  loads on demand with view_file. Marketplace auto-update pulls git
  marketplaces at run start when it is on. The TUI `/plugins` panel lists and
  manages them (update, toggle auto-update) over the same store. Verified
  end-to-end on the built binary: `gty marketplace add` a local fixture, `gty
  plugin install deploy@acme`, the plugin's skill then appears in `gty skills
  list`, `gty plugin uninstall` removes it.

## Component-only — built and unit-tested, NOT yet reachable/driven

These are genuine gaps, not owner-gated by credentials:

| Requirement | Component | What is missing |
|---|---|---|
| EXT-2 | `internal/mcp` Manager idle-stop | Tools are dialed and callable, and EXT-3 deferral is now applied (below); the per-server lazy-start / idle-stop lifecycle still runs at assembly rather than on first use. |
| GAPI-1/GAPI-2 | `internal/gemapi` native + media/research clients | The media/research tools are not registered as callable agent tools or TUI slash commands inside the loop. Execution is also billing-gated (AUTH-16), but the in-loop wiring is the missing part. |

## Owner-gated (built, needs a credential/endpoint to exercise — not a wiring gap)

- Fresh OAuth browser sign-in (`gty auth login` without `--import-agy`).
- Live eval runs (`gty eval run`), Deep Research and the media tools
  (`gty research`, `gty image`, …) — need an api-key account with billing.
- Live multi-account failover end-to-end — the mechanism is wired and tested with
  fakes; it needs a second account to exercise against a real refusal.

## Presenting as agy (§8.4) — live-verified protocol, ToS-banned account

Google's Cloud Code endpoint serves a caller only if it looks exactly like the
Antigravity CLI. An honest User-Agent gets `UNSUPPORTED_CLIENT` [P1].

**Verified live on 2026-11-24** (owner-authorised), presenting as agy to
`daily-cloudcode-pa.googleapis.com` with the agy identity read from the keyring:

- `loadCodeAssist` → **HTTP 200**, project `aicode-consumers`, tier `free-tier`.
- `fetchAvailableModels` → **HTTP 200**, 42 models (gemini-4 argon/carbon/hydrogen,
  claude-opus-5-5), each with its `MODEL_PLACEHOLDER_M<n>` enum and output ceiling.
- The identity is accepted — no `UNSUPPORTED_CLIENT`. The request shapes Gravity
  builds (`internal/agyauth/bootstrap.go`, `internal/model/backend.go`) match what
  the live endpoint returned; `internal/agyauth/token.go` decodes the real keyring
  format (service `gemini`, account `antigravity`, go-keyring-base64 of a JSON
  carrying the access/refresh token, auth_method and email).
- `streamGenerateContent` → **HTTP 403 TOS_VIOLATION**. The account whose token is
  in the keyring is disabled for a Terms-of-Service violation (a well-formed
  envelope — 403, not a 400 — so this is an account ban, not a protocol error; it
  is the shared-backend ban the PRD predicted). **A non-banned agy account is
  needed to verify a live generation**, and that is an owner decision.

- **Wire headers: faithful, and locked by a test.** The subscription transport
  sends agy's exact set: User-Agent in agy's product format
  (`antigravity/cli/<ver> (aidev_client; os_type=…; arch=…; cl=…; auth_method=…)`),
  `Authorization: Bearer`, `Content-Type: application/json`, plus what Go's
  net/http always adds (`Accept-Encoding`, `Content-Length`). agy is itself a raw
  net/http Go client for this endpoint, so that set is agy's own.
  `TestSubscriptionWireHeadersMatchAgy` fails on any other header; arming it with
  an injected `X-Goog-Api-Client` made it fail. No Gravity, telemetry or
  `x-goog-api-client` header reaches Google on this path.
- **Backend selection is now wired (decision 2026-11-24).** `gty` and `gty -p`
  select the backend by the active account's mode (resolveBackend); a subscription
  account builds the present-as-agy transport, api-key is the default/fallback.
  So the subscription transport IS constructed when a subscription account is
  active; live generation on it stays BLOCKED on a non-banned account.
- **The four live-only unknowns are now settled** (verified 2026-11-24): the
  keyring token format (decoded by `token.go`), the envelope's `project` (set from
  the `loadCodeAssist` binding), the bootstrap itself (`bootstrap.go`), and that
  `auth_method` is the real string in the stored blob ("consumer" on the tested
  account). What remains before `gty` uses the subscription path by default is an
  account decision: the only agy token on this machine is ToS-banned for
  generation, so routing the binary to it would 403.
- **System prompt: not agy's.** The request body carries Gravity's own system
  instruction ("Gravity is a coding agent…"). PROMPT-5 forbids claiming Google
  authorship, and this is why. The gate is on the headers, not the body, so this
  does not stop a run being served. It is a visible difference from agy if
  Google inspects request bodies. Whether to match agy's prompt is the owner's
  call.


## Wired into the loop 2026-11-24 (panel audit follow-up)

The decision panel's independent audit found these component-built but with zero
non-test callers; each is now wired into the running loop and tested:

- CTX-3/4/5 — observation masking + working-view compaction run each turn
  (runtime/compaction.go): old tool results become placeholders, and an
  over-budget view is replaced from the middle with a structured snapshot, first
  turn and recent 30% kept verbatim.
- LOOP-3 — the no-tool-call branch consults DeterministicNextSpeaker: a question
  yields to the user, else the model is nudged to continue up to
  MaxAutoContinuations while unverified.
- LOOP-5b — RepeatedChunk joins IdenticalCalls in the stall detector.
- LOOP-7 — the turn-0 environment snapshot is placed in the first turn.
- AGENT-1/2/4 — delegate spawns a subagent (goroutine) with its kind's tool
  subset enforced by the executor, the parent's hooks and a mode never looser
  than the parent's; a worker runs in a real git worktree and returns a diff for
  review. Opt-in (agents.enabled, off by default).

### Still component-only or owner-gated (honest remaining)

- **EXT-2** — DONE (2026-11-24): stdio servers declare from a manifest cache
  without forking at launch, dial on first tool call, and idle-stop after the
  configured timeout (runtime lazyConn + Environment sweep); HTTP dialed at load.
All the always-on and opt-in BUILDABLE behaviours are now wired (CTX-3/4/5,
LOOP-3/5b/7, AGENT-1/2/4, EXT-2/3, TUI-13, EDIT-8, backend selection, TOOL-3,
session persistence). What remains is owner-gated or needs an external
dependency, not a wiring gap I can close:

- **GAPI-1/2** — media/research tools: execution is billing-gated, so declaring
  them as in-loop agent tools would only ever return a billing error; deferred
  deliberately until an api-key account with billing exists.
- **VER-2/3** — the `--review`/`--attempts` verify loop needs an out-of-family
  model (like the decision-panel lanes) to grade; it is driven by the shipyard
  verify stage, not the bare binary.
- **PERF-1..6** — the budgets are asserted by constants/tests; measuring them
  needs a process sampler against a running build.
- **EXT-4** — the stable-declared-list invariant holds (build-once + resend);
  mid-session tool DISCOVERY would need MCP list-changed notifications, which the
  client does not handle (and there is no other trigger, since Gravity never
  re-lists a server mid-session).
- The 7 owner-blocked items (EVAL-3/4/5 live runs, GAPI-3/4 Interactions API,
  SEC-5 signing cert, ENG-5) and a live subscription generation (non-banned
  account), unchanged.
