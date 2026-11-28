# Concrete Improvements for `agy` (Lessons & Engineering Diff from Gravity)

This document catalogs every concrete improvement implemented and verified in **Gravity (`gty` `0.1.0-rc1`)** relative to observed **`agy` (`1.5.14–1.5.18`, macOS Apple Silicon)**. Because both harnesses share the same underlying stack (Go 1.26, Bubble Tea / Charmbracelet TUI, Gemini 4 models), nearly all of these improvements transfer directly into `agy` without a language rewrite.

Items are **ordered by priority (`P0` → `P3`)** and **sized for AI-assisted implementation** (an engineer driving coding agents with automated tests, rather than traditional manual sprint estimates).

---

## Measured Footprint Snapshot (`agy` vs `Gravity`, macOS arm64)

| Metric | `agy` (observed `1.5.14–1.5.18`) | `Gravity` (`0.1.0-rc1`, measured) | Delta |
|---|---:|---:|---|
| Stripped binary size | `219 MB` | `10 MB` | **~22× smaller** |
| `--version` latency (median) | `59 ms` | `6.35 ms` | **~9× faster** |
| `--version` peak RSS | `123.5 MB` | `14.0 MB` | **~9× lower** |
| Launch to first interactive TUI frame | — | `43.8 ms` | Sub-50 ms cold start |
| Idle TUI core RSS (no MCP children) | `341 MB` | `17.3 MB` | **~20× lower** |
| Idle TUI total RSS (18 MCP servers configured) | `2,652 MB` (`23` procs) | `17.3 MB` (`1` proc) | **~153× lower, 22 fewer procs** |
| 100-turn active session live heap | — | `10.5 MB` | Bounded via `GOMEMLIMIT` |
| 3 concurrent subagents delta | — | `0.00 MB` / `0` extra procs | In-process goroutines |
| Streaming keystroke-to-screen latency (p95) | — | `0.84 ms` | Budget `≤ 50 ms` |

---

## AI-Effort Sizing Scale

Sizes reflect **AI-assisted engineering effort** (one engineer directing coding agents, including unit/race/integration tests and verification):

- **`XS` (< 1 hour · 1–2 agent turns, 1–2 files):** Localized flag, guard, protocol fix, or bounded snapshot with unit tests.
- **`S` (1–3 hours · 1 focused agent session, 2–5 files):** Self-contained module improvement with regression and `-race` tests.
- **`M` (0.5–1 day · 1–3 agent sessions, cross-module):** Multi-file subsystem or protocol/runtime feature with end-to-end integration tests.
- **`L` (1–3 days · coordinated multi-session + design doc):** Core loop, OS sandbox profile suite, or dependency/rendering-stack overhaul.
- **`XL` (3–5+ days · phased rollout + cross-OS/eval verification):** Cross-platform kernel sandboxing parity or full evaluation/benchmark infrastructure.

> **Highest-ROI Quick Wins (`P0`/`P1` + `XS`/`S`):** #2 (headless exit codes & explicit approval reasons), #6 (untrusted repo MCP refusal & deny-wins policy), #9 (real verification completion gate), #10 (early-stop + 3-layer loop guard), #12 (turn-0 environment snapshot), #13 (true file + conversation `/rewind`), #14 (crash-durable session locking & torn-tail JSONL repair), #15 (ACP/MCP protocol fixes & non-blocking `version`).

---

## P0 — Critical Daily-Driver, Reliability, Security & Footprint Fixes

- **1. Lazy-start stdio MCP servers on first use + idle process reaping** `[P0 · Size: M]`
  - **Gap in `agy`:** Eagerly spawns every configured stdio MCP server on TUI launch — measured at **2,652 MB RSS across 23 processes** idle on a workstation with 18 configured servers (341 MB core + ~2.3 GB across 22 Node/`npx` child processes).
  - **Gravity improvement:** Maintains **1 process / 17.3 MB RSS** at idle regardless of MCP server count. Stdio servers start lazily on first tool call, reap automatically after a configurable idle window (default `10m`), and deduplicate/prefer an HTTP MCP router when configured.
  - **AI scope:** Add lazy connection factory + idle-reap timer to the MCP manager, plus a startup test asserting 1 OS process with N configured stdio servers.

- **2. Eliminate silent headless auto-deny — deterministic policy evaluation & typed exit codes** `[P0 · Size: S]`
  - **Gap in `agy`:** In headless mode (`agy -p`), tools requiring `command` permission are silently auto-denied and often yield an empty/unactionable failure, breaking CI, scripts, and multi-agent orchestrators.
  - **Gravity improvement:** Headless runs never terminate silently. Every run emits one explicit typed outcome (`done`, `done_unverified`, `blocked`, `needs_approval`, `budget_exhausted`, `stalled`, `error`) mapped to stable exit codes (`0, 1, 2, 3, 4, 5, 6, 7, 130`). When blocked on permission, `needs_approval` (exit `5`) prints the exact blocked action and the narrow policy rule required to allow it.
  - **AI scope:** Replace headless silent-deny branch with typed outcome enum, exit-code table, and structured refusal payload; add headless integration tests for every outcome.

- **3. Mandatory fail-closed OS sandboxing by default across shell commands, stdio MCP servers, hooks, and LSPs** `[P0 · Size: L]`
  - **Gap in `agy`:** Relies primarily on prompt/model review and regex checks rather than kernel-enforced filesystem and network isolation on every child process.
  - **Gravity improvement:** Runs every shell command, stdio MCP server, plugin hook, and LSP child inside **macOS Seatbelt** or **Linux `bubblewrap`** by default:
    - **Write boundary:** Only workspace + per-run temp directory (with writable temp `GOCACHE`/`XDG_CACHE_HOME` so build toolchains succeed on turn 1 under read-only `$HOME`). Writes to `.git/hooks`, `.git/config`, agent policy/settings, and MCP configs are kernel-denied even inside the workspace (watch for SBPL raw regex escaping so `\.` isn't double-escaped).
    - **Read boundary:** `~/.ssh`, `~/.aws`, `~/.config/gcloud`, OS keychains, and shell history are kernel-denied; ambient API keys are stripped from MCP child environments.
    - **Network boundary:** OS network off by default, routed exclusively through an in-process loopback HTTP/`CONNECT` allowlist proxy (with pooled `http.Transport` and half-closed `CloseWrite` + `WaitGroup` tunnel draining so responses never truncate).
    - **Fail closed:** Never silently runs commands unwrapped if the sandbox is unavailable (including partial/unimplemented Landlock tiers); requires explicit, logged `--no-sandbox` or `--host-is-sandboxed` flags and verifies confinement via live `sandbox-exec` escape tests in CI.
  - **AI scope:** Implement OS profile generator, loopback allowlist proxy, fail-closed wrapper applied uniformly to shell/MCP/hooks/LSP, and live adversarial sandbox escape tests.

- **4. Cut binary size (~22×) and cold startup/idle core RSS (~9–20×) by removing eager heavy imports & bounding GC** `[P0 · Size: M]`
  - **Gap in `agy`:** `219 MB` Go binary; `agy --version` takes `59 ms` and `123.5 MB` peak RSS; idle core TUI sits at `341 MB` RSS even before MCP children. Heavy eager init graphs (e.g., `glamour`/Chroma/Bluemonday, bundled browser/analytics stacks) tax every short-lived CLI call.
  - **Gravity improvement:** `10 MB` stripped Go binary, `6.35 ms / 14.0 MB` peak RSS for `--version`, `43.8 ms` to first interactive TUI frame, `17.3 MB` idle TUI RSS, and `10.5 MB` heap on a 100-turn session. Achieved by replacing `glamour` with a lazy-initialized `goldmark` + `lipgloss` renderer, deferring environment/git/MCP probes off frame 1, applying a configurable `GOMEMLIMIT` (`256 MiB` default), and enforcing automated CI regression gates (`PERF-1..9`, failing on >10% regression).
  - **AI scope:** Audit `init()` graph with Go `-memprofile`/linker symbols, replace `glamour` with lazy `goldmark`+`lipgloss`, move non-critical startup probes lazy, add `GOMEMLIMIT`, and wire a perf gate script in CI.

- **5. Unified fail-closed secret redaction & value-preserving `.env` edits** `[P0 · Size: M]`
  - **Gap in `agy`:** Secret files read or printed via shell commands (`cat .env`, `grep`, `printenv`) can leak live credentials into model context, session logs, and diagnostic traces.
  - **Gravity improvement:** One shared redaction path covers `view_file`, `grep_search`, `run_command` (with an automatic post-command secret rescan so newly written secrets are redacted from that same command's output), session logs, diagnostic logs, and bug bundles. `.env` and secret files stay usable in every mode: the model sees keys and typed placeholders (`<redacted:secret>`), edits patch by key and rehydrate untouched real values on disk so placeholders never clobber real secrets, and `config set` refuses secret-shaped values outright.
  - **AI scope:** Implement workspace secret classifier + placeholder/rehydrate patcher + post-command rescan wired into executor, logger, and config writer, with end-to-end redaction tests.

- **6. Untrusted repository boundary hardening (MCP refusal, deny-wins policy, budget floors, shell/git command unwrapping)** `[P0 · Size: S]`
  - **Gap in `agy`:** Untrusted repository configs can register arbitrary stdio MCP servers, loosen user guardrails, or bypass simple prefix checks via `sh -c "..."`, `eval`, or `git -C ...` global flags.
  - **Gravity improvement:** Automatically ignores repo-local MCP configs (only trusted user config registers MCP servers); repo policies can only *narrow* user policies (`deny` always wins); negative/zero repo budget overrides (`budget.dollars: -1`) cannot disable a positive user ceiling; destructive-command detection recursively parses `sh -c`/`bash -c`/`eval` subcommands and normalizes git global flags (`-C`, `-c`, `--git-dir`) plus `rebase`/`reset --hard`/`push --force`; plugin installs reject path traversal (`../`).
  - **AI scope:** Tighten config/policy merge precedence, add recursive command/git-flag parser and negative-budget validator, and add adversarial unit tests for each bypass vector.

---

## P1 — High-Impact Agent Quality, Context Economy & Protocol Reliability

- **7. Deferred MCP tool loading (`tool_search` + `mcp_invoke`) with prompt-cache stability** `[P1 · Size: M]`
  - **Gap in `agy`:** Mounting dozens/hundreds of MCP tool schemas inflates billed input tokens on every turn, degrades tool selection, and breaks implicit prompt caching whenever servers change tool lists mid-session.
  - **Gravity improvement:** Above 20 MCP tools, Gravity freezes the declared tool surface per session and exposes `tool_search` (intent-ranked lookup returning schemas on demand) + `mcp_invoke`, keeping declared tool schemas compact and byte-identical for the full session so Gemini's 95% implicit cache prefix holds.
  - **AI scope:** Add threshold-triggered tool index, `tool_search`/`mcp_invoke` router, and a prefix-immutability test across simulated MCP tool-list change notifications.

- **8. Cache-preserving context pipeline: byte-stable prefix + batched observation masking + structured 128k compaction** `[P1 · Size: M]`
  - **Gap in `agy`:** Per-repo or per-turn mutations inside `systemInstruction` break cross-session/turn prompt caching; rolling per-turn pruning busts caches; generic summarization drops exact user requirements and failed-attempt history, and mid-turn pruning can orphan tool call/response pairs (causing Gemini HTTP 400s).
  - **Gravity improvement:**
    - System prompt + tool declarations are byte-identical across turns and sessions (repo `GEMINI.md`/`AGENTS.md` and environment snapshot live in user turn 0).
    - **Batched observation masking:** Once 20 tool observations accumulate beyond the newest 10, the oldest 10 collapse in one batch into one-line artifact pointers (never mutating current-turn model steps or thought signatures).
    - **128k working-view compaction:** Preserves the newest 30% verbatim and replaces the middle with a structured state snapshot carrying verbatim user requirements, files touched, decisions, last verification status, failed approaches, and current plan.
    - **Balanced call/response invariants:** Declined tool calls and compaction boundaries always preserve matched `functionCall`/`functionResponse` pairs and thought signatures (verified by regression tests).
  - **AI scope:** Move repo instructions to turn 0, implement batched masker + structured compactor with signature/pairing invariant tests, and track cached-token share per turn.

- **9. Real verification completion gate (`done` vs `done_unverified`)** `[P1 · Size: S]`
  - **Gap in `agy`:** Agents can declare success after edits without running a passing test/build/typecheck, or satisfy naive regexes with trivial shell commands (`echo tests passed`).
  - **Gravity improvement:** Tracks workspace mutations and requires a real verification command (build, test suite, typecheck, lint — explicitly rejecting echo/printf spoofing) to exit `0` *after the final edit* before marking a run `done`. Otherwise exits `done_unverified` (exit code `3`) so CI and users immediately know edits were not verified.
  - **AI scope:** Add edit-timestamp/turn watermark + strict verification-command matcher (with negative tests for `echo test ok` and failed test runs) to the loop stop path.

- **10. Two-stage early-stop guard (`next-speaker`) + 3-layer loop/stall detector** `[P1 · Size: S]`
  - **Gap in `agy`:** Models occasionally stop mid-task with open plan items or spin on repeated identical tool calls / degenerate text loops, wasting tokens or returning incomplete work.
  - **Gravity improvement:** Before accepting a no-tool-call turn as finished, runs a deterministic + fast-model next-speaker check (yielding to the user if asked a question, otherwise sending up to 2 automatic continuations naming open plan items or missing verification). Simultaneously runs 3-layer loop detection (5 identical consecutive tool calls, 10× repeated 50-char text chunks, and periodic turn-30+ LLM stall checks), issuing one corrective nudge before clean `stalled` exit (exit `7`).
  - **AI scope:** Wire deterministic next-speaker + call/chunk repetition detectors into the loop stop handler with unit tests covering early stop, question yield, nudge, and stall exit.

- **11. Transactional edit engine: stale-read protection, 2-rung repair ladder, syntax gate & sandboxed LSP diagnostics** `[P1 · Size: M]`
  - **Gap in `agy`:** Failed exact-match edits waste full model turns; concurrent external edits can be silently overwritten; edits can corrupt CRLF/UTF-16 files; syntax/type errors aren't caught until the model runs a full build later.
  - **Gravity improvement:** Enforces read-before-write + content-hash stale-read rejection; exact-unique all-or-nothing atomic writes (`temp + fsync + rename`) preserving UTF-8/UTF-16/Latin-1 and LF/CRLF; a 2-rung repair ladder on mismatch (whitespace/indentation normalization → fast-model minimal target fixer); immediate post-edit syntax parsing; and capped, sandboxed LSP diagnostics returned inline in the edit tool result — plus actionable error messages showing why a match failed and how to fix the call.
  - **AI scope:** Add read-hash tracker, encoding/CRLF preservation, flexible matcher + repair hook, syntax/LSP post-edit hook, and table-driven edit corpus tests.

- **12. Turn-0 read-only environment snapshot** `[P1 · Size: XS]`
  - **Gap in `agy`:** Coding runs routinely spend their first 2–4 turns running `pwd`, `ls`, `git status`, and toolchain version checks before touching code.
  - **Gravity improvement:** Runs one bounded (`≤ 15s`), read-only compound probe lazily at turn 0 (cwd, capped top-level listing, git branch/status, installed Go/Python/Node/Java/Rust/GCC/G++ versions, package managers, free memory) and injects it into the first user turn — saving 2–4 round trips while keeping the system prompt cache-identical.
  - **AI scope:** Single ~80-line helper invoked lazily on first prompt (never blocking TUI frame 1) with timeout and unit tests.

- **13. True file + conversation `/rewind` (preserving permissions & external-edit safety)** `[P1 · Size: S]`
  - **Gap in `agy`:** Conversation rollback does not reliably undo on-disk file changes together with conversation state, preserve executable permissions (`0755`), or stay consistent after compaction.
  - **Gravity improvement:** Records pre-edit and post-edit content hashes per turn so `/rewind` atomically restores every modified/created file (preserving original file modes like `0755`, refusing with an explanation if changed externally since), persists truncated conversation history to disk, and shifts/clamps rewind turn markers safely across `/compact`.
  - **AI scope:** Add per-turn file snapshot history, external-modification conflict check, permission-preserving restore, and `/compact`-aware mark shifting + tests.

- **14. Crash-durable session persistence: lock-ordered `Open`, atomic writes, torn-tail JSONL repair & symlink-safe resume** `[P1 · Size: S]`
  - **Gap in `agy`:** Multiple terminals attaching to one session or mid-write crashes risk log corruption; symlinked paths (e.g. `/tmp` vs `/private/tmp`) or empty sessions can break resume detection.
  - **Gravity improvement:** Stores sessions as an append-only JSONL event log + rebuildable FTS index under `0700`/`0600` permissions. Acquires exclusive `flock` *before* any metadata/migration/repair mutation (second attach gracefully opens read-only and refuses writes); writes metadata/workdir/history via atomic temp+fsync+rename; truncates crash-torn trailing JSONL fragments on writable open (`repairTornTail`) so subsequent `O_APPEND` writes stay valid and sequence numbers stay contiguous; enforces schema versioning (`SCHEMA_TOO_NEW` refusal); and canonicalizes working dirs via `EvalSymlinks` while preferring sessions with non-empty history so empty launches never shadow a real conversation.
  - **AI scope:** Tighten lock ordering, add atomic file helper + `repairTornTail` + `EvalSymlinks` history-filtered resume, and add crash-simulation + read-only-lock tests.

- **15. Hardened MCP & ACP protocol correctness + non-blocking `version`** `[P1 · Size: S]`
  - **Gap in `agy`:** Observed in `agy` `1.5.14–1.5.18`:
    - `agy version` probes TTY / writes stderr in ways that can deadlock headless callers if stdin/stderr aren't redirected.
    - `agy acp --stdio` sends string JSON-RPC IDs (`"1"`) on `session/request_permission` and non-standard `optionId` names (`"deny"` vs `"reject"`), breaking strict ACP clients.
    - Interleaved stdio MCP notifications/server-initiated requests or cancelled RPCs can desynchronize or race readers.
  - **Gravity improvement:**
    - `gty --version` / `gty version` never touches TTY, runs in `6.35 ms`, and propagates build version (`-X main.version=...`) into MCP `clientInfo` and ACP `agentInfo`.
    - Stdio MCP uses a single dedicated reader goroutine correlating numeric IDs, skipping both unsolicited notifications *and* server-initiated JSON-RPC requests (`ping`) with colliding IDs, and cleanly discarding late replies after context cancellation (zero data race under `-race`).
    - HTTP MCP sends `Accept: application/json, text/event-stream`, rejects non-2xx HTTP status codes with body snippets, and validates matching response IDs.
    - ACP server tracks per-turn cancel tokens (`cancels[sessionID][turnID]`) + `sync.WaitGroup` EOF shutdown drain, returns spec-compliant `stopReason: "cancelled"` (not a JSON-RPC error), extracts `embeddedContext` `resource.text`, truthfully advertises `loadSession: false` and validates `session/load`, and retains stateful per-session conversation history across multi-turn `session/prompt` calls.
  - **AI scope:** Audit ACP JSON-RPC ID/cancel/capability compliance, adopt single-reader ID-correlated stdio MCP loop + HTTP status/ID checks, detach `version` from TTY, and add `-race` concurrency tests.

---

## P2 — Security Depth, Multi-Account Control, Developer Ergonomics & Tooling

- **16. In-process goroutine subagents with zero extra OS processes, strict tool subsets & isolated git worktrees** `[P2 · Size: M]`
  - **Gap in `agy`:** Subagent/helper spawning incurs extra process/memory overhead and can create write contention when multiple agents touch the same working tree.
  - **Gravity improvement:** Specialized subagents (`explore`, `review`, `worker`) execute as goroutines in the main Go process (**0 extra OS processes, `0.00 MiB`/subagent delta**), bounded to depth 1 and concurrency 3, sharing a global in-flight model-call limiter (`MODEL-13`), inheriting parent hooks and a permission mode never looser than the parent's, and running write-workers inside isolated git worktrees that return diffs for parent review.
  - **AI scope:** Implement goroutine subagent runner with per-kind tool allowlists, global concurrency semaphore, worktree isolation, and `-race` + memory-delta budget tests.

- **17. Prompt-injection framing + ANSI-safe hidden-character provenance** `[P2 · Size: S]`
  - **Gap in `agy`:** Tool/web/MCP outputs are returned raw without `<untrusted_context>` framing, pasted terminal input isn't isolated, and hidden zero-width/bidi characters aren't flagged to the model or command reviewer.
  - **Gravity improvement:** Wraps tool, web, MCP, and hook outputs in `<untrusted_context>` (neutralizing forged closing/system tags); wraps pasted TUI text in randomized `<pasted_content id="...">` tags; counts hidden zero-width, bidi, and control runes after stripping legitimate ANSI CSI/OSC color sequences (`HiddenCharCount` — zero false positives on colored `go test` output); attaches `[PROVENANCE: N hidden ...]` notes to both tool responses and auto-mode reviewer prompts; and gates a prompt-injection corpus in CI (`100%` catch rate).
  - **AI scope:** Add tag neutralizer, ANSI-stripping `HiddenCharCount`, pasted-content wrapper, provenance injection into tool/reviewer paths, and a CI corpus test.

- **18. Strict symlink-escape refusal across search and directory tools** `[P2 · Size: XS]`
  - **Gap in `agy`:** Workspace search/glob/list tools can follow symlinks pointing outside the repository root or into credential directories (`~/.ssh`, `~/.aws`).
  - **Gravity improvement:** Every candidate path in `grep_search`, `find_by_name`, `list_dir`, and file tools resolves symlinks through `Workspace.Resolve` and checks `sandbox.ReadDenied`, refusing outside-workspace targets with `PATH_OUTSIDE_WORKSPACE`.
  - **AI scope:** Funnel all file/search walkers through one symlink-resolving workspace boundary helper and add adversarial symlink-escape tests.

- **19. Multi-account registry, explicit user-declared failover chains & persisted spend ceilings** `[P2 · Size: M]`
  - **Gap in `agy`:** Switching accounts, capping session/account spend, and avoiding accidental cross-billing between subscription quota and metered API keys lack explicit user controls and auditability.
  - **Gravity improvement:** Multi-account store (`auth list/switch`), explicit user-declared failover chains (`AUTH-13`) that *never* silently cross from subscription to metered API keys (`AUTH-11`), persisted per-account spend ceilings (`AUTH-14`), live quota/rate-limit inspection (`gty usage`), and per-turn token/cached-token/USD cost telemetry in both TUI and JSON outputs.
  - **AI scope:** Add account store + keychain separation, explicit failover chain state machine with no-silent-money-cross invariant, persisted ceilings, and usage/cost reporting.

- **20. AIP-193 structured errors, `gcloud`-consistent CLI grammar, `--format` projections & strict flag parsing** `[P2 · Size: S]`
  - **Gap in `agy`:** Prose error strings force automation to parse stderr; inconsistent flag/subcommand layouts complicate scripting.
  - **Gravity improvement:** All JSON/stream-json/ACP errors emit Google AIP-193 `ErrorInfo` (`code`, `message`, `UPPER_SNAKE_CASE` `reason`, `domain`, structured `metadata`) audited bidirectionally in CI against `docs/errors.md`; uniform `GROUP COMMAND` grammar across 26 subcommand groups; both `--flag=val` and `--flag val` parsing with strict `ExitUsage` (`2`) validation; `gcloud`-style `--format=json|yaml|table|value|csv|none` projections; and 6-section man-page `help`.
  - **AI scope:** Define typed error catalogue + CI doc-parity check, normalize CLI flag parser and `--format` projector, and add binary E2E flag/error tests.

- **21. Zero-token `doctor`, redacted `doctor --bundle`, and separated structured diagnostic logging** `[P2 · Size: S]`
  - **Gap in `agy`:** Diagnosing environment/sandbox/auth/MCP issues lacks a zero-token preflight check and safe bug-report archive.
  - **Gravity improvement:** `doctor` verifies sandbox, auth/accounts, backend reachability, MCP servers, and terminal capabilities with exact fixes at zero token cost; `doctor --bundle` builds a `0600` secret-redacted `.tar.gz` listing every included file; rotated JSONL diagnostic logs stay separate from session logs and omit prompt/tool contents unless explicitly opted in.
  - **AI scope:** Implement `doctor` check suite, redacted tarball bundler, and rotated diagnostic logger with redaction unit tests.

- **22. Background shell readiness detection (`ready_when`), event-driven status & zero-orphan process-group cleanup** `[P2 · Size: S]`
  - **Gap in `agy`:** Waiting on dev servers/background tasks relies on wasteful sleep loops, and interrupted runs or exits can leave orphaned background processes behind.
  - **Gravity improvement:** `run_command` supports `background: true` + `ready_when` (stdout regex or TCP port readiness); `command_status` returns immediately on new output, readiness, or exit instead of sleeping full intervals; `Esc` kills the full process group within 1s; process exit terminates every spawned process group cleanly.
  - **AI scope:** Wrap child commands in process groups (`Setpgid`), add readiness watcher + channel-notified `command_status`, and add orphan/interrupt cleanup tests.

- **23. Sandboxed lifecycle hooks (`pre_tool`, `post_tool`, `user_prompt`, `stop`) with frozen JSON contract & timeouts** `[P2 · Size: S]`
  - **Gap in `agy`:** Custom automation/guardrail hooks need predictable schemas, hard timeouts, untrusted-output isolation, and OS confinement so a hung or buggy hook cannot wedge or compromise a run.
  - **Gravity improvement:** Frozen JSON stdin/stdout schema (`docs/protocol.md`), 10s default kill timeout, OS sandboxing (`SBX-6`), non-zero exit blocking with model-visible explanation, and `<untrusted_context>` wrapping on hook stdout.
  - **AI scope:** Standardize hook runner with timeout + sandbox wrapper + schema doc and add live hook-blocking and Seatbelt-confinement tests.

- **24. Native-in-process Gemini API tools (`research`, `analyze`, `image`, `files`) + resilient Deep Research runner** `[P2 · Size: M]`
  - **Gap in `agy`:** Running Gemini Deep Research, multimodal file analysis, or image generation forces users out of the agent into separate CLIs/scripts with separate auth and timeouts too short for multi-minute research jobs.
  - **Gravity improvement:** Native Go `research`, `analyze`, `image`, and `files` exposed across CLI, TUI slash commands, and opt-in policy-gated agent tools sharing one account/credit setup — with Deep Research supporting `90m` default timeout, immediate interaction ID output, `--status`/`--resume`, `SIGINT` resume trap (exit `130`), and plural `errors` array decoding (plus lazy shell-out for `tts`/`music`/`video`/`transcribe` only when `gemini-api` is installed).
  - **AI scope:** Wire native Go SDK handlers for Interactions Deep Research + `analyze`/`image`/`files`, unify auth/policy gating, and add Interactions polling/error/resume tests.

---

## P3 — Accessibility, Privacy, Evaluation & Release Engineering

- **25. Accessible inline Bubble Tea TUI: WCAG-AA light/dark palettes, sub-ms streaming input, cancel-safe approvals & stateful `--screen-reader`** `[P3 · Size: S]`
  - **Gap in `agy`:** Light-terminal readability, contrast verification, streaming input responsiveness, approval goroutine cleanup on cancel, and screen-reader usability can silently regress without automated checks.
  - **Gravity improvement:** Inline borderless transcript (preserving native terminal text selection and scrollback) with `theme=auto|light|dark` via `COLORFGBG`/OSC 11; Material-3-derived light and dark palettes CI-verified to **WCAG AA** (`4.5:1` text / `3:1` UI); `0.84 ms p95` streaming keystroke latency; cancel-safe inline approvals with diff previews and 3 scopes (`once`, `session`, narrow policy rule); stateful multi-turn `--screen-reader` append-only mode with `/quit`; `NO_COLOR`/ASCII-glyph fallbacks; and 40 automated PTY visual regression scenarios.
  - **AI scope:** Add CI WCAG contrast test, `COLORFGBG` light/dark theme switch, cancel-aware approval channel `select`, stateful `--screen-reader` loop, and PTY snapshot suite.

- **26. Explicit privacy manifest & telemetry-off-by-default posture** `[P3 · Size: XS]`
  - **Gap in `agy`:** Observed opening out-of-band browser/analytics connections (`play.googleapis.com`, analytics endpoints) alongside generation traffic without a single concise disclosure/purge reference.
  - **Gravity improvement:** Telemetry strictly off by default (opt-in OTel export to a user-chosen endpoint only), paired with a CI-checked `docs/privacy.md` documenting every network destination, local state file/permission, and exact purge commands.
  - **AI scope:** Gate optional telemetry behind explicit flag/config and publish a CI-checked `docs/privacy.md`.

- **27. Built-in paired evaluation harness, prompt-hash gating & honest multi-attempt selection (`--review`, `--attempts`)** `[P3 · Size: M]`
  - **Gap in `agy`:** Prompt and completion-flow changes can silently regress solve rates; multi-model "Battle Mode" can obscure single-attempt reliability if `pass@1` isn't reported alongside verifier-selected results.
  - **Gravity improvement:** Versioned prompt templates with hash tracking, built-in `eval run|report --compare` computing paired 95% confidence intervals and git-history leak checks, post-edit `--review` diff subagent, and `--attempts=1..5` + `--attempts-models` in isolated worktrees reporting `pass@1` separately from verifier-selected outcomes.
  - **AI scope:** Add prompt-hash telemetry, persistent eval store with paired CI reporter, worktree multi-attempt selector, and `--review` subagent.

- **28. Supply-chain, Gatekeeper & continuous quality gates in CI** `[P3 · Size: S]`
  - **Gap in `agy`:** Performance, race conditions, sandbox regressions, and macOS notarization/stapling issues are easy to miss without automated release/CI gates.
  - **Gravity improvement:** Automated CI enforcing `go vet`, zero-warning `staticcheck`, full `go test -race`, live Seatbelt escape tests, `PERF-1/2/3/7` regression checks, SPDX-2.3 SBOM generation, and Gatekeeper-level `spctl --assess` + `xcrun stapler validate` release checks (not just `codesign --verify`).
  - **AI scope:** Add CI workflow jobs for `-race`, `staticcheck`, perf check, sandbox escape suite, SBOM, and `spctl`/`stapler` release verification.
