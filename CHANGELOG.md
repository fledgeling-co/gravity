# Changelog

All notable changes to **Gravity (`gty`)** are documented in this file.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

---

## [0.2.0] - 2026-11-29

Gravity `v0.2.0` completes all **44 PRD v2.0 requirements** across Waves 0–3 and Final Closing Waves on top of the **211/211 v1.0 baseline** (**255/255** traced in [`docs/traceability.md`](docs/traceability.md)) while keeping a **14 MiB** static Go binary, **~20 MiB** idle RSS in **1 OS process**, **~7 ms** cold start, **~40–45 ms** first interactive frame, and **202 µs p95** composer completion.

### Added

#### Sessions & Window UX (`SESS-7..10`)
- **Full `/clear` state reset (`SESS-7`):** `/clear` resets conversation history, turn/cost metrics, active plans, and starts a fresh persisted session.
- **Session naming & window titles (`SESS-8`):** `/rename <title>` persists session titles in schema v2 sessions and emits sanitized OSC 0/2 terminal window titles (`ui.set_window_title`).
- **Searchable `/resume` & `/fork` pickers (`SESS-9`):** Interactive `/resume` picker, `-c`/`--continue` (most recent session in cwd), `-r`/`--resume[=<id|title>]`, and `/fork --pick` (or turn-number fork) with symlink-safe workspace matching and schema v1→v2 `git_branch` backfill.
- **Portable redacted export & guarded import (`SESS-10`):** `/export` and `gty sessions export` write redacted `.md` or `.zip` archives; `gty sessions import` validates archives with zip-slip path traversal protection.

#### Composer & Live Interaction (`TUI-20..29`, `TUI-32`, `PERF-10`)
- **Composer v2 (`TUI-20..21`, `PERF-10`):** Cursor-aware mid-prompt `/` completion supporting built-in commands and multi-skill invocation (`SKILL.md` + `plugin:skill` `<invoked_skills>`), plus pre-indexed `@file` / `@@file` workspace completion benchmarked at **202 µs p95** over 10,000 files & 200 skills.
- **Sandboxed shell escape (`TUI-22`):** `!cmd` (model-visible) and `!!cmd` (local-only) inline shell escapes running inside Seatbelt/`bubblewrap` with output redaction.
- **History, external editor, popups & toasts (`TUI-23..24`):** Persisted `0600` secret-redacted prompt history with `Ctrl+R` reverse search, `Ctrl+G` external `$EDITOR` round-trip, scrollable keyboard/mouse completion popup, and non-blocking toast stack.
- **Streaming turn control & `/btw` (`TUI-25..26`):** `Enter` queues follow-up prompts in FIFO order while a turn streams; `Alt+Enter` / `/steer` redirects the active turn after the current tool batch while preserving `MODEL-2` tool-call/response pairing; `/btw <question>` runs an isolated read-only side query without interrupting the active turn.
- **Notifications, statusline & inspection commands (`TUI-27..29`):** DECSET 1004 focus-suppressed desktop/bell notifications (`notifications.mode`, `notifications.sound`, `notifications.min_seconds`), persistent always-visible context/cost statusline plus user-only sandboxed `ui.statusline_command`, and `/context`, `/copy`, `/theme` (`auto|light|dark`), `/status`, `/doctor`, `/permissions`, `/hooks` (49 built-in slash commands total).
- **Modal `/vim` & opt-in prompt suggestions (`TUI-32`):** `/vim` (`on|off|toggle`, `ui.key_mode=vim`) modal composer with clean `Esc` handoff and wide-rune navigation, plus strictly opt-in predictive ghost text (`ui.prompt_suggestions=true`, off by default).

#### MCP & Extensions (`MCP-1..4`, `EXT-10..13`)
- **MCP v2 CLI & transport (`MCP-1..2`):** Full `gty mcp` CLI (`list`, `get`, `add`, `add-json`, `remove`, `status`, `enable`, `disable`, `reset-project-choices`, `login`, `logout`, `doctor`, `import`) with lazy stdio + HTTP/SSE servers, live health probes, and OAuth 2.1 PKCE tokens stored exclusively in the OS keyring.
- **Content-hashed project trust & `/mcp` modal (`MCP-3..4`):** Repository `.mcp.json` / `.gravity/mcp.json` servers are never auto-trusted — each server requires explicit opt-in approval pinned by SHA-256 definition hash (invalidated on any change), manageable interactively via `/mcp` or reset via `gty mcp reset-project-choices`.
- **4-tab `/plugins` modal & marketplace/skills CLI (`EXT-10..12`):** Interactive `/plugins` modal (`Explore`, `Marketplaces`, `Installed`, `Doctor`) with plugin details + changelog drawer; full `gty plugin`, `gty marketplace` (sparse partial git clones, `changelog`, `auto-update`), and `gty skills` CLI with opt-in cross-harness `SKILL.md` discovery (`skills.discover_other_harnesses`, `skills.extra_dirs`).
- **Cross-harness migration (`EXT-13`):** `gty migrate agy|claude|codex [--apply]` migrates instructions, skills, and sanitized MCP definitions with timestamped `.bak` backups and zero secret copying.

#### Coding Intelligence & Workspace (`EDIT-11..12`, `CTX-10..12`, `POL-7`, `GIT-5..6`, `WS-7`)
- **Multi-language lazy LSP & `lsp_query` (`EDIT-11..12`):** Lazy sandboxed `LSPPool` (`0` idle processes; auto-detects `gopls`, TypeScript, Pyright, `rust-analyzer`, `clangd`, `zls`, `jdtls` + custom servers) wired to diagnostics and the read-only `lsp_query` tool (`lsp.enabled`).
- **Context hygiene & AST policy precision (`CTX-10..12`, `POL-7`):** Dynamic nested `AGENTS.md`/`CLAUDE.md`/`GEMINI.md` discovery injected into user turns (preserving `CTX-1` prompt cache stability), configurable compaction (`context.auto_compact`, `context.compact_threshold_pct`, `context.working_view_tokens`), passing-test output collapse with redacted artifact links (`test_output.collapse_passing`), and `mvdan/sh` POSIX AST compound-command policy evaluation (`POL-7`).
- **Managed worktrees, `/diff` & multi-dir workspaces (`GIT-5..6`, `WS-7`):** `-w`/`--worktree[=<name>]`, `--worktree-ref=<ref>`, `.worktreeinclude` copy support, and `gty worktree list|remove|prune`; interactive scrollable `/diff` viewer with draft-only `c` commit prompt; repeatable `--add-dir` / `/add-dir` wired across `MultiWorkspace` reads, edits, redaction, `/rewind`, Seatbelt/`bubblewrap`, and `__acp-tools`.

#### Memory, Models & CLI (`MEM-1..2`, `MODEL-14`, `CLI-9..10`)
- **Persistent `/memory` & preview-first `/init` (`MEM-1..2`):** Redacted global + per-repo memory (`gty memory list|view|add|forget|recall|toggle`, `/memory`, `save_memory`/`recall_memory` tools, `memory.enabled`, `memory.auto_save`) and repository analyzer `/init` / `gty init` that previews before writing `AGENTS.md` or `GEMINI.md`.
- **Dynamic model routing, `/fast`, `/zdr`, OpenAI/OpenRouter gateway & auto-resume (`MODEL-14`):** Dynamic model catalog with slug auto-correction, `/fast` & `--fast` (`routing.fast`), fail-closed `/zdr` & `--zdr` (`routing.zdr_only`, returning `ZDR_UNAVAILABLE` when unsupported), OpenAI-compatible & OpenRouter SSE gateway (`--backend=gateway` via `AI_GATEWAY_URL`/`AI_GATEWAY_API_KEY` or `OPENROUTER_API_KEY`), and cancellable rate-limit auto-resume (`auth.auto_resume_on_reset`).
- **Headless scripting, shell completions & verified self-update (`CLI-9..10`):** Positional `[prompt]` / `-i`/`--prompt-interactive`, `--json-schema`, multi-turn `--input-format=stream-json`, `--append-system-prompt`, `--system-prompt-file` (hashed into `PromptHash`), `--allowed-tools`/`--disallowed-tools`, `--max-turns`, `--max-budget-usd`, `gty completions bash|zsh|fish`, and SHA-256 checksum-verified `gty update` (with `--check` and version pinning).

#### Multimodal, Background & Automation (`MM-1`, `TUI-30..31`, `EXT-14`)
- **Inline multimodal attachments (`MM-1`):** Inline PNG, JPEG, WebP, and PDF paste/drop and on-demand `Ctrl+V` clipboard chips across Gemini API and OpenAI-compatible gateway (`media.max_attachment_mb`).
- **Opt-in `/voice` dictation (`TUI-30`):** Push-to-talk `/voice` (`F5`) and audio file transcription strictly gated on `voice.enabled=true` (`0` idle microphone/audio processes).
- **Opt-in `--bg` detached sessions & `/agents` inbox (`TUI-31`):** `gty --bg`/`--background` detached session supervisor (`0` idle daemon processes when unused) with `gty attach`, `gty logs`, `gty stop`, `gty queue`, and the `/agents` / `gty agents` Active/Settled inbox dashboard (`←` on empty idle prompt) with snooze and nested subagent inspection.
- **Sandboxed Code Mode & `/schedule` (`EXT-14`):** Opt-in sandboxed `code_mode_exec` tool (`codemode.enabled=true`) with full Seatbelt/`bubblewrap` and policy parity, plus session-scoped `/schedule` (`list|add|pause|resume|stop`) bounded by `schedule.max_iterations` and run USD budgets.

### Security, Toolchain & Verification
- **Go `1.26.11` & zero vulnerabilities:** Bumped `go.mod` to Go `1.26.11` and wired `govulncheck` into `./scripts/gate.sh` and GitHub Actions CI (**0 vulnerabilities**).
- **Canonical gates & E2E coverage (`ENG-8..9`):** Added `./scripts/gate.sh`, `./scripts/prd-v2-gate.sh` (verifying 44/44 v2 IDs, 180 file refs, and 123 `Test*` refs with 0 drift), **12/12** compiled-binary E2E tests (`TestBinaryV2_*`), and expanded real-PTY `tui-shots` from 40 to **51/51** deterministic scenarios.
- **Unified default model:** Unified `cmd/gty` `defaultModel` with `model.DefaultModelID` (`gemini-4-argon`) as the single source of truth across CLI, TUI, and registry.
- **Repo hygiene:** Added `AGENTS.md` symlink to `CLAUDE.md` and synced `docs/PRD-v2.md`, `docs/comparisons.md`, `docs/traceability.md` (255 rows), `docs/config.md`, `docs/errors.md`, and `STATUS.html`.

### Fixed
Resolved **11 issues** uncovered and verified across **3 live Gemini API (`--backend=api-key`) + real-PTY TUI test passes** (commits `4546dab` & `32a235f`):
1. Rendered `/context` via a structured `entContext` entry directly through `RenderContextBreakdown` (eliminating literal ANSI SGR fragments under color and `NO_COLOR`) and reconciled fill and cache percentages with actual last-API `InputTokens`/`CachedInputTokens` from `EvUsage`.
2. Replaced `Model.flush()`'s concurrent `tea.Batch(tea.Println)` loop with an ordered `commitThrough(target)` pipeline and sequenced resize reflow/startup commits so inline scrollback stays strictly chronological.
3. Added `session.SanitizePath` (stripping 7/8-bit ANSI/OSC/CSI/C0/C1/bidi controls without truncating >120-rune paths or collapsing spaces) across `worktree list|remove|prune`, `sessions list|describe`, and session export.
4. Updated `gty tools list` (`text`, `--json`, and `--format=json`) via shared `configuredTools()` to surface enabled Wave 2/3 tools (`lsp_query`, `save_memory`, `recall_memory`, `code_mode_exec`) without spawning idle LSP/MCP subprocesses.
5. Guarded `/rewind` with `if m.running` to refuse mid-turn state mutation while a turn is active.
6. Initialized `m.priced` from `model.NewRegistry()` on startup, `/clear`, `/model`, and `/fast` so `/cost` displays `$0.00` at 0 tokens for priced models while preserving `price unknown` for unpriced models.
7. Added `formatRetryDelay` (never displaying `in 0s` for sub-50ms backoff) and a sequenced `retryWaitDoneMsg` timer that safely transitions `m.step` from `waiting to retry` back to `thinking` with stale-timer cancellation protection.
8. Restored `sessionTitle`, emitted OSC window title updates, and displayed a startup `resumed <label>` notice on `gty -r`/`-c`; unified `cmd/gty` `defaultModel` to `model.DefaultModelID` (`gemini-4-argon`).
9. Separated consecutive `LOOP-3` auto-continuation assistant replies with a clean paragraph break in `internal/runtime/loop.go` while keeping `MAX_TOKENS` continuations seamless and avoiding stray blank lines across tool calls.
10. Accepted global `--format=<spec>` and `--format <spec>` before (and space-separated after) subcommands in `ParseTopFlags` so `gty --format=json tools list` matches `gty tools list --format=json`.
11. Standardized startup resume offers, `-r`/`-c` startup notices, and interactive `/resume` notices on user-turn counts (`countUserTurns`) with singular/plural formatting (`1 turn` vs `N turns`).

---

## [0.1.0-rc2] - 2026-11-28

### Security & Fixes
- Closed all post-publish Panel #9 audit findings (`4410cfb`): strict integer budget validation and non-zero run budget clamps, 5 additional `Sensitive` config keys, symlink-safe `WS-6` secret checks across `view_file`/`edit`/`write_to_file`/`gemini_analyze`, absolute home-directory `CrossesSandbox` checks + 9 `SBX-3` `ReadDenyPaths` + expanded secret redactor patterns, `macos-15` CI/release runner + Darwin Mach-O DMG filter, SSE `promptFeedback`/error + empty-turn/finish-reason handling + transient transport retry, `gty auth login --backend=api-key`, and Linux keyring `Delete` `ErrNotFound` handling.
- Measured `PERF-2` launch latency as the median of 5 runs in CI (`4377d66`).

---

## [0.1.0-rc1] - 2026-11-27

### Added
- Initial public release candidate implementing all **211 PRD v1.0 requirements** (`docs/prd.md`): single-binary Go + Bubble Tea inline TUI, headless CLI (`text`, `json`, `stream-json`), fail-closed macOS Seatbelt / Linux `bubblewrap` sandboxing with loopback allowlist proxy, value-preserving `.env` redaction, transactional `/rewind`, verification completion gate (`done` vs `done_unverified`), lazy stdio MCP + `tool_search` deferral, stateful `gty acp`, in-process goroutine subagents, `MODEL-9` `agy` ACP driver, WCAG-AA light/dark themes, and native Gemini API subcommands (`research`, `analyze`, `image`, `files`, `tts`, `music`, `video`, `transcribe`).
- Published publicly at `github.com/fledgeling-co/gravity` (`c52dd3f`) with brand assets, interactive visualizations, and `docs/architecture.md`, `docs/comparisons.md`, `docs/security-model.md`, and `docs/privacy.md`.
