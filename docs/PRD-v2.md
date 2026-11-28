# Gravity (`gty`) — Comprehensive Technical PRD (v2.0)

**Status:** Implemented & Verified (`v0.2.0-rc1`) · **Date:** 2026-11-29 · **Owner:** Luke Rhodes · **Baseline:** `v0.1.0-rc2` (`docs/prd.md`, 211 shipped v1.0 requirements)  
**Verification Ledger:** 44/44 PRD v2.0 requirements verified in [`docs/goals/requirements-v2.tsv`](goals/requirements-v2.tsv) · Combined v1.0 + v2.0 traceability (255/255 requirements): [`docs/traceability.md`](traceability.md)  
**Target:** Elevate Gravity from a lightweight Gemini harness replacing `agy` into a **full daily-driver terminal coding agent** rivaling **Claude Code, Codex CLI, Grok Build, Antigravity CLI (`agy`), OpenCode CLI, T3 Code (`t3code`)**, and **`agy-plugins`**, while strictly preserving Gravity's signature advantages: single static Go binary, 1 OS process at idle, kernel sandboxing, fail-closed security, and zero telemetry.

---

## Table of Contents

1. [Product Vision, Positioning & Competitive Synthesis](#1-product-vision-positioning--competitive-synthesis)
2. [Existing Shipped Capabilities (`v0.1.0-rc2` Baseline)](#2-existing-shipped-capabilities-v010-rc2-baseline)
3. [New Requirements Specification (`v0.2` – `v0.3`)](#3-new-requirements-specification-v02--v03)
   - [3.1 Critical Bug Fix & Repo Hygiene](#31-critical-bug-fix--repo-hygiene)
   - [3.2 Input Composer v2 & Multi-Skill Ergonomics](#32-input-composer-v2--multi-skill-ergonomics)
   - [3.3 Streaming Control, `/btw`, Notifications & Statusline](#33-streaming-control-btw-notifications--statusline)
   - [3.4 MCP Management v2 & Opt-In Project Trust](#34-mcp-management-v2--opt-in-project-trust)
   - [3.5 Plugin, Marketplace & Skill Ecosystem v2](#35-plugin-marketplace--skill-ecosystem-v2)
   - [3.6 Session Lifecycle, `/rename`, Picker & Portability](#36-session-lifecycle-rename-picker--portability)
   - [3.7 Multi-Language LSP & Code Intelligence](#37-multi-language-lsp--code-intelligence)
   - [3.8 Context Hygiene, Nested Instructions & Policy Precision](#38-context-hygiene-nested-instructions--policy-precision)
   - [3.9 Git Worktrees, `/diff` & Multi-Directory Workspaces](#39-git-worktrees-diff--multi-directory-workspaces)
   - [3.10 Memory, `/init`, Model Routing & Provider Ergonomics](#310-memory-init-model-routing--provider-ergonomics)
   - [3.11 Headless Automation, CLI Parity & Distribution](#311-headless-automation-cli-parity--distribution)
   - [3.12 v0.3 Ecosystem Bets (Multimodal, Voice, Dashboard, Vim, Code Mode)](#312-v03-ecosystem-bets-multimodal-voice-dashboard-vim-code-mode)
4. [Non-Goals & Hard Boundaries](#4-non-goals--hard-boundaries)
5. [Chosen Engineering Best Practices & Guardrails](#5-chosen-engineering-best-practices--guardrails)
6. [Target Code Architecture & Package Map](#6-target-code-architecture--package-map)
   - [6.1 System Architecture & Process Model](#61-system-architecture--process-model)
   - [6.2 Complete Package Map (Existing + New)](#62-complete-package-map-existing--new)
   - [6.3 Phase 0 Shared Contracts & Interfaces](#63-phase-0-shared-contracts--interfaces)
   - [6.4 Storage, XDG Layout & Schema Versioning](#64-storage-xdg-layout--schema-versioning)
   - [6.5 Performance & Resource Budgets](#65-performance--resource-budgets)
7. [Coding Guidelines, Testing & Quality Gates](#7-coding-guidelines-testing--quality-gates)
8. [Order of Work & Multi-Agent Parallel Execution Plan](#8-order-of-work--multi-agent-parallel-execution-plan)
   - [8.1 Execution Dependency Graph](#81-execution-dependency-graph)
   - [8.2 Wave 0 — Serial Foundation & Contract Freeze](#82-wave-0--serial-foundation--contract-freeze)
   - [8.3 Wave 1 — P0/P1 Core Daily-Driver & Ecosystem (5 Parallel Agents)](#83-wave-1--p0p1-core-daily-driver--ecosystem-5-parallel-agents)
   - [8.4 Wave 2 — P1/P2 Intelligence, Worktrees & CLI Parity (5 Parallel Agents)](#84-wave-2--p1p2-intelligence-worktrees--cli-parity-5-parallel-agents)
   - [8.5 Wave 3 — v0.3 Power-User & Ecosystem Bets (4 Parallel Agents)](#85-wave-3--v03-power-user--ecosystem-bets-4-parallel-agents)
   - [8.6 Multi-Agent Git Worktree & Merge Protocol](#86-multi-agent-git-worktree--merge-protocol)
9. [Risks & Mitigations](#9-risks--mitigations)

---

## 1. Product Vision, Positioning & Competitive Synthesis

Gravity (`gty`) already beats first-party and open-source harnesses on **systems engineering**: ~10 MiB static Go binary, 17.3 MiB idle RSS in 1 OS process, fail-closed macOS Seatbelt / Linux `bubblewrap` sandboxing, transactional edits with `/rewind`, lazy stdio MCP + `tool_search`, in-process goroutine subagents, multi-account failover, and `gty acp`.

However, competitive auditing of **Claude Code, Codex CLI, Grok Build, Antigravity CLI (`agy`), OpenCode CLI, T3 Code (`t3code`)**, and **`agy-plugins`** (combining binary CLI audits, GitHub most-upvoted issues/discussions, Reddit across 15 communities, X via Grok, and YouTube transcripts) revealed a clear split:

### What Gravity Already Wins On (Never Regress)
| Competitor Pain Point | Community Signal | Gravity's Existing Advantage |
|---|---|---|
| Terminal scroll-jumps, flicker, broken copy/paste | `claude-code#826` (690 👍), `#18170` (307 👍), `#769` (298 👍) | Inline non-alt-screen Bubble Tea rendering with native scrollback (`TUI-5`, `TUI-6`) |
| No native multi-account switching / failover | `claude-code#18435`, `codex#4432` (135 👍) | Built-in `gty auth` multi-account failover & per-account ceilings (`AUTH-12..14`) |
| Missing `/rewind` reverting both chat + edits | `codex#9203` (508 👍), `codex#11626` (233 👍) | Transactional `/rewind` restoring file mode + content + history (`EDIT-10`, `SESS-3`) |
| Background daemon bloat, 10 GB VMs, high idle RAM | `codex#48195` (194 👍), `codex#25719` (398 👍), `claude-code#22543` | 1 OS process at idle, ~17 MiB RSS, zero background daemon (`PERF-1..8`) |
| Telemetry / privacy leaks / codebase uploads | `claude-code#107757` (814 👍), `t3code#4123` (37 👍), Grok backlash | Zero telemetry by default, unified secret redactor, kernel sandbox (`SEC-1..4`, `SBX-1..6`) |
| Ignoring XDG Base Directory standard | `claude-code#1455` (455 👍), `codex#1980` (142 👍) | Strict `$XDG_CONFIG_HOME` / `$XDG_STATE_HOME` (`CLI-8`) |
| Runaway subagent spawning & opaque logs | `codex#28058` (141 👍), `r/codex` 400+ subagents | Hard `MaxDepth=1`, `MaxConcurrency=3`, readable audit transcripts (`AGENT-1..4`) |
| Closed-source lock-in & no ACP interoperability | `r/google_antigravity`, `opencode` community | Apache-2.0 Go + `gty acp` (plugs directly into editors and **T3 Code**) |
| Noisy approval prompts without classifier gating | `r/google_antigravity` (`agy-auto` / `Vetted`) | Built-in `POL-3` auto-mode reviewer + `POL-4` recursive destructive unwrapper |

### What Gravity Must Close (The Competitive Gap)
1. **Composer & Skill Ergonomics:** Mid-prompt multi-skill `/` autocomplete (including `SKILL.md` + `plugin:skill`), `@file` fuzzy mentions, `!cmd` direct shell escape, Steer/Queue while streaming, `/btw` non-blocking side questions, persisted history + `Ctrl+R`, `Ctrl+G` `$EDITOR`.
2. **In-CLI & In-TUI Extension / MCP UX:** Interactive `/mcp` modal + full CLI lifecycle (`enable/disable/get/add-json/--env/--header/doctor/OAuth/project-trust`); 4-tab interactive `/plugins` TUI (`Explore`, `Marketplaces`, `Installed`, `Doctor` — matching `agy-plugins`) + cross-harness skill discovery + real `gty migrate --apply`.
3. **Session & Terminal Ergonomics:** Fix `/clear` (currently visual-only!), `/rename` + terminal window title (OSC 0/2), searchable `/resume` picker + `-c`/`-r` CLI flags, completion/approval notifications, always-visible customizable statusline & `/context` breakdown, `/diff`, `-w`/`--worktree` + `.worktreeinclude`, `--add-dir`, portable `/export` & `/copy`, `/theme`, `/memory`, `/init`.
4. **Code Intelligence & Context Hygiene:** Multi-language LSP auto-detect & query tool beyond `gopls` (OpenCode & `codex#8745`, 516 👍), dynamic nested `AGENTS.md` loading (`codex#12115`), configurable auto-compaction (`codex#4106`), smart passing-test output collapsing, compound bash policy precision (`claude-code#28240`).
5. **Headless Automation & Power-User Ecosystem:** Full scripting flags (`--json-schema`, `--input-format stream-json`, `--append-system-prompt`, `--allowed-tools`/`--disallowed-tools`, positional `[prompt]`), `gty completions`, `gty update`, plus v0.3 bets (inline multimodal paste `MM-1`, `/voice`, opt-in detached sessions & `gty agents` Active/Settled dashboard, `/vim`, sandboxed Code Mode).

---

## 2. Existing Shipped Capabilities (`v0.1.0-rc2` Baseline)

All 211 requirements in `docs/prd.md` (tracked in `docs/goals/requirements.tsv`, enforced by `scripts/prd-gate.sh`) are shipped and verified in `v0.1.0-rc2`:

| Subsystem | Package(s) | Shipped Capabilities (`v0.1.0-rc2`) |
|---|---|---|
| **Agent Loop** | `internal/loop`, `internal/runtime` | Single-writer turn loop (`LOOP-1..10`), parallel read dispatch + serial write dispatch, deterministic + fast-model next-speaker check (max 2 nudges), 3-layer loop/stall detector, turn/token/dollar/wall budgets, turn-0 environment snapshot (`LOOP-7`), verification completion gate (`done` vs `done_unverified`), `update_topic` phase markers |
| **System Prompt** | `internal/prompt` | 10-section modular prompt under 3k tokens (`PROMPT-1..7`), byte-stable prefix across turns, versioned hash, golden tests |
| **Model & Auth** | `internal/model`, `internal/account`, `internal/keyring`, `internal/agyauth`, `internal/agydrive`, `internal/usage` | Canonical `generateContent`/`streamGenerateContent` SSE transport across Gemini API key, Gateway, and opt-in `agy` subscription / `MODEL-9` ACP drive; verbatim thought-signature replay; OS keychain storage; multi-account profiles, failover chain, TOS latch, per-account ceilings; honest usage & quota telemetry (`AUTH-1..17`, `MODEL-1..13`) |
| **Tools & Workspace** | `internal/tools`, `internal/workspace`, `internal/redact`, `internal/untrusted` | Core tools (`view_file`, `edit`, `write_to_file`, `grep_search`, `find_by_name`, `list_dir`, `run_command`, `web_fetch`, `update_plan`, `update_topic`, `delegate`, `tool_search`, `mcp_invoke`); 32 KB output cap with artifact spillover; symlink-safe `Workspace.Resolve`; `.gitignore`/`.gravityignore`; unified secret redactor + value-preserving `.env` edits; `<untrusted_context>` framing + ANSI-safe hidden-char provenance |
| **Transactional Edit Engine** | `internal/edit` | Read-before-write & stale-hash guard (`EDIT-1..10`), UTF-8/UTF-16/Latin-1 & LF/CRLF preservation, atomic temp→fsync→rename, 2-rung whitespace/fixer repair, post-edit syntax gate + `gopls` LSP diagnostics hook, pre/post edit history powering `/rewind` |
| **Shell Execution** | `internal/shell` | Stateless subprocess runner, process-group kill on Esc/exit (zero orphans), background jobs (`/jobs`, `/jobs stop <id>`), readiness probes (`SHELL-1..7`) |
| **Sandbox & Policy** | `internal/sandbox`, `internal/policy` | macOS Seatbelt SBPL + Linux `bubblewrap` wrappers (`SBX-1..6`), write-denies on `.git/hooks`, `.git/config`, `.gravity/`, `.mcp.json`, read-denies on `~/.ssh`, `~/.aws`, `~/.config/gcloud`, keychains, loopback HTTP/`CONNECT` allowlist proxy, fail-closed `SANDBOX_UNAVAILABLE`; deny-wins policy merge (repo-narrows-user), 4 permission modes (`ask`, `accept-edits`, `auto`, `plan`), `POL-3` auto-mode reviewer, `POL-4` recursive shell/git destructive unwrapper |
| **Context Management** | `internal/ctx` | Byte-stable immutable prefix (`CTX-1..9`), `GEMINI.md`/`AGENTS.md`/`CLAUDE.md` upward discovery, batched observation masking (10 at a time past 20), 128k structured compaction preserving verbatim requirements & balanced `functionCall`/`functionResponse` pairs, randomized `<pasted_content>` framing |
| **Planning, Subagents & Verify** | `internal/plan`, `internal/agents`, `internal/verify` | Live `update_plan` todo list (`/plan`), in-process goroutine subagents (`explore`, `review`, `worker` in git worktrees; `MaxDepth=1`, `MaxConcurrency=3`), `--review` post-run diff reviewer, `--attempts 1..5` + `--attempts-models` |
| **MCP, Plugins, Hooks & ACP** | `internal/mcp`, `internal/plugins`, `internal/ext`, `internal/acp` | Lazy stdio + HTTP MCP client, idle sweep (10m), `tool_search` deferral above 20 tools; marketplace/plugin JSON store (`gty marketplace`, `gty plugin`, `gty skills list`); sandboxed lifecycle hooks (`pre_tool`, `post_tool`, `user_prompt`, `stop`); `SKILL.md` discovery + Markdown slash commands (`EXT-1..9`); stateful JSON-RPC 2.0 `gty acp` server |
| **Gemini API Media & Research** | `internal/gemapi` | Native Go Gemini Deep Research (`gty research` / `/research`), `analyze`, `image`, `files`, `agent`, and media tools (`tts`, `music`, `video`, `transcribe`) (`GAPI-1..5`) |
| **Sessions & Config** | `internal/session`, `internal/config` | Exclusive `flock` per session dir, atomic JSONL + `meta.json` + `history.json`, torn-tail crash recovery, SQLite FTS search (`gty sessions search`), CLI `fork --at-turn`, single-session resume offer; layered XDG config with named profiles (`CFG-1..6`), secret-in-config refusal |
| **Inline TUI & Theme** | `internal/tui`, `internal/theme` | Inline Bubble Tea TUI (no alt-screen), lazy `goldmark`+`lipgloss` markdown, WCAG-AA Material 3 light/dark palettes, OSC 11 detection, 29 built-in slash commands, interactive pickers (`/help`, `/mode`, `/model`, `/think`, `?`), basic `/plugins` modal, `--screen-reader` mode, launch animation (`TUI-1..19`) |
| **CLI, Errors, Diagnostics & Eval** | `cmd/gty`, `internal/cli`, `internal/errs`, `internal/diag`, `internal/eval` | `gcloud`-style grammar across 26 subcommand groups, `--format=json|yaml|table|value|csv|none`, 9 deterministic exit codes, `stream-json` protocol, AIP-193 error catalogue audited against `docs/errors.md`, rotated redacted diagnostic logs, `gty doctor [--bundle]`, SQLite paired-stats `gty eval` (`CLI-1..8`, `ERR-1..5`, `LOG-1..4`, `EVAL-1..8`) |

---

## 3. New Requirements Specification (`v0.2` – `v0.3`)

Requirement IDs continue strictly above the highest v1.0 ID in `docs/prd.md` so there are zero collisions with `docs/goals/requirements.tsv`. Priority tags: **P0** (v0.2 blocker), **P1** (v0.2 core parity), **P2** (v0.2.x power-user parity), **P3** (v0.3 ecosystem bets).

### 3.1 Critical Bug Fix & Repo Hygiene
- **SESS-7 (P0, must — bug fix):** `/clear` resets the active conversation state (`convo.history`, `convo.marks`, `convo.plan`, `convo.tracker`, `sessionTokens`, `sessionCost`, `contextPct`) and opens a fresh session log rather than only slicing `m.entries[:m.committed]`. Visually confirms scrollback remains intact while the next prompt starts with clean model context.
- **ENG-8 (P0, must):** Add a single canonical verification entrypoint `scripts/gate.sh` running `gofmt -l`, `go vet`, `staticcheck`, `govulncheck`, `go test -race -count=1 ./...`, `scripts/prd-gate.sh`, `scripts/docs-check.sh`, `scripts/perf-check.sh`, and `scripts/tui-shots/run.sh`, invoked identically locally and in CI.
- **ENG-9 (P0, must):** Harden `.gitignore` (`.env`, `.env.*`, `!.env.example`, `.DS_Store`, `coverage.out`), symlink `AGENTS.md → CLAUDE.md` so all coding agents read one source of truth, and clean or archive internal-only scratch artifacts (`docs/design/tui/frames/` 6.82 MiB unused PNGs, private `perch-agy-auth.md` / `agy-binary-findings.md` links).

### 3.2 Input Composer v2 & Multi-Skill Ergonomics
- **TUI-20 (P0, must — Mid-Prompt & Multi-Skill `/` Autocomplete):** Replace whole-input prefix matching in `matchCommandsIn` with a **cursor-aware token recognizer**. Typing `/` at start-of-input OR after whitespace opens a scrollable completion popup matching:
  1. Built-in slash commands (`/rename`, `/diff`, `/mcp`, etc.) — only prioritized at token 0.
  2. Discovered `SKILL.md` skills — indexed by both short name (`/design-craft`) and plugin-namespaced name (`/fledgeling:design-craft`), usable **multiple times inside one prompt** (e.g., `"use /design-craft and /ux-craft to review @internal/tui/app.go"`).
  3. Markdown slash commands (`EXT-8`).
  - Accepting a completion inserts the token at cursor without clobbering surrounding text. At prompt submission, every referenced `/skill` token resolves its `SKILL.md` path/summary into a structured `<invoked_skills>` user-turn block (preserving byte-stable system prefix `CTX-1`).
- **TUI-21 (P0, must — `@file` / `@dir` Fuzzy Mention Autocomplete):** Typing `@` anywhere in the composer triggers a fast, debounced fuzzy file/directory picker over the workspace (honouring `.gitignore`/`.gravityignore` by default, with an opt-in `--include-ignored` toggle or `@@` prefix addressing `codex#2952`). Accepting inserts `@relative/path` and attaches bounded, secret-redacted file context on submit.
- **TUI-22 (P0, must — `!command` Direct Shell Escape):** Starting an input with `!` (e.g., `!git status`) executes the command directly via Gravity's sandboxed `internal/shell` runner without invoking the model or spending tokens, printing the output as a transcript receipt and optionally injecting it into the next turn's context via `!!command`.
- **TUI-23 (P1, must — Persisted Prompt History, `Ctrl+R` & `$EDITOR`):** Persist TUI prompt history (redacted via `internal/redact`, capped at 1,000 entries, `0600`) under `$XDG_STATE_HOME/gravity/prompt_history.jsonl`; bind `Ctrl+R` for incremental reverse search and `Ctrl+G` to open the current draft in `$VISUAL`/`$EDITOR` via `tea.ExecProcess`.
- **TUI-24 (P1, should — Scrollable Popup, Toast Notifications & Mouse Selection):** Completion popups support `↑`/`↓`/`PgUp`/`PgDn`, mouse wheel/click selection (while preserving keyboard-first `TUI-18`), and auto-dismissing non-blocking status toasts (info/success/warn/error, inspired by OpenCode's TUI).

### 3.3 Streaming Control, `/btw`, Notifications & Statusline
- **TUI-25 (P0, must — Steer & Queue Follow-Up Prompts While Streaming):** Remove the `if m.running { return m, nil }` Enter drop. While a turn is running:
  - `Enter` **queues** the prompt into a visible FIFO follow-up queue (editable/cancellable via `Esc` or queue chip) that automatically dispatches when the current turn finishes.
  - `Alt+Enter` (or `/steer <text>`) **steers** the live turn by injecting the user's redirection message cleanly after the current in-flight tool batch completes (never breaking `functionCall`/`functionResponse` pairing `MODEL-2`).
- **TUI-26 (P0, must — `/btw` Non-Blocking Mid-Turn Side Question):** Typing `/btw <question>` while a turn is running (or idle) spawns a lightweight, isolated **read-only side turn** sharing a snapshot of current history plus read-only tools (`view_file`, `grep_search`, `find_by_name`, `list_dir` — zero workspace writes, zero mutation of main `convo.history`), rendering its answer inline in a distinct collapsible side-note block without interrupting the active task (inspired by `agy` `/btw` and `t3code#7311`).
- **TUI-27 (P0, must — Completion & Approval Notifications):** Emit configurable alerts when a long turn (>configurable threshold, default 15s) finishes or blocks on an approval prompt:
  - Terminal BEL (`\a`) / OSC 9 / OSC 777 notification (when terminal supports it) + optional macOS `osascript`/Notification Center or Linux `notify-send` + optional sound (`notifications.mode=auto|bell|desktop|off`, `notifications.sound=true|false`, `notifications.min_seconds=15`).
  - Automatically suppress desktop popups when the terminal window reports focus via DECSET 1004 focus events (addressing `t3code#17335` and `codex#3962`).
- **TUI-28 (P0, must — Always-Visible Context/Cost Bar & Customizable Statusline):** Keep model, mode, git branch, active session title, working-view context %, session tokens, and session USD cost permanently visible on the composer chrome (even when idle, fixing `t3code#9352`), plus support a configurable `ui.statusline_command` (bounded 200 ms timeout, sandboxed/read-only, JSON state on stdin, sanitized ANSI output, matching Claude Code's `statusLine`).
- **TUI-29 (P1, must — Essential Missing Built-In Slash Commands):** Add `/rename [title]`, `/diff`, `/context` (visual token breakdown across system prompt, tool schemas, MCP tools, skills, instruction files, and conversation turns), `/export [path]`, `/copy` (copies last assistant markdown reply via OSC 52 / OS clipboard), `/theme [auto|light|dark]`, `/doctor`, `/status`, `/permissions`, `/hooks`, `/memory`, and `/init`.

### 3.4 MCP Management v2 & Opt-In Project Trust
- **MCP-1 (P1, must — Extended `ServerConfig` & Secret-Safe Auth):** Extend `internal/mcp.ServerConfig` with `Disabled bool`, `Headers map[string]string` (values MUST be `${ENV_VAR}` or `keyring:<entry>` references — literal tokens rejected per `SEC-1`/`CFG-5`), `OAuth *OAuthConfig`, and `Scope string` (`user|project|plugin`).
- **MCP-2 (P1, must — Full CLI Lifecycle Parity):** Expand `gty mcp` to support:
  - `gty mcp list` (shows scope, transport, enabled/disabled, and live/idle/pending-approval status)
  - `gty mcp status [name]` & `gty mcp doctor` (actually probes enabled servers with bounded timeout, reports connection health, latency, and discovered tool count — fixing the current alias to `list`)
  - `gty mcp get <name>` (full config, auth status, tool inventory, estimated schema token cost)
  - `gty mcp add <name> (--http <url> | --stdio <cmd> [args...]) [--env K=V]... [--header K=V]... [--scope user|project]`
  - `gty mcp add-json <name> (<json> | -)`
  - `gty mcp enable <name>` / `gty mcp disable <name>`
  - `gty mcp import [claude-desktop|claude-code|agy|codex] [--apply]` (dry-run by default; deduplicates against existing servers/router)
  - `gty mcp login <name>` / `gty mcp logout <name>` (OAuth 2.1 PKCE + dynamic client registration for remote HTTP/SSE MCP servers, tokens stored exclusively in OS keychain)
  - `gty mcp reset-project-choices`
- **MCP-3 (P1, must — Opt-In Project `.mcp.json` Approval Workflow):** Instead of silently ignoring checked-out `.gravity/mcp.json` or `.mcp.json`, surface discovered project servers as `⏸ pending approval` (never auto-connected, preserving fail-closed `POL-1`). Users explicitly approve or reject per `(canonical_repo_root, server_name, config_sha256)` hash stored under `$XDG_STATE_HOME/gravity/mcp-trust.json`; any change to the repo's server command/args/URL invalidates approval and re-prompts.
- **MCP-4 (P1, must — Interactive `/mcp` TUI Modal):** Upgrade `/mcp` from a static text dump to an interactive Bubble Tea modal showing all configured/plugin/project servers with live status badges (`● connected`, `○ idle`, `⏸ pending`, `⊘ disabled`, `✗ error`), tool count & token cost, and keyboard actions: `Enter` inspect tools/schemas, `Space` enable/disable, `r` reconnect/probe, `a` approve/reject project server, `l` trigger OAuth login, `d` run doctor.

### 3.5 Plugin, Marketplace & Skill Ecosystem v2
- **EXT-10 (P1, must — Interactive 4-Tab `/plugins` TUI Modal):** Upgrade `internal/tui/extensions.go` to match `agy-plugins`:
  - Four tabs (`1` Explore Catalog, `2` Marketplaces, `3` Installed, `4` Doctor) with `/` instant keyword search across all registered marketplaces.
  - Per-item actions: `Space`/`i` install or uninstall, `e` enable/disable without uninstalling, `Enter` inspect details (version, source commit, contributed skills/commands/MCPs/hooks, projected token cost, and `CHANGELOG.md` / recent git log), `u` update highlighted or all, `a` toggle auto-update, `f` auto-repair broken links/manifests in Doctor tab.
- **EXT-11 (P1, must — Full CLI Plugin, Marketplace & Skills Parity):**
  - `gty plugin list|search|install|uninstall|enable|disable|update|details|validate|changelog|doctor [--fix]`
  - `gty marketplace add|list|remove|update|changelog|auto-update`
  - `gty skills list|search|info|install|enable|disable`
- **EXT-12 (P1, should — Sparse Partial Fetch & Instant Sync):** Use git partial clone / sparse checkout (`--filter=blob:none --sparse`) when installing a single plugin from a multi-plugin marketplace repo, cutting disk usage & clone time while recording exact installed commit SHA for update/changelog diffs.
- **EXT-13 (P1, must — Cross-Harness Skill Discovery & Real `gty migrate --apply`):**
  - Extend `ext.SkillDirs` precedence (user-trusted first, workspace last, configurable via `skills.extra_dirs` and `skills.discover_other_harnesses=true|false`):
    1. `~/.config/gravity/skills`
    2. `~/.agents/skills`
    3. `~/.claude/skills` and `~/.gemini/skills` (when `skills.discover_other_harnesses=true`)
    4. `<repo>/.agents/skills`
    5. Installed enabled plugins' skill dirs
  - Upgrade `gty migrate <agy|claude|codex> [--scope repo|user] [--apply]` so dry-run prints an exact diff plan and `--apply` actually migrates instruction files, skills, and deduplicated MCP servers (with automatic timestamped `.bak` backups and zero secret copying, matching `ori harness migrate`).

### 3.6 Session Lifecycle, `/rename`, Picker & Portability
- **SESS-8 (P0, must — `/rename` & Terminal Window Title):**
  - Persist `title` (user-set or auto-generated from first prompt), `git_branch`, `archived`, `settled`, and `snoozed_until` in session `meta.json` (forward-migrated via `SESS-6` schema bump).
  - `/rename <title>` updates `meta.json` atomically and emits `tea.SetWindowTitle("gty — " + title)` (OSC 0/2, sanitized against control chars, toggleable via `ui.set_window_title=true|false`). Automatically set default window title `"gty — <repo>"` at launch and restore/clear cleanly on exit.
- **SESS-9 (P1, must — Interactive `/resume` Picker & `-c`/`-r` CLI Flags):**
  - In TUI, `/resume` (with no arg) opens a searchable interactive picker listing recent sessions (current workspace first, toggle `a` for all workspaces) showing title, relative timestamp, turn count, git branch, and outcome. `/resume <id-or-title>` resumes directly.
  - Top-level CLI flags: `-c` / `--continue` (continue most recent session with history in `cwd`), `-r` / `--resume [id-or-title]` (resume named session, or open picker if omitted in TTY). Wire `gty sessions resume <id>` to launch directly into that session instead of printing a hint.
- **SESS-10 (P1, must — Session Management, Turn Forking & Portable Export/Import):**
  - CLI: `gty sessions delete <id>`, `gty sessions archive|unarchive <id>`, `gty sessions export <id> [--format md|zip] [-o path]`, `gty sessions import <archive.zip>` (redacted on export, validated against path traversal on import).
  - TUI: `/fork [turn] [name]` lets users branch from *any* earlier turn (interactive turn picker when invoked as `/fork --pick`, matching `t3code#1404`), and `/export [path]` exports the active session to Markdown or `.zip`.

### 3.7 Multi-Language LSP & Code Intelligence
- **EDIT-11 (P1, must — Multi-Language LSP Auto-Detection & Configuration):** Expand `lspServers()` beyond `gopls` to auto-detect installed language servers on `PATH` for major stacks (`gopls`, `typescript-language-server`, `pyright-langserver`/`basedpyright-langserver`, `rust-analyzer`, `clangd`, `zls`, `jdtls`), plus user overrides in `settings.yaml` (`lsp.servers.<lang>`). Every LSP subprocess MUST run inside the active OS sandbox (`SBX-6`) with lazy startup and idle reaping (zero idle RAM impact, preserving `PERF-3`).
- **EDIT-12 (P2, should — Read-Only `lsp_query` Symbol Tool):** Expose a compact, opt-in/auto-enabled read-only tool `lsp_query(action: definition|references|hover|diagnostics|symbols, path, line, col)` backed by the same lazy sandboxed LSP manager (inspired by OpenCode & `codex#8745`, 516 👍), giving the model compiler-accurate navigation without grepping hundreds of false positives.

### 3.8 Context Hygiene, Nested Instructions & Policy Precision
- **CTX-10 (P1, must — Dynamic Nested `AGENTS.md` / `CLAUDE.md` / `GEMINI.md` Loading):** When the agent reads or edits files inside subdirectories of a monorepo, automatically discover any unseen nested `GEMINI.md` / `AGENTS.md` / `CLAUDE.md` between the workspace root and the target file's directory, deduplicate per session, and inject once as a user-turn `<directory_instructions path="...">` note (never mutating the immutable system prefix `CTX-1`, directly addressing `codex#12115`).
- **CTX-11 (P2, must — Configurable Auto-Compaction & `/context` Inspector):** Expose `context.auto_compact=true|false`, `context.compact_threshold_pct` (default `80`), and `context.working_view_tokens` (addressing `codex#4106` 129 👍 and `t3code#17170`). Power `/context` with an exact token breakdown by bucket (system prompt, core tools, MCP schemas, skills, instruction files, history, cached ratio).
- **CTX-12 (P2, should — Smart Passing-Test Output Collapsing):** When `run_command` runs recognized test runners (`go test`, `pytest`, `jest`, `vitest`, `cargo test`, `pnpm test`) and exits `0`, optionally collapse verbose passing-case lines into a compact summary (`✓ 412 passed in 4.2s — full log: <artifact>`) while always preserving failures, warnings, and stderr verbatim (inspired by `r/codex` context-hygiene workflows).
- **POL-7 (P1, must — Compound Shell Statement Precision):** Audit and refine `internal/policy` using `mvdan.cc/sh/v3` AST parsing (already in `go.mod`!) so compound statements like `cd subdir && git status` evaluate each sub-command's effective working directory and command independently without falsely prompting on benign `cd` prefixes (`claude-code#28240`), while still unwrapping `sh -c`, `eval`, command substitutions `$(...)`, and destructive pipelines (`POL-4`).

### 3.9 Git Worktrees, `/diff` & Multi-Directory Workspaces
- **GIT-5 (P2, must — Session Git Worktrees & `.worktreeinclude`):**
  - Top-level flags `-w` / `--worktree [name]` and `--worktree-ref <ref>` launch a session inside a dedicated git worktree (under `.gravity/worktrees/<name>` or `$XDG_STATE_HOME/gravity/worktrees/`), copying gitignored local config files matched by `.worktreeinclude` (e.g. `.env.local`, `.npmrc`, respecting `t3code#6905` and redaction rules).
  - Subcommand `gty worktree list|remove|prune` manages worktrees cleanly, with optional prompt on exit to keep, diff, commit, or remove a clean worktree.
- **GIT-6 (P2, must — Interactive `/diff` TUI Viewer & Commit/PR Helper):** `/diff` opens a scrollable syntax-colored unified diff view of uncommitted workspace changes (per-file toggle, hunk navigation, line stats, plus optional `c` to ask the model to draft a commit/PR summary — never auto-committing without explicit user confirmation per `GIT-1`).
- **WS-7 (P2, must — Repeatable `--add-dir <path>` Multi-Directory Workspaces):** Allow `--add-dir <dir>` (repeatable) and `/add-dir <dir>` to grant explicit read/write access to companion directories outside `cwd`. Extend `Workspace.Resolve` AND both macOS Seatbelt / Linux `bubblewrap` profiles to include added dirs while preserving all credential read-denies (`~/.ssh`, `~/.aws`, keychains, etc.) and workspace-escape checks.

### 3.10 Memory, `/init`, Model Routing & Provider Ergonomics
- **MEM-1 (P2, must — Cross-Session & Cross-Project Memory):** Persist structured markdown memory files at two scopes:
  - Global/cross-project (`~/.config/gravity/memory/`, inspired by Grok Build's cross-project memory)
  - Project-scoped (`$XDG_STATE_HOME/gravity/memory/<repo-hash>/`)
  - Expose `/memory` (list, view, edit, forget, toggle auto-memory) and explicit `save_memory` / `recall_memory` tools (redacted via `internal/redact`; injected in user turn 0 to keep prefix cache-stable).
- **MEM-2 (P2, should — `/init` Project Instruction Bootstrap):** `/init` inspects the repository (build files, test commands, layout, conventions) and drafts a concise, grounded `AGENTS.md` (or `GEMINI.md`) for user review before writing.
- **MODEL-14 (P2, must — Dynamic Catalog, Slug Auto-Correction & Routing Toggles):**
  - Support live model discovery from the active backend/gateway with graceful fallback to the static registry, plus near-miss `--model` slug suggestions/auto-correction (inspired by OpenRouter `Ori`).
  - Add `/fast` (toggle fast/low-latency tier or reduced thinking effort) and `/zdr` (enforce Zero Data Retention providers/endpoints only when using gateway/API backends; fail closed if backend cannot guarantee ZDR).
  - Add optional **rate-limit auto-resume** (`auth.auto_resume_on_reset=true|false`) when single-account quota resets, complementing existing multi-account failover (`codex#21073`).
  - Support **OpenAI-compatible / OpenRouter gateway endpoints** under `--backend=gateway` so users can pair Gemini primary turns with cross-family review/fallback models (inspired by OpenCode & T3 Code mid-thread model handoff).

### 3.11 Headless Automation, CLI Parity & Distribution
- **CLI-9 (P1, must — Ergonomic Invocation & Scripting Flags):**
  - Accept a positional `[prompt]` argument (`gty "explain internal/loop"` starts interactive TUI pre-seeded with the prompt, or `-i`/`--prompt-interactive`; `gty -p "..."` stays headless).
  - Add `--append-system-prompt <text>` and `--system-prompt-file <path>` (version-hashed into run metadata).
  - Add `--json-schema <schema-or-file>` for constrained structured JSON final output in headless mode (`-p --output-format=json`).
  - Add `--input-format stream-json` for multi-turn piped JSONL stdin in headless automation.
  - Add direct CLI override flags: `--allowed-tools`, `--disallowed-tools`, `--max-turns`, `--max-budget-usd`, `--add-dir`, `-c`/`--continue`, `-r`/`--resume`, `-w`/`--worktree`, `--theme`.
- **CLI-10 (P2, must — Shell Completions & Self-Updater):**
  - `gty completions bash|zsh|fish` generating dynamic completions for subcommands, flags, models, profiles, and session IDs.
  - `gty update [--check|--version <tag>]` fetching verified GitHub Releases with SHA-256 checksum & signature validation (and deferring to Homebrew when installed via `brew`).

### 3.12 v0.3 Ecosystem Bets (Multimodal, Voice, Dashboard, Vim, Code Mode)
- **MM-1 (P3, should — Inline Multimodal Image & PDF Paste):** Detect pasted image data (`os/clipboard` / terminal drag-and-drop file paths for PNG/JPEG/WebP/PDF) in the TUI composer, display compact `[image #1 1280×720]` / `[pdf #1 14p]` chips, and send inline multimodal parts directly in `generateContent` (and through `internal/redact` path validation).
- **TUI-30 (P3, may — Opt-In Voice Dictation `/voice` / `F5`):** Local or Gemini-API push-to-talk audio transcription straight into the composer (`agy` `/voice`, `codex#3000`). Zero background microphone access when inactive.
- **TUI-31 (P3, should — Opt-In Detached Sessions & `gty agents` Dashboard):**
  - Opt-in `--bg` / `gty attach <id|title>` / `gty logs <id>` / `gty stop <id>` / `gty queue <id> "<msg>"` (spawns a session supervisor *only* when `--bg` is explicitly requested — **never** an auto-started background daemon, avoiding `codex#48195`).
  - `gty agents` (and `←` inside TUI when idle) opens a T3-Code/Codex-inspired **Active vs Settled** inbox dashboard with Snooze, `Ctrl+K` unified command/session/branch palette, and live nested subagent thread inspection (`t3code#538`, `codex#28058`).
- **TUI-32 (P3, may — `/vim` Mode & Predictive Next-Prompt Ghost Text):** Optional Vim modal editing (`NORMAL`/`INSERT`/`VISUAL`) in the composer (`ui.key_mode=default|vim`), plus opt-in `Tab`-to-accept next-prompt ghost text suggestions (`ui.prompt_suggestions=false` by default to prevent surprise token spend).
- **EXT-14 (P3, may — Sandboxed Code Mode & `/schedule` Loops):**
  - Optional **Code Mode** (inspired by OpenCode): lets the model execute short sandboxed batch tool scripts inside a single turn to aggregate multi-file inspections with fewer round trips.
  - `/schedule` recurring prompt runner scoped to the active session/worktree with explicit max-iterations and spend cap.

---

## 4. Non-Goals & Hard Boundaries

1. **No forced Electron/Web GUI or IDE replacement:** Gravity stays a native, ultra-light terminal binary. Users wanting a multi-surface desktop/mobile GUI can connect **T3 Code** (or any ACP editor) to `gty acp`.
2. **No always-on background daemon at idle:** `gty` MUST remain 1 OS process at idle (`PERF-3`). Detached `--bg` sessions run strictly per-invocation on explicit opt-in.
3. **No unapproved execution of repo-supplied code:** Project `.mcp.json`, repo hooks, and repo LSP binaries NEVER run without explicit user approval keyed to content hash.
4. **No silent fallbacks, mocks, or fail-open gates:** Every security gate (`SBX-5`, `SBX-6`, `POL-1..7`, `WS-5..6`, `SEC-1..2`) fails closed.
5. **No prompt-cache breakage:** Dynamic data (invoked skills, nested `AGENTS.md`, memory, `@file` attachments, `/btw` notes, date/branch) ALWAYS goes into user-turn content — NEVER into the immutable system instruction or frozen core tool declarations (`CTX-1`, `PROMPT-3`).

---

## 5. Chosen Engineering Best Practices & Guardrails

Synthesized from Gravity's v1.0 conventions (`ENG-1..7`), Google Go Style Guide, and `/create-swe-project` production standards:

1. **Production Code Only (Zero Stubs / Mocks in Prod):** No fake API responses, no `// TODO: implement` stubs, no feature flags hiding half-built code, no silent `catch`/error swallowing. Test fakes live exclusively in `*_test.go` or `internal/*/testdata` / `modeltest`.
2. **Fail-Closed Security Everywhere:**
   - Every external boundary (CLI args, repo files, MCP payloads, hook stdout, LSP output, `.zip` imports, terminal escape sequences) is untrusted and validated/sanitized.
   - All subprocesses (`run_command`, stdio MCP, hooks, LSP servers, `statusline_command`, `!cmd`) run through `internal/sandbox` (Seatbelt / `bubblewrap`) with stripped Gravity API keys and process-group cleanup.
   - All secrets live in OS keyring or env references (`SEC-1`, `CFG-5`) and pass through the single unified `internal/redact` pipeline across TUI, session JSONL, diagnostic logs, prompt history, memory, and export archives.
3. **Single Source of Truth Contracts:**
   - Config keys: defined once in `internal/config/schema` (unknown keys fail loudly; repo layer can only tighten security/budget settings).
   - Errors: every structured error uses AIP-193 `(code, message, ErrorInfo{reason, domain:"gravity", metadata})` audited bidirectionally between `internal/errs/catalogue.go` and `docs/errors.md`.
   - Copy: sentence case, second person, present tense, zero emoji in Gravity prose, audited in `internal/tui/strings` (`COPY-1..4`).
   - Agent instructions: `AGENTS.md` symlinked to `CLAUDE.md` — never duplicated.
4. **Go Engineering Discipline:**
   - Minimal dependency footprint (`go.mod` currently has only 7 direct dependencies — do not add heavy CGO/SQLite/framework dependencies without an ADR in `docs/design/decisions/`).
   - `context.Context` first on every blocking function; errors wrapped with `%w`; zero data races (`go test -race ./...`); bounded goroutine lifecycles with explicit shutdown/waitgroups.
   - Table-driven unit tests + adversarial security tests + `teatest`/golden TUI snapshot tests + recorded-fake integration tests. No test touches live network APIs.
5. **Measured Performance & Prompt Discipline:**
   - Every PR touching runtime, TUI, MCP, or LSP MUST stay within `PERF-1..9` (`scripts/perf-check.sh`).
   - Any prompt wording change requires a paired eval before merging (`PROMPT-6`, `EVAL-2`).

---

## 6. Target Code Architecture & Package Map

### 6.1 System Architecture & Process Model

```mermaid
flowchart TB
    subgraph Surfaces["User & Automation Surfaces (Same Core Runtime)"]
        TUI["Inline Bubble Tea TUI<br/>Composer v2 (/, @, !, Steer/Queue, /btw)<br/>Modals (/mcp, /plugins, /resume, /diff, /agents)"]
        CLI["Headless CLI (-p, stream-json in/out,<br/>--json-schema, completions, update)"]
        ACP["ACP Server (gty acp)<br/>Editors & T3 Code Control Plane"]
    end

    subgraph Hub["Phase 0 Contracts & Wiring (cmd/gty)"]
        WIRE["SessionManager · MCPManager · ExtensionManager<br/>CompletionProvider · TurnController · Notifier"]
    end

    subgraph Core["Single-Process Go Runtime (1 OS Process at Idle)"]
        LOOP["Agent Loop + Steer/Queue + /btw Side-Turn"]
        CTX["Context Engine<br/>Immutable Prefix + Nested AGENTS.md + Memory + Masking/Compact"]
        EDIT["Transactional Edit Engine<br/>Syntax Gate + Multi-Lang Sandboxed LSP + /rewind"]
        POL["Policy Engine (mvdan/sh AST) + POL-3 Reviewer"]
        EXT["Extensions: Skills Index, Cross-Harness Discovery,<br/>4-Tab Plugin Catalog, Sparse Git, Hooks"]
        MCP["MCP Client v2: Lazy Stdio, HTTP, OAuth PKCE,<br/>Project Trust Store, Health/Doctor, tool_search"]
        SESS["Durable Session Store (flock JSONL + FTS)<br/>Titles, Worktrees, Fork-at-Turn, Zip/MD Export"]
    end

    subgraph Boundary["Fail-Closed Kernel & Privacy Boundary"]
        SBX["OS Sandbox (Seatbelt / bwrap) + Loopback Proxy"]
        RED["Unified Secret Redactor + Untrusted Framing"]
    end

    TUI --> WIRE
    CLI --> WIRE
    ACP --> WIRE
    WIRE --> LOOP & EXT & MCP & SESS
    LOOP --> CTX & EDIT & POL & MCP
    EDIT & MCP & EXT & LOOP --> SBX
    SBX --> RED
```

### 6.2 Complete Package Map (Existing + New)

```text
cmd/gty/
  main.go                   Entry point, global flags (slimmed via cli_flags.go)
  cli_flags.go        [NEW] Top-level flag parsing (-c, -r, -w, --add-dir, --json-schema, etc.)
  dispatch.go               Subcommand router (all 28 groups)
  mcp_cmd.go          [MOD] Full `gty mcp` CLI (list/status/doctor/get/add/add-json/enable/disable/import/login/logout/reset)
  plugin_cmd.go       [MOD] Full `gty plugin|marketplace|skills` CLI (+ doctor, details, search, changelog, enable/disable)
  sessions_cmd.go     [NEW] Extracted `gty sessions` CLI (list/describe/resume/fork/search/delete/archive/export/import)
  worktree_cmd.go     [NEW] `gty worktree list|remove|prune`
  completions.go      [NEW] `gty completions bash|zsh|fish`
  update.go           [NEW] `gty update` verified self-updater
  envsnapshot.go      [MOD] Turn-0 snapshot + multi-language LSP auto-detection
  ext_manager.go      [MOD] Wiring for 4-tab ExtensionManager v2
  mcp_manager.go      [NEW] Wiring for interactive MCPManager modal
  tuirunner.go        [MOD] Steer/Queue, /btw side runner, live notifications, session title hooks

internal/tui/
  contracts.go        [NEW] Phase 0 interfaces (SessionManager, MCPManager, ExtensionManager, CompletionProvider, TurnController, Notifier)
  app.go              [MOD] Root Bubble Tea model delegating to composer, modals, statusline, and turn controller
  commands.go         [MOD] Built-in slash command registry + `/clear` history reset + `/rename`, `/diff`, `/context`, `/export`, `/copy`, `/theme`, `/doctor`, `/memory`, `/init`
  composer.go         [NEW] Cursor-aware composer: multi-skill `/`, `@file`, `!cmd`, persisted history + `Ctrl+R`, `Ctrl+G` `$EDITOR`
  complete.go         [NEW] Fuzzy completion engine + scrollable/mouse popup + toast renderer
  mcp_panel.go        [NEW] Interactive `/mcp` management modal
  extensions.go       [MOD] 4-tab `/plugins` modal (Explore, Marketplaces, Installed, Doctor)
  resume_picker.go    [NEW] Searchable `/resume` & `/fork --pick` interactive session/turn pickers
  diff_view.go        [NEW] Interactive `/diff` viewer modal
  statusline.go       [NEW] Persistent composer chrome + customizable `ui.statusline_command` runner
  notify.go           [NEW] BEL / OSC 9 / OSC 777 / macOS / Linux notifications with DECSET 1004 focus tracking
  vim.go              [NEW, v0.3] Modal Vim input layer
  suggest.go          [NEW, v0.3] Opt-in predictive next-prompt ghost text
  paste_media.go      [NEW, v0.3] Inline image/PDF clipboard & drag-drop chips
  agents_dash.go      [NEW, v0.3] Active/Settled multi-session & nested subagent dashboard

internal/runtime/
  steer.go            [NEW] Mid-turn steering & FIFO follow-up queue controller (preserves balanced tool-call history)
  btw.go              [NEW] Isolated read-only `/btw` side-turn executor
  structured.go       [NEW] `--json-schema` response validation & structured output mode
  stream_in.go        [NEW] `--input-format stream-json` multi-turn headless stdin reader

internal/mcp/
  config.go           [MOD] `Disabled`, `Headers`, `OAuth`, `Scope` fields + secret-ref validation
  health.go           [NEW] Bounded live server probing, latency, tool counts & doctor checks
  oauth.go            [NEW] OAuth 2.1 PKCE + dynamic client registration + OS keyring token store
  project_trust.go    [NEW] Content-hashed `.mcp.json` / `.gravity/mcp.json` approval registry
  import.go           [NEW] Dry-run / `--apply` importer from Claude Desktop, Claude Code, agy, Codex

internal/plugins/
  store.go            [MOD] `Enabled` toggle, installed commit SHA tracking, marketplace removal
  catalog.go          [NEW] Cross-marketplace search, component inventory, token-cost estimation, changelog reader
  sparse.go           [NEW] Partial/sparse git clone (`--filter=blob:none --sparse`)
  doctor.go           [NEW] Broken manifest/link/dependency checker with `--fix`

internal/ext/
  skills.go           [MOD] Multi-dir discovery (cross-harness opt-in), plugin:skill namespace index, prompt token resolver
  migrate_apply.go    [NEW] Real `gty migrate <agy|claude|codex> --apply` with timestamped backups

internal/session/
  session.go          [MOD] Schema v2 metadata (`title`, `branch`, `archived`, `settled`, `snoozed_until`)
  export.go           [NEW] Redacted Markdown & `.zip` portable export/import (zip-slip hardened)
  query.go            [NEW] Fast list/filter/sort by cwd, recency, title, and FTS query for `/resume` & `-r`

internal/edit/
  lsp.go              [MOD] Multi-language sandboxed LSP pool with idle reaper
  lsp_registry.go     [NEW] Auto-detection & config mapping (`gopls`, `tsserver`, `pyright`, `rust-analyzer`, `clangd`)
  lsp_symbols.go      [NEW] Read-only `lsp_query` symbol/definition/references/hover tool

internal/ctx/
  nested.go           [NEW] Dynamic per-directory `AGENTS.md`/`CLAUDE.md`/`GEMINI.md` tracker & user-turn injector
  compact.go          [MOD] Configurable auto-compact threshold & opt-out + bucketed token accounting for `/context`
  test_filter.go      [NEW] Smart passing-test log collapsing (preserves failures & artifact pointer)

internal/policy/
  compound.go         [NEW] `mvdan.cc/sh/v3` AST compound statement evaluator (`cd dir && cmd`, subshells, pipes)

internal/git/
  worktree.go         [NEW] Session worktree lifecycle (`-w`, `--worktree-ref`, `.worktreeinclude`, `prune`)

internal/workspace/
  multidir.go         [NEW] Multi-root workspace resolution (`--add-dir`) wired into Seatbelt/bwrap mounts

internal/memory/      [NEW] Global + project markdown memory store, `/memory` operations, redacted recall/save
internal/voice/       [NEW, v0.3] Opt-in `/voice` push-to-talk capture + transcription
internal/codemode/    [NEW, v0.3] Sandboxed batch tool-script runner
internal/schedule/    [NEW, v0.3] Bounded recurring session prompt scheduler
```

### 6.3 Phase 0 Shared Contracts & Interfaces

Landing these narrow interfaces in `internal/tui/contracts.go` during Wave 0 decouples every Wave 1–3 agent from `cmd/gty` and `internal/tui/app.go`:

```go
// internal/tui/contracts.go — frozen in Wave 0 so parallel agents implement independently.
package tui

import "context"

// SessionManager backs /rename, /clear, /resume picker, /fork, /export.
type SessionManager interface {
	CurrentID() string
	Title() string
	Rename(title string) error
	Clear() error // resets history, marks, plan, tracker, and opens new session
	List(cwdOnly bool, query string) ([]SessionSummary, error)
	Resume(idOrTitle string) (string, error)
	Fork(atTurn int, name string) (string, error)
	Export(format, destPath string) (string, error)
	ContextBreakdown() ContextStats
}

// CompletionProvider supplies cursor-local completions for `/` and `@`.
type CompletionProvider interface {
	CompleteSlash(prefix string, atStart bool) []CompletionItem // commands + skills + plugin:skill
	CompleteFile(prefix string, includeIgnored bool) []CompletionItem
	ResolveInvokedSkills(prompt string) ([]InvokedSkill, error)
}

// TurnController extends single-turn Runner with steer, queue, and /btw.
type TurnController interface {
	Start(ctx context.Context, prompt string) <-chan SessionEvent
	Steer(msg string) error // injects after current tool batch without breaking pairing
	RunSideQuery(ctx context.Context, question string) <-chan SessionEvent // read-only /btw
}

// MCPManager backs the interactive /mcp TUI modal.
type MCPManager interface {
	Snapshot(ctx context.Context, probe bool) []MCPServerStatus
	SetEnabled(name string, enabled bool) error
	Reconnect(ctx context.Context, name string) error
	ApproveProjectServer(name string, approve bool) error
	Login(ctx context.Context, name string) (string, error)
	Doctor(ctx context.Context) []DoctorCheck
}

// ExtensionManager v2 backs the 4-tab /plugins modal (Explore, Marketplaces, Installed, Doctor).
type ExtensionManager interface {
	Snapshot() ExtensionSnapshot
	SearchCatalog(query string) []CatalogEntry
	Install(ctx context.Context, ref string) (string, error)
	Uninstall(name string) error
	SetEnabled(name string, enabled bool) error
	Details(name string) (PluginDetails, error)
	UpdateAll(ctx context.Context) (string, error)
	ToggleAutoUpdate() (bool, error)
	Doctor(fix bool) ([]DoctorCheck, error)
}

// Notifier emits terminal/desktop completion & approval alerts.
type Notifier interface {
	Notify(kind NotifyKind, title, body string)
	SetFocused(focused bool)
}
```

### 6.4 Storage, XDG Layout & Schema Versioning

All user data respects XDG (`CLI-8`) with strict file permissions (`0700` dirs, `0600` files):

```text
$XDG_CONFIG_HOME/gravity/                  # User config (never contains raw secrets)
  configurations/<name>.yaml               # Active profile settings
  policy.yaml                              # User deny-wins policy
  mcp.json                                 # User MCP servers (env/keyring refs only)
  plugins.json                             # Marketplaces + installed/enabled plugins + SHAs
  keybindings.yaml                         # Custom key bindings
  skills/                                  # User-trusted SKILL.md skills
  commands/                                # User Markdown slash commands
  memory/                                  # Cross-project persistent memory (MEM-1)

$XDG_STATE_HOME/gravity/                   # Local machine state & crash-durable logs
  sessions/<id>/                           # flock-locked session dir (schema v2)
    meta.json                              # id, schema_version, title, branch, settled, snoozed_until
    events.jsonl                           # Append-only event log (torn-tail repaired)
    history.json                           # Redacted generateContent history
    artifacts/                             # >32 KB tool outputs + collapsed test logs
  sessions/fts.db                          # Rebuildable SQLite FTS index
  mcp-trust.json                           # Approved/rejected repo MCP content hashes (MCP-3)
  prompt_history.jsonl                     # Redacted TUI input history (TUI-23)
  memory/<repo-hash>/                      # Per-repo memory (MEM-1)
  worktrees/                               # Managed session worktrees (GIT-5)
  log/                                     # Rotated redacted diagnostic JSONL logs
  plugins-cache/                           # Sparse-cloned git marketplaces
```

### 6.5 Performance & Resource Budgets

All existing budgets (`PERF-1..9`) remain **hard CI gates** — none of the new v0.2/v0.3 features may relax them:

| ID | Metric | Budget | Architectural Guardrail |
|---|---|---|---|
| `PERF-1` | `gty --version` | ≤ 15 ms median, ≤ 15 MiB peak RSS | No eager LSP, MCP, git, or catalog I/O in `init()` |
| `PERF-2` | First interactive TUI frame | ≤ 100 ms (5-run median) | Lazy skill/file index warm-up in background goroutine after first paint |
| `PERF-3` | Idle TUI (no MCP/LSP used yet) | **1 OS process**, ≤ 40 MiB RSS | Zero auto-started daemon; lazy stdio MCP & lazy LSP with idle reaping |
| `PERF-4` | Active 100-turn session | ≤ 150 MiB RSS | Batched observation masking + artifact spillover + capped history cache |
| `PERF-5` | Each additional subagent | ≤ 10 MiB RSS, 0 extra OS processes | In-process goroutines only |
| `PERF-6` | Keystroke-to-screen while streaming | ≤ 50 ms p95 | Debounced fuzzy `@file` matching + O(1) incremental diff/composer rendering |
| `PERF-7` | Release binary size (`darwin/arm64`) | ≤ 60 MiB (current ~10 MiB) | Keep zero-CGO pure Go deps |
| `PERF-10` [NEW] | `/` & `@` autocomplete latency | ≤ 20 ms p95 (10k-file repo, 200 skills) | Pre-indexed trie/subsequence matcher refreshed asynchronously |

---

## 7. Coding Guidelines, Testing & Quality Gates

Every workstream PR (human or agent) MUST satisfy all 7 checks before merge:

1. **Single Gate Pass:** `./scripts/gate.sh` exits `0` (`gofmt`, `go vet`, `staticcheck`, `govulncheck`, `go test -race -count=1 ./...`, `prd-gate.sh`, `docs-check.sh`, `perf-check.sh`, `tui-shots`).
2. **Adversarial Security Tests:** Any workstream touching filesystem, shell, MCP, plugins, zip import, or terminal output MUST include negative security tests:
   - Symlink & `..` traversal rejection (`WS-5`, zip-slip on `sessions import`, `.worktreeinclude` escape).
   - Secret redaction verification (prompt history, memory, exports, MCP headers, statusline).
   - Sandbox refusal when unavailable (`SBX-5`, `SBX-6` on new LSP servers and `!cmd`).
   - Terminal escape injection neutralization (`\x1b]0;`, `\x1b]52;`, `\x07` in session titles, plugin names, MCP tool names, statusline output).
3. **Contract & Golden Tests:**
   - Every new TUI modal/component (`/mcp`, 4-tab `/plugins`, `/resume`, `/diff`, composer popups) ships deterministic `teatest` / width-80×24 & 160×40 rendering tests in both light and dark WCAG-AA themes + `NO_COLOR`.
   - Every new error reason is added to `internal/errs/catalogue.go` AND `docs/errors.md` (bidirectional CI audit).
   - Every new config key is documented in `docs/config.md` and verified for repo-layer narrowing (`CFG-3`).
4. **Protocol Backwards Compatibility:** Session schema v2 (`SESS-8`) MUST transparently read and migrate v1 session directories, and refuse v3+ with `SCHEMA_TOO_NEW` (`SESS-6`).

---

## 8. Order of Work & Multi-Agent Parallel Execution Plan

To maximize throughput with **zero merge conflicts**, work is structured into **4 waves**. Shared hub files (`cmd/gty/main.go`, `cmd/gty/dispatch.go`, `internal/tui/app.go`, `internal/tui/commands.go`, `internal/config/config.go`, `internal/errs/catalogue.go`) are ONLY modified in **Wave 0** and brief **Wave Integration** passes — never concurrently by parallel workers.

### 8.1 Execution Dependency Graph

```mermaid
flowchart TB
    W0["Wave 0 (Serial · 1 Agent)<br/>Hygiene, scripts/gate.sh, /clear Fix,<br/>Phase 0 Contracts, Config Schema & Error Catalogue"]

    subgraph W1["Wave 1 — Core Daily Driver & Ecosystem (5 Parallel Worktrees)"]
        A1A["1A: Sessions, /rename,<br/>Window Title & Export"]
        A1B["1B: Composer v2<br/>Multi-Skill /, @file, !cmd, History"]
        A1C["1C: Steer/Queue, /btw,<br/>Notifications & Statusline"]
        A1D["1D: MCP v2 CLI, OAuth,<br/>Project Trust & /mcp Modal"]
        A1E["1E: 4-Tab /plugins, Sparse Git,<br/>Cross-Skills & migrate --apply"]
    end

    INT1["Wave 1 Integration (Serial · 1 Agent)<br/>Wire 1A–1E into main.go/app.go + ./scripts/gate.sh"]

    subgraph W2["Wave 2 — Code Intel, Worktrees & CLI Parity (5 Parallel Worktrees)"]
        A2A["2A: Multi-Lang LSP<br/>Auto-Detect & lsp_query"]
        A2B["2B: Nested AGENTS.md,<br/>Compaction, Test Filter & AST Policy"]
        A2C["2C: Git Worktrees (-w),<br/>.worktreeinclude, /diff & --add-dir"]
        A2D["2D: Cross-Project Memory,<br/>/init, /fast, /zdr & Auto-Resume"]
        A2E["2E: Scripting Flags (--json-schema,<br/>stream-json in), completions & update"]
    end

    INT2["Wave 2 Integration (Serial · 1 Agent)<br/>Wire 2A–2E + Full Perf/Security Gate -> Cut v0.2.0"]

    subgraph W3["Wave 3 — v0.3 Ecosystem Bets (4 Parallel Worktrees)"]
        A3A["3A: Inline Multimodal (MM-1)<br/>& /voice Dictation"]
        A3B["3B: Opt-In --bg &<br/>gty agents Inbox Dashboard"]
        A3C["3C: /vim Mode &<br/>Predictive Prompt Ghost Text"]
        A3D["3D: Sandboxed Code Mode<br/>& /schedule Loops"]
    end

    INT3["Wave 3 Integration & v0.3.0 Release Gate"]

    W0 --> A1A & A1B & A1C & A1D & A1E
    A1A & A1B & A1C & A1D & A1E --> INT1
    INT1 --> A2A & A2B & A2C & A2D & A2E
    A2A & A2B & A2C & A2D & A2E --> INT2
    INT2 --> A3A & A3B & A3C & A3D
    A3A & A3B & A3C & A3D --> INT3
```

---

### 8.2 Wave 0 — Serial Foundation & Contract Freeze (1 Agent · Effort: S)

**Goal:** Establish clean repo hygiene, single verification gate, `/clear` fix, and frozen interfaces so Wave 1 agents run 100% file-disjoint.

| Deliverable | Files Owned Exclusively | Verification |
|---|---|---|
| Repo hygiene (`ENG-8`, `ENG-9`) | `scripts/gate.sh`, `.gitignore`, `AGENTS.md` symlink, doc cleanup | `./scripts/gate.sh` green |
| `/clear` history reset fix (`SESS-7`) | `cmd/gty/main.go`, `internal/tui/commands.go`, `cmd/gty/convo_test.go` | Unit test verifying `convo.history`, `marks`, `plan` cleared & new session opened |
| Phase 0 TUI interfaces | `internal/tui/contracts.go` | Compiles cleanly with zero cycles |
| Wave 1–2 config keys & error reasons | `internal/config/config.go`, `docs/config.md`, `internal/errs/catalogue.go`, `docs/errors.md` | Bidirectional error & config schema tests pass |

---

### 8.3 Wave 1 — P0/P1 Core Daily-Driver & Ecosystem (5 Parallel Agents)

All 5 agents branch from Wave 0 in isolated git worktrees. **Zero overlapping files:**

| Agent | Requirements | Exclusive File Ownership | AI Effort | Acceptance Gate |
|---|---|---|---|---|
| **1A — Sessions, `/rename` & Portability** | `SESS-8`, `SESS-9`, `SESS-10` | `internal/session/{session,export,query,migrate}*.go`, `internal/tui/resume_picker*.go`, `cmd/gty/sessions_cmd*.go` | **M** | Schema v1→v2 migration test, zip-slip attack test, OSC title sanitization test, `/resume` picker golden test |
| **1B — Composer v2 (`/`, `@`, `!`, History)** | `TUI-20`, `TUI-21`, `TUI-22`, `TUI-23`, `TUI-24` | `internal/tui/composer*.go`, `internal/tui/complete*.go`, `internal/ext/skills_index*.go` | **L** | Multi-skill mid-prompt completion test (`"use /a and /b"`), `@file` fuzzy + `.gitignore` test, `!cmd` sandboxed test, `PERF-10` ≤20 ms benchmark |
| **1C — Streaming Control, `/btw`, Notify & Status** | `TUI-25`, `TUI-26`, `TUI-27`, `TUI-28`, `TUI-29` (`/context`, `/copy`, `/theme`, `/status`) | `internal/runtime/steer*.go`, `internal/runtime/btw*.go`, `internal/tui/notify*.go`, `internal/tui/statusline*.go` | **L** | Steer preserves balanced tool-call pairs, `/btw` refuses writes & leaves main history untouched, focus-suppressed notification test, 200ms statusline timeout test |
| **1D — MCP Management v2 & Project Trust** | `MCP-1`, `MCP-2`, `MCP-3`, `MCP-4` | `internal/mcp/{config,health,oauth,project_trust,import}*.go`, `cmd/gty/mcp_cmd*.go`, `cmd/gty/mcp_manager*.go`, `internal/tui/mcp_panel*.go` | **L** | Rejects literal secret in `Headers`, content-hash invalidation on modified `.mcp.json`, live probe timeout test, OAuth PKCE mock flow, `/mcp` modal golden test |
| **1E — 4-Tab `/plugins`, Cross-Skills & Migrate** | `EXT-10`, `EXT-11`, `EXT-12`, `EXT-13` | `internal/plugins/{store,catalog,sparse,doctor}*.go`, `internal/ext/{skills,migrate_apply}*.go`, `cmd/gty/plugin_cmd*.go`, `cmd/gty/ext_manager*.go`, `internal/tui/extensions*.go` | **L** | 4-tab TUI keyboard & search tests, sparse clone test, cross-harness skill precedence test, `migrate --apply` backup & no-secret-copy test |

**Wave 1 Integration (Serial · 1 Agent · Effort: S):** Merge 1A–1E sequentially, wire adapters into `cmd/gty/main.go`, `cmd/gty/dispatch.go`, `cmd/gty/tuirunner.go`, `internal/tui/app.go`, `internal/tui/commands.go`; run full `./scripts/gate.sh`.

---

### 8.4 Wave 2 — P1/P2 Intelligence, Worktrees & CLI Parity (5 Parallel Agents)

All 5 agents branch from Wave 1 Integration in isolated git worktrees. **Zero overlapping files:**

| Agent | Requirements | Exclusive File Ownership | AI Effort | Acceptance Gate |
|---|---|---|---|---|
| **2A — Multi-Lang LSP & `lsp_query`** | `EDIT-11`, `EDIT-12` | `internal/edit/{lsp,lsp_registry,lsp_symbols}*.go`, `cmd/gty/envsnapshot*.go` | **M** | Multi-lang auto-detect tests, `SBX-6` sandbox enforcement on LSP spawn, idle reaper test (0 idle procs), `lsp_query` fake-LSP integration test |
| **2B — Nested `AGENTS.md`, Compaction & AST Policy** | `CTX-10`, `CTX-11`, `CTX-12`, `POL-7` | `internal/ctx/{nested,compact,test_filter}*.go`, `internal/policy/compound*.go` | **M** | Nested `AGENTS.md` never mutates system prefix (`CTX-1`), configurable compaction threshold test, passing-test collapse preserves failures, `cd dir && git status` vs `cd dir && rm -rf /` AST policy suite |
| **2C — Worktrees (`-w`), `/diff` & `--add-dir`** | `GIT-5`, `GIT-6`, `WS-7` | `internal/git/worktree*.go`, `internal/workspace/multidir*.go`, `internal/sandbox/multidir*.go`, `internal/tui/diff_view*.go`, `cmd/gty/worktree_cmd*.go` | **L** | `.worktreeinclude` path-escape rejection, `--add-dir` Seatbelt/bwrap live escape tests (still denies `~/.ssh`), `/diff` modal rendering test |
| **2D — Memory, `/init`, Routing & Auto-Resume** | `MEM-1`, `MEM-2`, `MODEL-14` | `internal/memory/*`, `internal/model/catalog*.go`, `internal/account/autoresume*.go` | **M** | Secret redaction on memory writes, cross-project vs repo memory isolation, `/zdr` fail-closed test, near-miss slug auto-correct test, rate-limit wait/resume test |
| **2E — Headless Scripting, Completions & Update** | `CLI-9`, `CLI-10` | `cmd/gty/cli_flags*.go`, `cmd/gty/completions*.go`, `cmd/gty/update*.go`, `internal/runtime/{structured,stream_in}*.go` | **M** | `--json-schema` validation test, multi-turn `stream-json` stdin test, bash/zsh/fish completion syntax tests, update SHA-256 mismatch refusal test |

**Wave 2 Integration & `v0.2.0` Release Gate (Serial · 1 Agent · Effort: S):** Wire 2A–2E into `cmd/gty/main.go`, `dispatch.go`, `internal/tui/app.go`, `commands.go`; update `docs/goals/requirements.tsv`, `docs/traceability.md`, `README.md`, `docs/comparisons.md`; run full `./scripts/gate.sh` + CI on `ubuntu-latest` & `macos-15` → tag **`v0.2.0`**.

---

### 8.5 Wave 3 — v0.3 Power-User & Ecosystem Bets (4 Parallel Agents)

Branch from `v0.2.0`; completely disjoint packages:

| Agent | Requirements | Exclusive File Ownership | AI Effort | Acceptance Gate |
|---|---|---|---|---|
| **3A — Multimodal Paste & `/voice`** | `MM-1`, `TUI-30` | `internal/tui/paste_media*.go`, `internal/voice/*` | **M** | PNG/PDF inline part encoding, oversize rejection, zero mic access when `/voice` unused |
| **3B — Opt-In `--bg` & `gty agents` Dashboard** | `TUI-31` | `internal/daemon/*`, `internal/tui/agents_dash*.go`, `cmd/gty/bg_cmd*.go` | **L** | `PERF-3` proves 0 background procs unless `--bg` invoked; Active/Settled/Snooze & nested subagent viewer tests |
| **3C — `/vim` Mode & Prompt Suggestions** | `TUI-32` | `internal/tui/vim*.go`, `internal/tui/suggest*.go` | **M** | Vim normal/insert/visual motion tests; suggestions strictly off by default (0 extra tokens) |
| **3D — Sandboxed Code Mode & `/schedule`** | `EXT-14` | `internal/codemode/*`, `internal/schedule/*` | **L** | Code Mode executes strictly inside Seatbelt/bwrap with read/write policy parity; `/schedule` respects max-iterations & spend cap |

---

### 8.6 Multi-Agent Git Worktree & Merge Protocol

1. **One worktree per agent:** Every parallel worker runs in an isolated git worktree (`git worktree add ../gravity-<id> -b feat/<id> <wave-base>`), targeting `staging` (never `main` directly).
2. **Strict file-ownership lock:** A parallel agent MUST NOT edit files outside its table column. If a worker discovers a missing method on a Phase 0 interface, it reports a blocker instead of editing `contracts.go` mid-wave.
3. **Local pre-handoff verification:** Before marking its workstream ready for Wave Integration, each agent runs:
   ```bash
   go test -race -count=1 ./<its-packages>/...
   go vet ./<its-packages>/...
   go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./<its-packages>/...
   ```
4. **Serialized integration + cross-family review:** The Wave Integrator merges worktree branches one at a time, completes hub wiring (`main.go`/`dispatch.go`/`app.go`), runs the full `./scripts/gate.sh` (including `perf-check.sh`), and runs an out-of-family security & completeness review before cutting the release.

---

## 9. Risks & Mitigations

| Risk | Likelihood | Impact | Mitigation |
|---|---|---|---|
| **Idle RAM / startup regression (`PERF-1..3`)** from LSP, catalog, file index, or `--bg` | Medium | High | Strict lazy initialization, zero eager spawns at startup, async index warm-up after first paint, mandatory `scripts/perf-check.sh` CI gate on every wave |
| **Prompt-cache hit-rate drop (`CTX-1`)** from invoked skills, nested `AGENTS.md`, or memory | Medium | High | Hard architectural rule: all dynamic context injects into user turns only; golden prefix byte-equality test enforced in CI |
| **Supply-chain / repo-code execution** via `.mcp.json`, `.worktreeinclude`, or plugins | High | Critical | Content-hashed opt-in approval (`MCP-3`), sandboxed MCP/LSP/hooks (`SBX-6`), zip-slip & symlink escape tests, secret redaction before persistence |
| **Merge churn across 5 parallel agents** | Medium | Medium | Frozen Wave 0 interfaces (`internal/tui/contracts.go`), pre-registered config/error schemas, strict file-disjoint ownership, serialized Wave Integrator |
| **Google subscription ToS bans** on third-party harnesses | Medium | High | Keep `--backend=api-key` and `--backend=gateway` (incl. OpenRouter/OpenAI-compat) first-class defaults; keep subscription path explicitly opt-in with warnings |
| **Scope creep into GUI/IDE territory** | Low | Medium | Maintain `gty acp` as the clean bridge to T3 Code & editors rather than duplicating desktop/mobile UIs inside Gravity |
