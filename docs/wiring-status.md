# Wiring status — end-to-end vs component-only

This file is the honest map of what is reachable in the running `gty` binary and
driven by the agent loop, versus what is built and unit-tested as a component but
not yet wired. It exists because the requirement ledger (`docs/goals/
requirements.tsv`) records a requirement as done when its *component* is built and
tested, which is not the same as the capability being reachable by a user or
callable by the model. `TestEveryCommandReachable` (cmd/gty) gates the command
side; this document covers the in-loop tool surface the gate cannot see.

Last reviewed: 2026-11-28.

## End-to-end (reachable in the binary / driven by the loop, verified)

- Headless `gty -p` — model transport (live `MODEL-9` drive-agy on subscription AND direct Gemini API), the 14 core tools, edit, shell (sandboxed), the loop (next-speaker, budgets, loop-detect, completion gate), permission gating, `text`/`json`/`stream-json` output formats, CLI-5 exit codes, `--review`, `--screen-reader` (stateful across turns).
- **MODEL-9 drive-agy (subscription default, live-verified 2026-11-27/28)** — `gty` drives real `agy` (1.5.18) over ACP against `~/.gemini`, enforces ACP `default` ask mode fail-closed via `session/set_mode`, bridges string/integer JSON-RPC IDs and dynamic permission `optionId` matching, exposes Gravity's gated tools via `gty __acp-tools` + `AllowOnly("gravity", ...)` + POL-3 auto-mode reviewer + sandboxed plugin hooks, forwards tool outputs (`ctrl+o`), tracks pre/post edit snapshots for `/rewind` and session history for `/resume`, cleans up child processes, MCP environments, sessions, and Unix sockets on TUI exit, and is live-verified end-to-end across `gty -p` (`text`, `json`, `stream-json`), `--review`, `--screen-reader`, `gty acp` (`session/prompt`), `gty eval run` + `report`, and interactive PTY TUI. `internal/agyident` and `subscription.present_as_agy` were deleted completely per Panel #5 (`docs/decisions/2026-11-27-agyident-embedded-prompt-and-pii.html`), and `prepareLoop` refuses silent fallback to wire-reconstruction while `subscription.drive_agy=true`. See `docs/agy-fidelity-2026-11-26.md`.
- **TUI-14 / CLI-2..3 / CLI-7 / LOG-4 / VER-3 / EVAL-1..7 (wired 2026-11-27):** all 22 built-in TUI slash commands wired (incl. `/fork`, `/agents`, `/research`, `/image`, `/analyze`, `/files`, `/tts`, `/video`, `/transcribe`), global `--format=NAME[ATTR](PROJECTION)` projections wired across subcommand dispatch (`cmd/gty/format.go`), gcloud-shaped man-page `gty help [group]`, redacted `.tar.gz` `gty doctor --bundle`, `--attempts=1..5` + `--attempts-models` (isolated worktrees, `verify.Select`, separate `pass@1` reporting), and persistent `eval.FileStore` + `gty eval list|run|report --compare` with `EVAL-2` paired CI and `EVAL-6` leak scanning.
- Live-loop TUI — typing, streaming transcript, tool receipts (`ctrl+o` expand), Esc/ctrl+c, `/rewind` file restore, interactive approval prompts (both direct loop and `MODEL-9` Unix-socket bridge), and 40/40 interactive PTY scenarios (`scripts/tui-shots/run.sh`).
- **All 26 CLI-4 subcommand groups wired (0 deferred):** `info`, `doctor`, `tools`, `config`, `policy`, `auth` (status/list/switch/login --import-agy/failover/ceiling), `usage [--explain]`, `sessions` (list/describe/fork/search/resume), `models list|describe`, `mcp list|add|remove|status`, `migrate agy` (inspects real `~/.gemini`), `acp` (real JSON-RPC 2.0 stdio ACP server: `initialize`, `authenticate`, `session/new`, `session/load`, `session/prompt`, `session/cancel`), `eval list|report|run`, `plugin`, `marketplace`, `skills`, `research` (90m default timeout, immediate interaction ID, `--timeout`, `--status=<id>`, `--resume=<id>`, `SIGINT`/`SIGTERM` resume trap exiting 130), `analyze`, `image`, `files list|delete`, `agent run|status|cancel|list|get|delete`, `tts`, `music`, `video`, `transcribe`.
- **POL-3 / POL-5 auto-mode structured reviewer (wired 2026-11-27):** `internal/runtime/reviewer.go` + `Loop.Reviewer` evaluates `run_command` calls in `ModeAuto` per PRD §12.2 (`policy.auto_reviewer=crossing` default: local commands inside a full sandbox run directly; commands outside or crossing the sandbox go through the structured JSON reviewer with 4 KB POL-5 truncation reporting and deterministic fail-closed `policy.FailClosed()`). Configurable to `all` or `false`.
- **GAPI-2 agent-callable Gemini API tools (wired 2026-11-27, opt-in):** `tools.gemini_api=true` declares `gemini_research`, `gemini_generate`, `gemini_analyze` (with `WS-6` secret-file refusal), `gemini_image`, `gemini_files`, and CLI media tools when `gemini-api` is installed; all policy-gated as `classCommand` and routed through `internal/runtime/gemapi_tools.go`.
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
  Live subscription generation is now live-verified via the default `MODEL-9`
  drive-agy path (above); the opt-in wire-reconstruction fallback
  (`subscription.drive_agy=false`) remains blocked only on a non-banned account.
- Web search (TOOL-3): the api-key request declares the Gemini built-in
  `google_search` and `url_context` tool blocks alongside the function
  declarations, gated by the `tools.web_search` setting (default on). A model
  that rejects the combination needs tool_config.includeServerSideToolInvocations,
  which the request now sets; verified live 2026-11-27 on direct api-key
  `gemini-4-hydrogen` alongside real function tool calls (`view_file`, `edit`,
  `run_command` inside Seatbelt) with implicit prompt caching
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

None of the buildable 1.0 wiring gaps remain open (`EXT-2`, `POL-3`/`POL-5`, `GAPI-1..5` CLI + opt-in in-loop tools, `EXT-6` stdio `gty acp`, `CFG-6` real `~/.gemini` migration scan, `MODEL-9` full-surface wiring are all wired and tested).

## Owner-gated (built and smoke-verified; full sweeps/credentials wait on owner confirmation)

- Fresh OAuth browser sign-in (`gty auth login` without `--import-agy`).
- Full metered M0 & §18.4 release-gate benchmark sweeps (`diolog-swe-bench` ≥ 80 shared tasks × pass^3 on a clean pinned suite ref, plus Terminal-Bench 2.1 via Docker + `harbor 0.27.0` using `eval/harbor/gravity-acp.json`). Both live paths (`MODEL-9` subscription AND direct API key with billing enabled — coding + Seatbelt `go test ./...`, `gty analyze`, `gty image`, `gty tts` + `gty transcribe` round-trip, `gty files list`, `gty research` Interactions API job creation + plural `errors` decoding, paired `gty eval run` + `report --compare`, and live `diolog-swe-bench` `gravityAdapter.run(...)`) are verified as of 2026-11-27; full multi-hour paid sweeps wait on owner spend confirmation.
- Live multi-account failover end-to-end — the mechanism is wired and tested with fakes; needs a second account to exercise against a real refusal.
- Public GitHub/Homebrew release publication (`git push` / tag push / GoReleaser); local signed/notarized `dist/gravity-0.1.0-rc1-darwin-arm64.dmg` is already Gatekeeper-verified locally.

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
  select the backend by the active account's mode (resolveBackend); by default a
  subscription account runs the live-verified `MODEL-9` drive-agy path (`agy`
  1.5.18 over ACP), while `subscription.drive_agy=false` opts into the
  wire-reconstruction transport (still blocked only on a non-banned token) and
  `--backend=api-key` runs the live-verified direct Gemini API transport.
- **The four live-only unknowns are settled** (verified 2026-11-24): the
  keyring token format (decoded by `token.go`), the envelope's `project` (set from
  the `loadCodeAssist` binding), the bootstrap itself (`bootstrap.go`), and that
  `auth_method` is the real string in the stored blob ("consumer" on the tested
  account). Live subscription runs now default to `MODEL-9` drive-agy
  (`subscription.drive_agy=true`, live-verified on `agy` 1.5.18); the opt-in
  wire-reconstruction path (`subscription.drive_agy=false`) uses Gravity's own
  system prompt and tools (Panel #5 deleted `internal/agyident` and
  `subscription.present_as_agy` completely per PROMPT-5).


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

### Still owner-gated or external (honest remaining as of 2026-11-27)

- **EXT-2, GAPI-1..5, POL-3/POL-5, EXT-6, CFG-6, MODEL-9** — ALL WIRED (2026-11-27).
- **VER-2/3** — `--review` is wired across both direct loop and `MODEL-9` drive-agy; multi-attempt `--attempts` grading (`VER-3`) needs metered multi-model runs.
- **PERF-1..7 (all 7 measured & passing, 2026-11-27)** — Panel decision `docs/decisions/2026-11-27-perf1-rss-vs-glamour.html` replaced Glamour with a lazy `goldmark` + `lipgloss` renderer (`internal/tui/markdown.go`), cutting binary size to **10 MiB** and `gty --version` to **7.21 ms / 13.94 MiB peak RSS**. `scripts/perf-check.sh` gates live `PERF-1` (`gty --version` 7.21 ms / 13.94 MiB vs ≤ 15 ms / ≤ 15 MiB), `PERF-2` (launch to first frame 27.0 ms vs ≤ 100 ms), `PERF-3` (idle TUI 17.3 MiB / 1 proc vs ≤ 40 MiB / 1 proc), and `PERF-7` (10 MiB vs ≤ 60 MiB); Go budget tests verify `PERF-4` (100-turn active session 11.53 MiB heap vs ≤ 150 MiB), `PERF-5` (3 concurrent subagents 0.00 MiB delta / 0 extra OS procs vs ≤ 10 MiB / 0 procs), and `PERF-6` (streaming keystroke-to-screen 0.67 ms p95 vs ≤ 50 ms p95).
- **EXT-4 (`docs/decisions/2026-11-27-v1-remaining-open-questions.html`, 3–1 Option E)** — declared tool lists remain build-once for prompt-cache stability (`TOOL-2`), and `stdioClient.rpc` now correlates JSON-RPC IDs so unsolicited server notifications (including `notifications/tools/list_changed`) are skipped cleanly without desynchronizing calls (`TestStdioClientSkipsUnsolicitedNotifications`).
- **Panel-settled & owner decisions (2026-11-27):**
  - **Public name/trademark:** Owner confirmed (2026-11-27) that trademark is not a concern for now; `"Gravity"` (`gty`) stays as-is (the pre-publication clearance note in `docs/decisions/2026-11-27-public-name-and-trademark.html` stays on file for if/when publishing publicly).
  - **Embedded `agy` prompt & PII removal (`docs/decisions/2026-11-27-agyident-embedded-prompt-and-pii.html`, 3–1 Option B):** deleted `internal/agyident` (proprietary Antigravity prompt + personal home paths) and `subscription.present_as_agy` completely, and purged `internal/agyident/` from git history via `git-filter-repo` (local-only backup in gitignored `.local/agyident-backup/`, noted in `CLAUDE.md`); `MODEL-9` drive-agy stays available for subscription accounts while `internal/agyauth` OAuth/quota/headers stay intact.
  - **Remaining non-benchmark open questions (`docs/decisions/2026-11-27-v1-remaining-open-questions.html`, 3–1 Option E):** shipped `docs/privacy.md` (`PRIV-1`), wired `theme=auto|light|dark` with WCAG-AA light palette and zero-latency `COLORFGBG` detection (`TUI-3`), fixed `internal/account/persist.go` global ceiling persistence (`AUTH-14`/`CFG-Q1`), added ID-correlated stdio MCP reading (`EXT-4`), and deferred `OWN-7` (Vertex AI) and `MM-1` (inline multimodal loop attachments, covered by `gty analyze`).
  - **Benchmarks/evals:** Owner confirmed (2026-11-27) harness benchmarks/evals are not needed yet (`docs/decisions/2026-11-27-m0-sweep-and-release-cut.html`, 4–0 Option A); `diolog-swe-bench` `gravity` adapter and `eval/harbor/gravity-acp.json` (`harbor 0.27.0`) remain ready whenever wanted.
  - **Codebase & test audit + final gap closure (2026-11-28, Panels #7 & #8):** Panel #7 (3–0 Option A, `docs/decisions/2026-11-28-codebase-and-test-audit.html`) and Panel #8 (4–0 Option A, `docs/decisions/2026-11-28-final-v1-gaps-and-closure.html`) closed every confirmed security, isolation, runtime, protocol, CLI/TUI, and durability gap: refusing untrusted repo `.gravity/mcp.json`, Seatbelt-wrapping stdio MCP servers (`SBX-6`) and plugin hooks, fail-closed MCP/`mcp_invoke`/`delegate` gating, `Sensitive` config keys + negative-budget rejection, symlink-safe `grep_search`/`find_by_name`, git global-flag/`rebase`/`sh -c` policy recursion, `drive-agy` POL-3 reviewer, SBPL raw regex fix, keyring hardening, balanced decline/compaction history, cancel-safe stdio MCP + HTTP MCP validation, space-separated CLI flags + usage validation + `var version` ldflags support, TUI cleanup/cancel/plan-mutex/rewind fixes, stateful multi-turn `gty acp` & `--screen-reader`, crash-durable session locking/torn-tail repair/atomic writes/symlink resume, SBX-4 proxy transport reuse & graceful tunnel close, fail-closed `StatePartial`/LSP refusal, and `HiddenCharCount` provenance wiring.
