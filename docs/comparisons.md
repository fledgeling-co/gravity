# Comparing Gravity Against `agy`, Claude Code, Codex CLI, Grok Build, OpenCode CLI & T3 Code

Gravity (`gty v0.2.0`) was built for one practical reason: **to provide a full daily-driver, Claude Code–caliber terminal coding agent for Gemini models while Google's `agy` matures** — combining sub-10 ms cold start, tiny idle footprint in 1 OS process, fail-closed kernel sandboxing, transparent permissions, multi-language LSP, rich interactive TUI modals, and deterministic headless automation.

Across PRD v1.0 (`211` requirements) and PRD v2.0 (`44` requirements, `255/255` verified in [`docs/traceability.md`](traceability.md)), Gravity closes the daily-driver ergonomic gap against Claude Code, Codex CLI, Grok Build, `agy`, OpenCode CLI, and T3 Code without giving up its single-binary Go systems footprint.

---

## 1. Idle memory & process footprint

<p align="center">
  <a href="visualizations/cli-idle-memory.html">
    <img src="../assets/cli-idle-memory.png" alt="Idle TUI core RSS comparison across Gravity, Claude Code, Grok Build, agy, and Codex" width="100%" />
  </a>
</p>

<sub>Interactive single-file HTML with accessible data table: <a href="visualizations/cli-idle-memory.html"><code>docs/visualizations/cli-idle-memory.html</code></a> (static chart reflects the `0.1.0-rc1` baseline of `17.3 MB`; `v0.2.0` table values below include all 44 PRD v2 features).</sub>

### Measured process breakdown (`macOS arm64`, idle TUI, no prompt sent)

| Harness | Core / Process-Tree RSS | Processes | What accounts for the footprint |
|---|---:|---:|---|
| **Gravity (`gty 0.2.0`)** | **~20 MiB** *(20.4 MiB)* | **1** | Single static Go binary; lazy stdio MCP & lazy multi-lang LSP (0 children at idle), opt-in `--bg` only (no idle daemon), lazy `goldmark`+`lipgloss`, `GOMEMLIMIT=256MiB` |
| Claude Code `2.1.330` | 247 MB | 1 | Native TS runtime; MCP routed over a single HTTP router |
| Grok Build `1.0.89` | 268 MB | 2 | Rust CLI + companion helper process |
| `agy 1.5.14` (core only) | 341 MB | 1 | Go binary with heavy eager imports (`glamour`, bundled browser/analytics components) |
| Codex `0.169.1` | 516 MB | 7 | TUI (148 MB) + `app-server` (275 MB) + daemon (72 MB) + git marketplace fetchers |
| `agy 1.5.14` (with 18 MCPs) | **2,652 MB** | **23** | Core 341 MB + 22 eagerly spawned Node/`npx` stdio MCP child processes at launch |
| OpenCode CLI | *not measured on this host* | client + server / LSPs | TypeScript/Bun runtime with client/server architecture and optional eager/project LSPs |
| T3 Code (`t3code`) | *not measured on this host* | desktop GUI + agent procs | Electron/web multi-agent desktop control plane orchestrating CLI/ACP backends (including `gty acp`) |

> **Why this matters:** A minimal idle Go 1.26 program measures ~9.2 MB RSS (and `fzf` holding 10,000 items idles at 8.0 MB). Even after shipping all 44 PRD v2 features (Composer v2, `/mcp`, 4-tab `/plugins`, multi-lang LSP, `/diff`, `/vim`, inline multimodal, `/voice`, `/agents`, Code Mode, `/schedule`), Gravity stays at **~20 MiB in 1 OS process** (budget `≤ 40 MiB` `PERF-3`), while `agy`'s 341 MB core and 2.65 GB MCP footprint come from eager initialization and eager child spawning.

---

## 2. Binary size, cold startup & interactive latency

<p align="center">
  <a href="visualizations/cli-binary-startup.html">
    <img src="../assets/cli-binary-startup.png" alt="Binary size comparison across Gravity, Grok Build, agy, Codex, and Claude Code" width="100%" />
  </a>
</p>

<sub>Interactive single-file HTML: <a href="visualizations/cli-binary-startup.html"><code>docs/visualizations/cli-binary-startup.html</code></a> (static chart reflects the `0.1.0-rc1` baseline of `10 MB` / `6.35 ms`; `v0.2.0` measurements appear in the table below).</sub>

| Harness | Language / Runtime | Binary Size | `--version` (median) | `--version` Peak RSS | Launch to Frame 1 |
|---|---|---:|---:|---:|---:|
| **Gravity (`gty 0.2.0`)** | **Go 1.26 (static, `CGO_ENABLED=0`)** | **14 MiB** | **~7 ms** *(7.1 ms)* | **~14.5 MiB** | **~40–45 ms** *(~44 ms)* |
| Grok Build `1.0.89` | Rust | 182 MB | 11 ms | 20.4 MB | — |
| Codex `0.169.1` | Rust | 268 MB | 11 ms | 19.2 MB | — |
| Claude Code `2.1.330` | TS (native) | 347 MB | 13 ms | 26.1 MB | — |
| `agy 1.5.14` | Go 1.26 | 219 MB | 59 ms | 123.5 MB | — |
| `cursor-agent 2026.10.01` | TS (launcher) | n/a | 240 ms | 187.3 MB | — |
| OpenCode CLI | TypeScript / Bun | *not measured locally* | — | — | — |
| T3 Code (`t3code`) | Electron / Web | *desktop app bundle* | n/a | n/a | n/a |

Additional live Gravity `v0.2.0` runtime budgets gated in CI (`scripts/perf-check.sh` + Go perf tests):
- **100-turn active session live heap (`PERF-4`):** `10.53 MiB` (budget `≤ 150 MiB`)
- **3 concurrent goroutine subagents (`PERF-5`):** `0.00 MiB/subagent`, `0` extra OS processes (budget `≤ 10 MiB`, `0` procs)
- **Streaming keystroke-to-screen latency (`PERF-6`):** `0.38 ms p50` / `0.84 ms p95` (budget `≤ 50 ms p95`)
- **Composer `/` & `@` autocomplete over 10,000 files & 200 skills (`PERF-10`):** **`202 µs p95`** combined (`18.25 µs` slash / `191.8 µs` `@file`; budget `≤ 20 ms p95` — nearly 100× under budget)

---

## 3. Feature, ergonomics & safety comparison matrix (`v0.2.0`)

### 3.1 Core architecture, security & model routing

| Area | Gravity (`gty 0.2.0`) | Claude Code | Codex CLI | Grok Build | `agy` (`1.5.x`) | OpenCode CLI | T3 Code (`t3code`) |
|---|---|---|---|---|---|---|---|
| Primary model & gateway routing | **Gemini 4 primary + OpenAI-compat / OpenRouter `--backend=gateway`, `/fast`, fail-closed `/zdr`, auto-resume** | Claude (+ Bedrock/Vertex/Foundry), `/fast` | OpenAI / GPT (+ custom providers), `/fast` | Grok | Gemini 4 (first-party) | Multi-provider (75+ models) | Multi-harness GUI control plane (Claude, Codex, ACP agents incl. `gty acp`) |
| Default OS sandbox | **Seatbelt / `bubblewrap` (fail-closed)** | Opt-in `/sandbox` | Seatbelt / `bubblewrap` | Opt-in Landlock/Seatbelt | Model review / regex | Permission prompts (no kernel sandbox by default) | Delegates to underlying CLI harness |
| Sandboxed stdio MCP, hooks, LSP, `!cmd` & Code Mode | **Yes (`SBX-6` across all subprocesses)** | No | Partial | No | No | No | Delegates to harness |
| Loopback network allowlist proxy | **Yes (OS net off)** | Configurable | Yes | Partial | No | No | Delegates to harness |
| Unified `.env` redaction + value-preserving edits | **Yes (`WS-6`)** | Deny / hooks | Sandbox | Basic | Path warnings | Basic ignore/deny | Delegates to harness |
| AST compound shell policy precision | **Yes (`mvdan/sh` POSIX AST `POL-7` + `POL-3` reviewer + `POL-4` unwrapper)** | Prefix / regex rules (known compound `cd &&` edge cases) | Prefix / sandbox rules | Basic | Model review / regex | Pattern rules | Delegates to harness |
| Verification completion gate | **Yes (`done` vs `done_unverified`, exit `3`)** | Hooks | Hooks | Self-report | Self-report | Custom hooks | Harness-dependent |
| Privacy manifest + telemetry off by default | **Yes (`docs/privacy.md`)** | Configurable | Configurable | Configurable | Side analytics traffic | Configurable | Configurable |
| Open-source licence | **Apache-2.0** | Closed | Apache-2.0 | Closed | Closed | MIT | MIT |

### 3.2 Daily-driver TUI, composer, live turn control & sessions

| Area | Gravity (`gty 0.2.0`) | Claude Code | Codex CLI | Grok Build | `agy` (`1.5.x`) | OpenCode CLI | T3 Code (`t3code`) |
|---|---|---|---|---|---|---|---|
| Rendering & native scrollback | **Inline non-alt-screen Bubble Tea (native copy/scrollback)** | Ink / alt-screen or scroll modes | Ratatui TUI | TUI | Bubble Tea TUI | OpenTUI (alt-screen) | Native web/Electron scroll |
| Mid-prompt multi-skill `/`, `@file` & `!cmd` | **Yes: multi-skill `/` (`SKILL.md` + `plugin:skill`), `@`/`@@` (`202 µs` p95), sandboxed `!cmd`/`!!cmd`, `Ctrl+R`, `Ctrl+G` `$EDITOR`** | `/` commands, `@file`, `!cmd`, history | `/` commands, `@file`, `!cmd` | `/` commands, `@file` | `/` skills, `@file` | `/` commands, `@file`, `!cmd` | GUI composer (`@file`, slash commands) |
| Streaming Steer / Queue & `/btw` | **Yes: `Enter` FIFO queue, `Alt+Enter`/`/steer` preserving tool pairs, isolated read-only `/btw`** | Queue & interrupt, `/btw` | Steer & queue while running | Interrupt / queue | `/btw` side question | Queue / interrupt | Multi-thread queue + `/btw` requests |
| `/rename` + terminal window title | **Yes (`/rename` + sanitized OSC 0/2 title)** | `/rename` + terminal title | Session title | Session title | Session title | Session title | Thread titles in sidebar |
| Searchable `/resume`, `-c`/`-r`, `/fork`, `/export`, `/rewind` | **Yes: `/resume` picker, `-c`/`-r`, `/fork --pick`, redacted `/export` md/zip + guarded `import`, file+chat `/rewind`, full `/clear` reset** | `-c`/`-r`, `/resume`, checkpoints, `/export` | `resume`, `/fork`, git undo | Resume, chat rewind | Resume, chat rewind | Session picker, export, undo | Visual thread list, turn fork, checkpoints |
| Statusline, notifications & `/context` | **Always-visible context/cost bar + sandboxed `ui.statusline_command`, DECSET 1004 focus-aware alerts, `/context` bucket breakdown, `/copy`, `/theme`** | `statusLine`, notifications, `/context`, `/theme` | Status bar, notify hook, `/status` | Status bar | Status bar, `/context` | Status bar, toasts, themes | Persistent GUI chrome, desktop notifications |

### 3.3 Extensions, MCP, code intelligence, git, memory & power-user workflows

| Area | Gravity (`gty 0.2.0`) | Claude Code | Codex CLI | Grok Build | `agy` (`1.5.x`) | OpenCode CLI | T3 Code (`t3code`) |
|---|---|---|---|---|---|---|---|
| MCP v2: interactive `/mcp`, OAuth 2.1, project trust | **Yes: lazy stdio + HTTP/SSE (10m reap), `tool_search` >20 tools, OAuth 2.1 PKCE in keyring, SHA-256 opt-in `.mcp.json` trust, interactive `/mcp` modal + full CLI `doctor`/`import`** | `/mcp` modal, OAuth, project trust, tool search | CLI `mcp`, OAuth, per-server | Per-server MCP | Eager MCP at launch, trust prompt | Config MCP, OAuth | Manages/proxies harness MCPs |
| Plugins, marketplaces, cross-skills & `migrate --apply` | **Yes: 4-tab `/plugins` modal (Explore/Marketplaces/Installed/Doctor), sparse partial git clones, cross-harness `SKILL.md` discovery, real `gty migrate --apply` w/ `.bak` backups** | `/plugin` marketplace, skills | Skills & marketplaces | Basic | `agy-plugins` 4-tab TUI, skills | Plugins & skills | Harness-dependent |
| Multi-language LSP & `lsp_query` | **Yes: lazy sandboxed auto-detect (`gopls`, TS, Pyright, `rust-analyzer`, `clangd`, `zls`, `jdtls` + custom) + read-only `lsp_query` (`0` idle procs)** | Plugin-based LSP | Community requested (`#8745`) | No | No | Built-in multi-lang LSP + symbol queries | Harness-dependent |
| Nested `AGENTS.md`, configurable compaction & passing-test filter | **Yes: dynamic nested `AGENTS.md`/`CLAUDE.md`/`GEMINI.md` in user turns (`CTX-1` cache-safe), configurable auto-compact, passing-test output collapse** | Nested `CLAUDE.md`, `/compact` | Nested `AGENTS.md`, compaction | Project instructions | Nested rules, compaction | `AGENTS.md`, compaction | Reads repo instructions |
| `-w` git worktrees, `/diff` & `--add-dir` | **Yes: `-w`/`--worktree` + `.worktreeinclude` + `gty worktree`, interactive `/diff` (draft-only commit), repeatable `--add-dir` wired into Seatbelt/bwrap** | `-w` worktrees, `--add-dir`, `/diff` | Worktrees, `/diff` | Basic git | Worktrees | `/diff`, worktrees via plugins | First-class visual worktree & diff review UI |
| Cross-project `/memory` & `/init` | **Yes: redacted global + repo `/memory` + `save_memory`/`recall_memory` tools; preview-first `/init`** | Auto-memory (`CLAUDE.md`), `/init` | `/init`, memory | Cross-project memory | Saved memories | `/init`, rules | Per-project workspace context |
| Headless scripting, `completions` & `update` | **Yes: positional `[prompt]`/`-i`, `--json-schema`, `--input-format stream-json`, `--append-system-prompt`, `--allowed-tools`, typed exits `0..7, 130`, `completions bash/zsh/fish`, SHA-256 verified `update`** | `-p`, `--json-schema`, `stream-json` in/out, auto-update | `exec`, `--output-schema`, `completions` | Headless CLI | Headless (auto-denies shell) | `run`, JSON output, completions | GUI-first (not headless CI CLI) |
| Inline multimodal (`MM-1`) & `/voice` | **Yes: inline PNG/JPEG/WebP/PDF paste/drop & on-demand `Ctrl+V` chips; opt-in `/voice` / `F5` (`voice.enabled=true`, 0 idle mic)** | Image paste, `/voice` | Image input, voice requested | Image input | Image paste, `/voice` | Image paste | GUI image drag-and-drop |
| Opt-in `--bg` detached sessions & `agents` inbox | **Yes: opt-in `--bg` (`attach`/`logs`/`stop`/`queue`, `0` idle daemon procs) + `/agents` & `gty agents` Active/Settled inbox w/ snooze & subagent inspector; goroutine subagents** | Background tasks & subagents | Always-on daemon/app-server + workers | Subagents | Subprocesses / swarm | Background tasks | Native Active/Settled multi-agent inbox GUI |
| `/vim`, Code Mode & `/schedule` | **Yes: `/vim` modal composer + opt-in ghost suggestions (off by default); opt-in sandboxed `code_mode_exec`; session `/schedule` with iteration/USD caps** | `/vim`, prompt suggestions, `/loop` / cron | Basic readline | No | `/schedule` | Vim keybinds, Code Mode | Web editor shortcuts |
| ACP server & native Gemini API tools | **Yes: stateful `gty acp` (editors + T3 Code + Harbor) + native Go `research` (90m), `analyze`, `image`, `files`** | Via external adapters | Via external adapters | ACP | `agy acp` | ACP server | ACP client/host |

### 3.4 Where peers still lead (honest trade-offs)

- **Claude Code:** Deepest first-party tuning for Claude models, native remote/cloud sessions, and far more production miles across real developer fleets.
- **Codex CLI:** First-party OpenAI/GPT tuning and native cloud task execution (`codex cloud`).
- **OpenCode CLI:** Broadest native multi-provider catalog (75+ model providers out of the box) and a large community plugin ecosystem.
- **T3 Code (`t3code`):** Rich visual multi-workspace desktop/web UI (side-by-side diffs, thread inbox, multi-harness orchestration). Gravity intentionally stays a 14 MiB terminal binary and interoperates with T3 Code via `gty acp` rather than duplicating an Electron app.
- **`agy`:** First-party Google Antigravity support with zero third-party subscription ToS risk.
- **Grok Build:** First-party xAI/Grok integration and real-time X search workflows.

For a prioritized, AI-effort-sized list of **28 specific engineering improvements** over `agy`, see **[`docs/gravity-vs-agy-improvements.md`](gravity-vs-agy-improvements.md)**.

---

## 4. Verification status & real-world benchmark plan

### Why subscription testing was held back
Google's current enforcement policies against third-party harnesses carry a real account-ban risk — even when driving `agy` over ACP (`MODEL-9`) makes detection difficult at the request level. Because of that risk, Gravity **has not been subjected to sustained real-world usage or large benchmark sweeps on a live Google Gemini subscription account**.

### What is verified today (`v0.2.0`) vs upcoming live API benchmarks
- **Verified today (`v0.2.0`):**
  - Full canonical gate (`./scripts/gate.sh`) across **`49/49` Go packages under `-race`** (including **`12/12` compiled-binary E2E tests** in `TestBinaryV2_*`), `0` `staticcheck` warnings, `0` `go vet` findings, **`0` `govulncheck` vulnerabilities** (Go `1.26.11`), and **`255/255` PRD requirements** (`211/211` v1.0 via `scripts/prd-gate.sh` + `44/44` v2.0 file-and-test verified via `scripts/prd-v2-gate.sh`, tracked in [`docs/traceability.md`](traceability.md)).
  - Live macOS `sandbox-exec` kernel escape tests (`SBX-1..6`, `--add-dir`, `code_mode_exec`, sandboxed LSP/MCP/hooks/`!cmd`), **`51/51` interactive real-PTY visual scenarios** (`scripts/tui-shots/run.sh`), and all performance budgets (`14 MiB` binary, `~20 MiB` idle RSS / `1` proc, `~7 ms` startup, `~40–45 ms` frame 1, `202 µs` p95 completion).
  - Three live direct Gemini API (`--backend=api-key`) + real-PTY TUI verification passes exercising live coding/Seatbelt edits, stateful multi-turn `gty acp`, `--screen-reader`, `--attempts`, `--review`, `gty analyze`, `gty image`, `gty files`, Deep Research job creation, `/context`, `/cost`, `/rewind`, `/resume`/`-r`/`-c`, `/diff`, `/mcp`, `/plugins`, worktrees, and `--format` projections — with all 11 bugs found during live testing fixed and regression-tested (`4546dab`, `32a235f`).
- **Upcoming on direct Gemini API (`--backend=api-key` / `--backend=gateway`):**
  - Sustained day-to-day engineering use on direct Gemini API billing (zero subscription ToS risk).
  - Paired, effort-matched, held-out benchmark sweeps (`pass^3` with 95% paired confidence intervals via `gty eval run` / `report --compare`) comparing Gravity against `mini-swe-agent` and baseline reference scores on multi-file coding suites and Terminal-Bench via Harbor (`eval/harbor/gravity-acp.json`).
  - Long-horizon context ablation measuring implicit prompt-cache hit rates and cost per accepted task under Gravity's batched masking, nested `AGENTS.md` user-turn injection, and 128k structured compaction.
