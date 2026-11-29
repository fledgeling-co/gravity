# Changelog

All notable changes to **Gravity (`gty`)** are documented in this file.

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

---

## [0.2.1] - 2026-11-29

Gravity `v0.2.1` is a comprehensive **full-codebase security hardening, reliability, and code-hygiene release** resolving **146 confirmed findings** from a deep whole-repository audit across 8 remediation waves (all 52 Go packages passing `-race`, `211/211` PRD v1.0 + `44/44` PRD v2.0 gates, `0` `govulncheck` vulnerabilities, all performance budgets green, and `51/51` deterministic real-PTY `tui-shots`).

### Security

#### Security Core, Sandbox, Policy & Workspace
- **Policy AST & rule hardening:** Decoded POSIX backslash escapes and ANSI-C `$'...'` quoting in `wordLit`; failed closed on dynamic command names and dynamic arguments of destructive/restricted commands; removed `go vet` from read-only allowlists; blocked dangerous read/exec flags (`--pre`, `--pre-glob`, `--textconv`, Go tool-exec, attached/clustered short flags) and expanded destructive git coverage (`commit --amend`, `stash drop/clear`, `tag -d`, `reflog expire/delete`, `worktree remove -f`, `filter-branch`, `filter-repo`, `push -d`, `branch -f`); added `builtin`/`exec`/`doas`/`runuser` wrappers and `fish`/`ash`/`mksh` shells; unwrapped literal heredoc/herestring shell scripts and failed closed on dynamic/file stdin redirects; delegated legacy `Policy.Evaluate`/`IsDestructive` to AST compound evaluation; case-folded guardrail paths and tracked `cd` across branches/redirects; rejected whitespace `CommandPrefix` blanket allows, preserved repo `Ask` rules (`Deny > Ask > Allow`), and failed closed on unknown policy effects.
- **Sandbox & loopback proxy hardening:** Inserted `--` end-of-options terminators before wrapped argv; unified `SeatbeltProfile`/`BwrapArgs` with symlink-canonicalized `*WithExtraDirs` masking and `os.Lstat` checks for `/dev/null`/`--tmpfs` masks; fixed root `/` path matching and exact workspace `policy.json` write-deny scoping; blocked DNS-rebinding SSRF to loopback/link-local/private/unspecified IPs via single-resolve `DialContext` in both HTTP and `CONNECT` proxy flows; drained buffered hijack bytes, tore down active tunnels on `Proxy.Close()`, and bounded `Proxy.denied`.
- **Workspace, redaction, framing & keyring:** Resolved dangling symlinks and rejected symlink loops in `Workspace.Resolve`; fixed multi-line dotenv `Rehydrate`; opened files non-blockingly (`O_NONBLOCK` + `f.Stat()`) to eliminate FIFO hangs and Stat-Open TOCTOU; bounded `View` reads and fixed UTF-16LE/BE tail alignment; validated and dynamically neutralized `untrusted.Wrap` tags (including `persistent_memory`) and restricted `HiddenCharCount` ANSI stripping to SGR CSI sequences; expanded secret redactor patterns (Base64/RFC 6750 Bearer tokens, multi-dot `ya29.` access tokens, `1//` Google refresh tokens, truncated PEM keys); hardened `internal/keyring` with read timeouts, `--` guards, target validation, and macOS `security -i` failure checks; added `ReasonTOSViolation` to `internal/errs` and `docs/errors.md` with an AST-enforced catalogue test.

#### Auth, Models, Gemini API & AgyDrive
- **Accounts, auth & transports:** Skipped `TOSDisabled` accounts during failover and enforced `SECRET_IN_CONFIG` refusal + atomic `0600` persistence in `account.Store.Save`; preserved consumer `AuthMethod`, added `TokenContext`, unlocked before `OnRefresh`, guarded `ExpiresIn <= 0`, and hardened binary credential scanning with bounded regular-file checks; validated/escaped URL path segments in `gemapi` and `model`; blocked HTTP redirects, bounded HTTP timeouts, enforced HTTPS + request validation + inline error/truncation checks in `GatewayTransport`; stopped double-counting OpenAI `reasoning_tokens`; clamped `Retry-After` overflow and parsed HTTP-date retry headers; detected truncated Gemini SSE streams and capped accumulated OpenAI tool arguments.
- **AgyDrive, media & plan concurrency:** Unexported `agydrive.Client.onUpdate`/`onPermission` (all callers synchronized via `SetOnUpdate`/`SetOnPermission` and `SpawnWithOptions`), unblocked pending ACP calls on reader exit, made `Session.Close` idempotent, hardened `ApprovalServer` Unix-socket permissions/timeouts/shutdown, and enforced `CommandRefusal` + output redaction/capping on `GatedHost.Call` hooks; added `SpawnMediaContext` with media-tool allowlists, base-URL/cloud env scrubbing, and safe media output containment; unexported `plan.Plan.items` and enforced atomic ID/status validation in `Plan.Replace`/`Plan.Add`.

#### MCP, Extensions, Hooks, Plugins & Config
- **Fail-closed hook sandboxing & MCP isolation:** Enforced `SetSandboxOutcome` fail-closed OS sandboxing and stripped Gravity/Google/Gateway API keys from lifecycle hook environments; isolated MCP keyring namespaces with canonical `ResourceURL` + `ServerScope` token binding; defended OAuth/HTTP transports against SSRF, redirects, issuer mix-ups, and cleartext remote HTTP; enforced 8 MiB stdio MCP frame caps and Unix process-group teardown on `Close`; serialized per-account OAuth token refreshes and rejected control characters in token fields.
- **Plugins, marketplaces, skills & config:** Enforced git marketplace transport allowlists (`protocol.ext.allow=never`), collision-safe cache dirs, manifest name validation, and anti-hijack checks; re-checked plugin root containment across install/update/contributions/doctor; enforced symlink containment and `SBX-3` `ReadDenied` across skills, commands, hooks, repo configs, and cross-harness migrations; added `ValidateServerConfig` secret-key checks and anchored `IsSecretRef`; tightened `Sensitive` repo config narrowing and bounds on `concurrency.max`/`mcp.idle_timeout_minutes`; fixed race-free lazy redactor init and single-write JSON diagnostics; standardized `config.ConfigDir()` (`XDG_CONFIG_HOME` parity) and propagated rollback errors on `UninstallPlugin`.

#### Edit, Context, Sessions, Git, Daemon, Schedule & Voice
- **Instruction discovery & context framing:** Bounded `ctx.DiscoverInstructions` to the git repo root (or `cwd` outside git) with symlink containment, regular-file `O_NONBLOCK` checks, `SBX-3` `ReadDenied` filtering, and bounded reads; neutralized untrusted framing tags in `WrapContext` and compaction snapshots.
- **Sessions, git, LSP, edit & background services:** Always redacted secrets in `session.SaveHistory`, `session.Append`, nested typed maps/slices, and zip exports/imports; refused overwriting existing session directories on `Create`/`Fork` and fixed multibyte UTF-8 panics in `makeSnippet`; consolidated hardened git execution (`internal/git/hardened.go` disabling hooks/fsmonitor/filters and blocking `.worktreeinclude` `.git` symlink escapes) and aligned `internal/git` with `internal/policy`; enforced fail-closed sandboxing, process-group teardown, redacted diagnostics, and non-deadlocking server-reply dispatch in `LSPServer`; rejected overlapping `ApplyLineEdits` ranges and hardened `edit.Engine`/`History` concurrency and special-file guards; eliminated daemon PID-reuse kill hazards with per-session kernel flock/socket verification and throttled log-metadata fsyncs; sanitized `DraftInstructions` and bounded memory recall; rolled back schedule state on persist failure; hardened `voice` audio reads (`IsRegular`/`O_NONBLOCK`) and BiDi stripping.

#### Runtime, ACP, Code Mode & Shell
- **Executor, tools & Code Mode:** Enforced `CommandRefusal`, path/sandbox/`WS-6` validation, and Seatbelt + per-call proxy sandboxing on `gemini_*` media tools; enforced `SBX-3` `ReadDenied` across `view_file`/`view_file_outline`/`list_dir`/`gemini_analyze`; routed `code_mode_exec` scripts, pipelines, and nested RPC `run_command` calls through `POL-3` review and rejected nested `background=true`; enforced `AllowedTools`/`DisallowedTools` and policy command/path evaluation in `mcp_invoke`; redacted/capped hook and delegate outputs; honored `policy.Ask` across all `GateCall` branches; refreshed secret rescans before persisting command artifacts; parsed shell AST in `CrossesSandbox` and `isVerification`.
- **Loop, shell, ACP & MCP lifecycle:** Fixed terminal outcome/failover preservation in `RunWithSteer` and per-run usage reset; tracked in-flight stdio MCP calls in `lazyConn` with singleflight dialing outside locks; bounded shell runner & `JobManager` buffers (4 MiB), `readyRe` tail matching, status wait caps, `SIGKILL` escalation, and `Executor.Close` cleanup; enforced strict Draft-7 allowlists in `--json-schema`; serialized per-session ACP prompts and closed/bounded Code Mode RPC connections; preserved user/model alternation in compaction and copy-on-write observation masking.

### Fixed & Hardened

#### TUI, Theme, Strings & Usage
- **Unified terminal-escape sanitization:** Consolidated all 11 ad-hoc sanitizers into `internal/tui/termsafe` (stripping 7/8-bit CSI/OSC/DCS/APC/PM/SOS, ST-terminated OSC, and BiDi overrides) and routed screen-reader and all untrusted dynamic TUI fields through it; fixed `mdCache.renderMode` pre-stripping ESC before `sanitizeMD`.
- **Session switches, concurrency & async I/O:** Added `resetForSessionSwitch()` on `/resume` and `/clear`, guarded mid-turn session switches, redacted `/copy`, isolated `LastAssistantText`, and cancelled `/btw` on switch; fixed `Ctrl+C` approval-decline event-loop resumes and `/login` paste leaks; moved blocking I/O in `/mcp`, `/plugins`, `/agents`, `/diff`, `/copy`, and `bgMgr.Attach` into bounded async `tea.Cmd`s; removed `Enter` auto-approval from `/mcp` project trust confirmation; hardened statusline sandboxing and read-only git inspection; fixed splash rune indexing, cursor column offsets, light-theme markdown/diff tokens, and queueing Markdown slash commands while streaming.

#### CLI (`cmd/gty`)
- **CLI security & correctness:** Sandboxed and env-filtered `eval` `verify_cmd` and turn-0 `envSnapshot`; enforced fail-closed `/zdr` across ACP, eval, Gemini API CLI/TUI, failover, and voice; enforced fail-closed policy loading everywhere; redacted MCP headers/args, doctor bundles, rotated/gateway keys, `--add-dir`, and exports/logs; eliminated `compgen -W` injection in bash completions; propagated `--disallowed-tools`, account spend ceilings, and worktree rescans to delegated subagents; forwarded `--add-dir` boundaries into `__acp-tools` and isolated attempt worktrees; fixed driven-`agy` TUI `OnUpdate` races, channel-close panics, and approval cancellation deadlocks; fixed `--verbosity` `warn`/`warning`/`none` parity and trailing global flags after subcommands; added `darwin_all` universal asset selection to `gty update` and portable `zsh -n` checks in completion tests.

### Changed & Code Hygiene

#### CI, Release, Scripts & Atomic Writes
- **Unified atomic persistence (`internal/fsutil`):** Introduced `internal/fsutil.WriteFileAtomic` and `WriteAtomic` (same-directory `CreateTemp` -> `Chmod` -> write -> `Sync` -> `Close` -> `Rename` -> Unix parent-dir `fsync`, with temp cleanup on any failure) and migrated all 16 persistence call sites across `internal/` and `cmd/gty` (including `policy.AppendRule` concurrency protection, `cmd/gty/update.go`, and `internal/tui/composer.go`).
- **Hardened CI, release & verification scripts:** Hardened `.github/workflows/ci.yml` (installing `zsh` on `ubuntu-latest` for genuine completion syntax verification), `.github/workflows/release.yml`, `.goreleaser.yaml`, `scripts/codesign-macos.sh`, `scripts/make-macos-dmg.sh`, `scripts/release-check.sh`, `scripts/prd-gate.sh`, `scripts/perf-check.sh` (with compiled `internal/perf/perfgate` budget checks), and `scripts/tui-shots/` (pinned `requirements.txt` and stricter harness checks).
- **Dead-code & hygiene cleanup:** Wired `internal/tui/strings` and `internal/usage` into live TUI code, removed the duplicate `Composer` wrapper, pruned zero-caller dead exports (`DetectSandbox`, `LoadMCPExported`, `AttachInvokedSkills`, plus Wave B8 dead helpers), and scrubbed residual personal paths from archived decision transcripts.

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
