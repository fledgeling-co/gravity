<p align="center">
  <img src="assets/banner.png" alt="Gravity: a dark slate orbital icon beside the serif wordmark Gravity, with the line: A fast Go coding agent for Gemini. 14 MiB binary · ~20 MiB idle · OS sandboxed · Apache-2.0" width="100%" />
</p>

<p align="center"><strong>A Claude Code replacement for Gemini, until Google's <code>agy</code> catches up.</strong><br />
Single-binary Go coding agent (<code>v0.2.0</code>) built by <a href="https://github.com/lprhodes">Luke Rhodes</a> — inline Bubble Tea TUI, scriptable headless runtime, fail-closed kernel sandbox, lazy MCP &amp; multi-language LSP, and stateful ACP server in 14 MiB.</p>

<p align="center">
  <img alt="Release v0.2.0" src="https://img.shields.io/badge/release-v0.2.0-1A1D24">
  <img alt="Go 1.26.11+" src="https://img.shields.io/badge/Go-1.26.11+-2E5AA8">
  <img alt="14 MiB binary" src="https://img.shields.io/badge/binary-14%20MiB-1A1D24">
  <img alt="20 MiB idle" src="https://img.shields.io/badge/idle%20RSS-~20%20MiB%20(1%20proc)-1A1D24">
  <img alt="Tests: 49/49 race pkgs" src="https://img.shields.io/badge/race%20tests-49%2F49%20pkgs-2E7D32">
  <img alt="PTY Shots: 51/51" src="https://img.shields.io/badge/PTY%20tests-51%2F51-2E7D32">
  <img alt="govulncheck: 0 vulns" src="https://img.shields.io/badge/govulncheck-0%20vulns-2E7D32">
  <img alt="License: Apache-2.0" src="https://img.shields.io/badge/license-Apache--2.0-5A6170">
</p>

> [!WARNING]
> **Account Policy & Testing Status (read before using subscription auth)**
>
> Gravity was built to bring Claude Code's speed, transparency, sandboxing, and ergonomics to Gemini models while Google's `agy` matures.
>
> - **Subscription ban risk:** Using Gravity against a Google Gemini subscription right now — **even though its `MODEL-9` (`agy` ACP) path is difficult to detect** — is **still likely to get your account banned** under Google's current policies on third-party harnesses.
> - **Not yet thoroughly tested on a real Gemini subscription account:** Because of that ban risk, Gravity has not been run through sustained day-to-day testing on a live Google Gemini subscription account beyond bounded protocol and smoke checks.
> - **Recommended safe backends (`v0.2.0` live-verified):** Use the metered **Gemini API (`--backend=api-key`)** or an **OpenAI-compatible / OpenRouter gateway (`--backend=gateway`)**. Gravity `v0.2.0` has been verified across live direct Gemini API coding + real-PTY TUI passes (with full paired benchmark sweeps planned next).

---

## Why Gravity exists

`agy` is Google's first-party terminal agent for Gemini 4, and Gemini CLI moved to enterprise-only maintenance in June 2026. On a real developer workstation, `agy` is a 219 MB Go binary that starts in 59 ms / 123.5 MB peak RSS, idles at **341 MB** on its own — and **2,652 MB across 23 processes** when 18 stdio MCP servers are configured — while silently auto-denying shell commands in headless mode.

Gravity keeps the same Go + Bubble Tea stack `agy` uses, without the bloat or black-box stops: **14 MiB** stripped static binary, **~20 MiB** idle in **1 OS process**, kernel-enforced macOS Seatbelt / Linux `bubblewrap` sandboxing by default, fail-closed policy and secret redaction, multi-language lazy LSP, rich interactive modals, and deterministic headless exit codes.

---

## What sets it apart

<br clear="left" />

<img src="assets/icon-speed-256.png" align="left" width="96" alt="Gravity speed and footprint icon" />

### 14 MiB binary, ~20 MiB idle — one OS process

Gravity starts `gty --version` in **~7.1 ms** (**~14.5 MiB** peak RSS), paints its first interactive TUI frame in **~44 ms**, holds **~20 MiB** idle RSS in **1 process** even with 18 MCP servers configured, keeps a 100-turn session under **11 MiB** live heap, sustains **<1 ms p95** streaming keystroke latency, and serves `/` and `@file` autocomplete over 10,000 files & 200 skills in **202 µs p95**. Lazy `goldmark` + `lipgloss` rendering, on-demand stdio MCP & multi-language LSP spawning, opt-in `--bg` detached sessions (0 idle daemons), and `GOMEMLIMIT` are gated on every change by [`scripts/perf-check.sh`](scripts/perf-check.sh).

<br clear="left" />

<img src="assets/icon-sandbox-256.png" align="left" width="96" alt="Gravity OS sandbox and security icon" />

### Kernel-sandboxed, redacted, and fail-closed by default

Every shell command, `!cmd` escape, stdio MCP server, plugin hook, LSP subprocess, and `code_mode_exec` run executes inside **macOS Seatbelt** or **Linux `bubblewrap`** by default: workspace-only writes (`.git/hooks`, `.git/config`, `.gravity/`, and `.mcp.json` write-denied even inside the repo), `~/.ssh`, `~/.aws`, `~/.config/gcloud`, and keychains read-denied, and OS network disabled behind an in-process loopback HTTP/`CONNECT` allowlist proxy. Compound shell commands are parsed via a real POSIX AST (`mvdan/sh`, `POL-7`), `.env` and secret files stay usable through one shared redaction path with value-preserving key-level edits, and if the sandbox cannot start, commands fail closed (`SANDBOX_UNAVAILABLE`) unless explicitly overridden. See [Security Model](docs/security-model.md).

<br clear="left" />

<img src="assets/icon-loop-256.png" align="left" width="96" alt="Gravity verified coding loop icon" />

### Verified loop, cache-stable context, and true `/rewind`

A coding run finishes as `done` only after a real verification command (tests, build, typecheck, or lint — not `echo test ok`) passes after the final edit; otherwise it reports `done_unverified` (exit `3`). A byte-identical system prompt and tool prefix protect Gemini 4's implicit prompt cache while nested `AGENTS.md`/`CLAUDE.md`/`GEMINI.md` files load dynamically in user turns; passing-test output collapses with redacted artifact links; configurable compaction (`context.auto_compact`, `context.compact_threshold_pct`, `context.working_view_tokens`) keeps long runs lean; and transactional file snapshots power true file + conversation `/rewind` preserving executable permissions. See [Architecture](docs/architecture.md).

<br clear="left" />

<img src="assets/icon-tools-256.png" align="left" width="96" alt="Gravity MCP, ACP and Gemini tools icon" />

### Lazy MCP & LSP, 4-tab `/plugins`, stateful ACP, and native Gemini tools

Stdio/HTTP/SSE MCP servers spawn lazily on first use with OAuth 2.1 PKCE tokens in the OS keyring and SHA-256 opt-in trust for repo `.mcp.json`; above 20 MCP tools, Gravity switches to deferred `tool_search` + `mcp_invoke`. Multi-language LSP servers (`gopls`, TypeScript, Pyright, `rust-analyzer`, `clangd`, `zls`, `jdtls`) start lazily inside the sandbox and back `lsp_query`. `gty acp` exposes a stateful multi-turn ACP stdio server for editors, T3 Code, and `harbor`; subagents run as in-process goroutines (`0` extra OS processes, isolated git worktrees for writers); and native Go `gty research` (90m resumable Deep Research), `analyze`, `image`, and `files` share one account and credit model.

<br clear="left" />

---

## How Gravity compares to `agy`, Claude Code, Codex, Grok, OpenCode & T3 Code

All footprint numbers below were measured on macOS Apple Silicon (November 2026). Full methodology, 3-part capability matrix (including OpenCode CLI and T3 Code), and the 28-item `agy` engineering diff live in **[`docs/comparisons.md`](docs/comparisons.md)** and **[`docs/gravity-vs-agy-improvements.md`](docs/gravity-vs-agy-improvements.md)**.

<p align="center">
  <a href="docs/visualizations/cli-idle-memory.html">
    <img src="assets/cli-idle-memory.png" alt="Idle TUI core RSS across Gravity, Claude Code (247 MB), Grok Build (268 MB), agy core (341 MB, or 2,652 MB with 18 eager MCP servers), and Codex (516 MB)" width="100%" />
  </a>
</p>

### Measured footprint (`macOS arm64`)

| CLI Harness | Language | Binary Size | `--version` (median) | Startup Peak RSS | Idle Core RSS | Idle Procs |
|---|---|---:|---:|---:|---:|---:|
| **Gravity (`gty 0.2.0`)** | **Go 1.26.11** | **14 MiB** | **7.1 ms** | **14.5 MiB** | **20.4 MiB** | **1** |
| Claude Code `2.1.330` | TS (native) | 347 MB | 13 ms | 26.1 MB | 247 MB | 1 |
| Grok Build `1.0.89` | Rust | 182 MB | 11 ms | 20.4 MB | 268 MB | 2 |
| `agy 1.5.14` | Go 1.26 | 219 MB | 59 ms | 123.5 MB | 341 MB *(2,652 MB w/ 18 MCPs)* | 1 *(23 w/ MCPs)* |
| Codex `0.169.1` | Rust | 268 MB | 11 ms | 19.2 MB | 516 MB | 7 |
| `cursor-agent 2026.10.01` | TS (launcher) | n/a | 240 ms | 187.3 MB | — | n/a |

<sub>Open interactive single-file charts: <a href="docs/visualizations/cli-idle-memory.html">Idle TUI Memory</a> · <a href="docs/visualizations/cli-binary-startup.html">Binary Size &amp; Startup</a></sub>

### Capability & safety comparison

| Capability | Gravity (`gty 0.2.0`) | `agy` (`1.5.x`) | Claude Code | Codex CLI | Grok Build |
|---|---|---|---|---|---|
| Default OS sandbox (shell, MCP, hooks, LSP, Code Mode) | **Yes, fail-closed** | Review / regex | Opt-in `/sandbox` | Yes (bwrap/Seatbelt) | Opt-in |
| Network off + loopback allowlist proxy | **Yes** | No | Configurable | Yes | Partial |
| POSIX AST compound shell policy (`POL-7`) | **Yes (`mvdan/sh`)** | Model review / regex | Prefix / regex | Prefix / sandbox | Basic |
| Lazy MCP + OAuth 2.1 PKCE + SHA-256 `.mcp.json` trust | **Yes (1 proc idle)** | Eager (23 procs) | Yes | Partial | Basic |
| Multi-language lazy LSP + `lsp_query` | **Yes (0 idle procs)** | No | Plugin-based | No | No |
| Inline composer (`/`, `@`, `!cmd`, `/vim`, `MM-1`, `/voice`) | **Yes (`202 µs` p95)** | Basic | Yes | Partial | Basic |
| Streaming FIFO queue, `Alt+Enter`/`/steer`, `/btw` | **Yes** | `/btw` | Yes | Yes | Partial |
| `-w` worktrees, `/diff`, `--add-dir`, `/memory`, `/init` | **Yes** | Partial | Yes | Partial | Basic |
| Opt-in `--bg` sessions & `/agents` inbox | **Yes (0 idle daemons)** | Swarm procs | Background tasks | Always-on daemon | Subagents |
| Headless scripting (`--json-schema`, `stream-json` in/out) | **Yes (`0..7, 130`)** | Silent auto-deny | Yes | Yes | Partial |
| Value-preserving `.env` redaction + file/chat `/rewind` | **Yes** | Chat rewind only | Checkpoints | Git undo | Chat only |
| Open-source licence | **Apache-2.0** | Closed | Closed | Apache-2.0 | Closed |

> **Benchmark honesty:** Gravity `v0.2.0` has been verified across live direct Gemini API (`--backend=api-key`) coding and real-PTY TUI passes, and ships built-in paired evaluation tooling (`gty eval run` / `report --compare`) plus a Harbor ACP manifest (`eval/harbor/gravity-acp.json`). Full paired held-out benchmark sweeps (`pass^3` with 95% confidence intervals) are planned next on the direct Gemini API.

---

## Architecture at a glance

<p align="center">
  <a href="docs/visualizations/gravity-architecture.html">
    <img src="assets/gravity-architecture.png" alt="Gravity single-process architecture showing Entry Surfaces (Inline TUI, Headless and ACP), Single-Process Core (Agent Loop, Session and Context, Policy and Edit Gate), and Execution and Models (OS Sandbox and Proxy, Lazy MCP and Subagents, Model Backends)" width="100%" />
  </a>
</p>

### Agent turn & verification lifecycle

```mermaid
flowchart LR
    U["User Prompt / Turn 0 Env + Memory"] --> CTX["Assemble Working View<br/>(Stable Prefix + Nested AGENTS.md + Masking)"]
    CTX --> LLM["Stream Model Call<br/>(Gemini API / OpenAI-Compat Gateway / ACP)"]
    LLM -->|"Tool Calls"| GATE["Policy Gate + POL-7 AST + POL-3 Reviewer<br/>+ pre_tool Hooks"]
    GATE -->|"Allowed"| EXEC["Sandboxed Executor<br/>(Seatbelt / bwrap + Redaction + Lazy MCP/LSP)"]
    GATE -->|"Denied / Needs Approval"| STOP_APP["needs_approval (Exit 5)<br/>or Balanced Decline"]
    EXEC --> CTX
    LLM -->|"Text Only"| NEXT["Next-Speaker &amp; Loop Check<br/>(Open Plan / Stall Guard)"]
    NEXT -->|"Continue"| CTX
    NEXT -->|"Stop"| VER["Completion Gate<br/>(Passing Check After Last Edit?)"]
    VER -->|"Yes"| DONE["done (Exit 0)"]
    VER -->|"No"| UNVER["done_unverified (Exit 3)"]
```

### Authentication & backend selection

```mermaid
flowchart TD
    START["gty / gty -p"] --> CHOICE{"Backend Mode"}
    CHOICE -->|"--backend=api-key<br/>(Recommended · Live-Verified)"| API["Direct Gemini API<br/>generativelanguage.googleapis.com"]
    CHOICE -->|"--backend=gateway<br/>(OpenAI-Compat / OpenRouter)"| GW["OpenAI-Compatible Gateway<br/>AI_GATEWAY_URL or OPENROUTER_API_KEY"]
    CHOICE -->|"--backend=subscription<br/>(Opt-in · High ToS Ban Risk)"| SUB["MODEL-9: Drive Local agy over ACP<br/>Gravity GatedHost + OS Sandbox"]
    API --> LOOP["Single-Process Gravity Runtime<br/>(Default: gemini-4-argon · /fast · fail-closed /zdr)"]
    GW --> LOOP
    SUB --> WARN["Warning: Difficult to detect, but likely to<br/>trigger Google account ban under current policy"]
    WARN --> LOOP
```

Full component diagrams, context compaction mechanics, and durability invariants are documented in **[`docs/architecture.md`](docs/architecture.md)** and **[`docs/security-model.md`](docs/security-model.md)**.

---

## Install & quick start

Requires **Go 1.26.11+** (macOS Apple Silicon or Linux; Windows via WSL2).

```bash
# Install directly via Go
go install github.com/fledgeling-co/gravity/cmd/gty@latest

# Or clone and build a stripped 14 MiB static binary locally
git clone https://github.com/fledgeling-co/gravity.git
cd gravity
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=0.2.0" -o ~/.local/bin/gty ./cmd/gty
gty --version
# gty 0.2.0

# Optional: install shell completions (bash, zsh, or fish)
gty completions zsh > "${fpath[1]}/_gty"
# gty completions bash / gty completions fish

# Check for or install SHA-256 verified releases
gty update --check
gty update
```

Signed, Apple-notarized, and stapled macOS `.dmg` builds are produced with [`scripts/make-macos-dmg.sh`](scripts/make-macos-dmg.sh) and verified with [`scripts/release-check.sh`](scripts/release-check.sh) (`spctl --assess`, `xcrun stapler validate`, SPDX-2.3 SBOM, and SHA-256 checksums).

### Configure auth, default model & gateways

Gravity's built-in default model is **`gemini-4-argon`** (`model.DefaultModelID`), alongside `gemini-4-carbon`, `gemini-4-neon`, `gemini-4-hydrogen`, dynamic catalog discovery, and OpenAI-compatible/OpenRouter gateway models.

```bash
# Option 1: Direct Gemini API (recommended)
export GEMINI_API_KEY="your-key"
# or store securely in your OS keychain (never written to config files):
gty auth login --backend=api-key

# Option 2: OpenRouter or OpenAI-compatible gateway
export OPENROUTER_API_KEY="your-key"
# or custom gateway:
# export AI_GATEWAY_URL="https://openrouter.ai/api/v1"
# export AI_GATEWAY_API_KEY="your-key"
gty --backend=gateway --model="google/gemini-2.5-pro" -p "summarize this repo"

# Verify sandbox, auth, MCP & terminal (uses 0 tokens)
gty doctor
gty models list
gty tools list
```

---

## Core workflows & CLI reference

### Interactive TUI & headless scripting

```bash
# Interactive inline TUI
gty --backend=api-key                              # launch TUI in current directory
gty --backend=api-key "fix failing tests"          # positional prompt pre-seeded into TUI
gty --backend=api-key -i "refactor auth"           # explicit interactive seed (-i / --prompt-interactive)
gty -c                                             # continue most recent session in cwd
gty -r                                             # open searchable /resume picker (or -r <id|title>)
gty --theme=light --fast                           # theme override & low-latency routing
gty --zdr --backend=api-key                        # enforce Zero Data Retention (fail-closed ZDR_UNAVAILABLE)
gty --screen-reader --backend=api-key              # linear append-only accessible transcript

# Headless & CI automation (typed exit codes: 0 done, 1 err, 2 usage, 3 unverified, 5 approval, 6 budget, 7 stalled, 130 interrupt)
gty --backend=api-key -p "fix tests" --permission=auto --max-turns=20 --max-budget-usd=1.00
gty --backend=api-key -p "audit pkg/" --output-format=json --json-schema=./schema.json
gty --backend=api-key -p "fix bug" --output-format=stream-json
cat turns.jsonl | gty --backend=api-key -p "" --input-format=stream-json --output-format=stream-json
gty -p "review" --allowed-tools=view_file,grep_search --append-system-prompt="be concise"
gty -p "fix bug" --permission=auto --review        # read-only diff review pass after passing check
gty -p "hard fix" --attempts=3 --attempts-models=gemini-4-argon,gemini-4-carbon
gty --format=json tools list                       # --format=json|yaml|table|value|csv|none (before or after subcommands)
```

### Worktrees, multi-directory workspaces & `/diff`

```bash
gty -w feature-x --backend=api-key                 # launch inside an isolated managed git worktree (.worktreeinclude supported)
gty -w hotfix --worktree-ref=main -p "patch bug"   # branch new worktree from a specific git ref
gty worktree list | remove <name> | prune          # inspect and clean up managed session worktrees
gty --add-dir ../shared-lib --add-dir ../proto     # grant Seatbelt/bwrap + /rewind access to companion directories
# Inside the TUI: /diff (scrollable uncommitted diff with draft-only 'c' commit) and /add-dir <path>
```

### Detached background sessions & `/agents` inbox

```bash
gty --backend=api-key --bg -p "run full suite"     # opt-in detached background supervisor (0 idle daemon procs when unused)
gty agents                                         # Active/Settled sessions & nested subagent inbox dashboard (or /agents / ← in TUI)
gty attach <id>                                    # attach interactively to a running detached session
gty logs <id>                                      # stream redacted logs from a detached session
gty queue <id> "also check lint"                   # enqueue a follow-up prompt on a detached session
gty stop <id>                                      # stop a detached session cleanly
```

### MCP, plugins, skills & cross-harness migration

```bash
# MCP v2 (lazy stdio + HTTP/SSE, OAuth 2.1 PKCE in keyring, SHA-256 opt-in project .mcp.json trust)
gty mcp list | get <name> | status | doctor
gty mcp add <name> --stdio=<cmd> [args...]         # or --http=<url>, --scope=user|project, or gty mcp add-json <name> '<json>'
gty mcp enable <name> | disable <name> | remove <name>
gty mcp login <name> | logout <name>               # OAuth 2.1 PKCE stored in OS keyring
gty mcp import [--apply]                           # preview/import sanitized MCP definitions (never copies secrets)
gty mcp reset-project-choices                      # revoke SHA-256 trust decisions for repo .mcp.json servers

# Plugins, marketplaces, skills & migration (also managed via 4-tab /plugins modal in TUI)
gty marketplace add <repo-url> | list | update | changelog <name> | auto-update | remove <name>
gty plugin search <q> | install <name>@<mkt> | list | details <name> | changelog <name> | validate | doctor | update | uninstall <name>
gty skills list | search <q> | info <name> | install <name> | enable <name> | disable <name>
gty migrate agy | claude | codex                   # dry-run preview of instructions, skills & MCPs
gty migrate claude --apply                         # apply with timestamped .bak backups (0 secrets copied)
```

### Persistent memory, repo `/init`, sessions & ACP

```bash
# Memory & repo instructions
gty memory list | view <slug> | add [--global|--project] <slug> "<content>" | recall <q> | forget <slug> | toggle
gty init                                           # analyze repo and preview draft AGENTS.md or GEMINI.md before writing

# Sessions (schema v2, FTS search, redacted export, zip-slip guarded import)
gty sessions list | describe <id> | search <query> | resume <id> | fork <id>
gty sessions export <id> --out=session.md          # or .zip (secrets redacted)
gty sessions import session.zip                    # zip-slip validated import
gty sessions archive <id> | unarchive <id> | delete <id>

# Stateful stdio ACP server (editors, T3 Code, Harbor)
gty acp --backend=api-key --permission=auto
```

### Native Gemini API tools (requires billing-enabled `api-key` account)

```bash
gty research "compare Go 1.26 GC changes" [--max] [--timeout=90m]  # resumable Deep Research
gty analyze architecture.png "list the trust boundaries"           # image / PDF / audio / video
gty image "minimalist dark blueprint" --out=diagram.png            # image generation
gty files list | delete <name>                                     # Gemini Files API
gty tts "summary" --out=clip.wav                                   # text-to-speech (plus music, video, transcribe)
```

Run `gty help` for 6-section man-page help across all **35 subcommand groups** (`sessions`, `models`, `auth`, `config`, `mcp`, `plugin`, `marketplace`, `skills`, `tools`, `policy`, `migrate`, `acp`, `eval`, `usage`, `research`, `image`, `tts`, `music`, `video`, `analyze`, `transcribe`, `files`, `agent`, `worktree`, `memory`, `init`, `completions`, `update`, `attach`, `logs`, `stop`, `queue`, `agents`, `info`, `doctor`).

---

## Interactive TUI features & slash commands

Gravity's inline non-alt-screen Bubble Tea TUI preserves native terminal scrollback and copy/paste while providing **49 built-in slash commands**:

- **Composer v2 (`TUI-20..24`, `PERF-10`):** Cursor-aware mid-prompt `/` completion for commands and multiple skills (`SKILL.md` + `plugin:skill`), pre-indexed `@file` / `@@file` workspace completion (**202 µs p95** over 10k files), sandboxed `!cmd` (model-visible) and `!!cmd` (local-only) shell escapes, `0600` redacted history with `Ctrl+R` reverse search, `Ctrl+G` external `$EDITOR`, `Ctrl+O` tool receipt expansion, scrollable popup, and non-blocking toasts.
- **Live turn control (`TUI-25..28`):** `Enter` queues follow-up prompts in FIFO order while streaming; `Alt+Enter` or `/steer` redirects the active turn after the current tool batch; `/btw <q>` answers a read-only side question without interrupting the active turn; DECSET 1004 suppresses notifications while focused; persistent context/cost statusline with optional user-only sandboxed `ui.statusline_command`.
- **Multimodal `MM-1`, `/voice`, `/vim` & automation (`TUI-30..32`, `EXT-14`):** Inline PNG/JPEG/WebP/PDF paste/drop and `Ctrl+V` clipboard chips; opt-in `/voice` (`F5`, `voice.enabled=true`); `/vim` modal composer (`ui.key_mode=vim`) + opt-in ghost suggestions (`ui.prompt_suggestions=true`); opt-in sandboxed `code_mode_exec` (`codemode.enabled=true`); and session-scoped bounded `/schedule` (`list|add|pause|resume|stop`, `schedule.max_iterations`).

| Category | Built-in Slash Commands (49 total) |
|---|---|
| **Sessions & History** | `/rename`, `/resume`, `/fork`, `/export`, `/rewind`, `/compact`, `/clear`, `/quit` |
| **Live Turn & Agents** | `/steer`, `/btw`, `/plan`, `/jobs`, `/agents`, `/schedule` |
| **Models, Modes & Routing** | `/model`, `/mode`, `/think`, `/fast`, `/zdr`, `/account`, `/login`, `/usage`, `/cost` |
| **Workspace, Git & Memory** | `/diff`, `/add-dir`, `/memory`, `/init` |
| **MCP, Plugins & Skills** | `/mcp`, `/plugins`, `/skills`, `/marketplaces` |
| **Composer, Inspection & UI** | `/vim`, `/voice`, `/context`, `/copy`, `/theme`, `/status`, `/doctor`, `/policy`, `/permissions`, `/hooks`, `/help` |
| **Native Gemini Media** | `/research`, `/image`, `/analyze`, `/files`, `/tts`, `/video`, `/transcribe` |

Key opt-in settings (`gty config set <key> <value>`; see [`docs/config.md`](docs/config.md) for full schema and repo-narrowing rules):
- `lsp.enabled` (default `true`) — lazy sandboxed multi-language `LSPPool` + `lsp_query`
- `memory.enabled` (default `true`), `memory.auto_save` (default `false`)
- `context.auto_compact` (`true`), `context.compact_threshold_pct` (`80`), `context.working_view_tokens` (`128000`)
- `test_output.collapse_passing` (`true`) — collapse verbose passing test logs with redacted artifact links
- `auth.auto_resume_on_reset` (`false`) — cancellable wait-and-resume on rate-limit resets
- `ui.statusline_command` (`""`, user-only), `ui.key_mode` (`default` \| `vim`), `ui.prompt_suggestions` (`false`), `ui.set_window_title` (`true`)
- `voice.enabled` (`false`), `codemode.enabled` (`false`), `schedule.max_iterations` (`10`), `media.max_attachment_mb` (`20`)
- `skills.discover_other_harnesses` (`false`), `skills.extra_dirs` (`""`, user-only)

---

## Verification & quality gates

Run `./scripts/gate.sh` to reproduce the full canonical verification suite locally (or `./scripts/gate.sh --quick` offline):

- **Static analysis & formatting:** `gofmt`, `go vet ./...`, `staticcheck@v0.8.2 ./...` (**0 warnings**)
- **Race-checked unit & compiled-binary E2E tests:** `go test -race -count=1 -p 4 ./...` across **49/49 Go packages**, including **12/12 `TestBinaryV2_*`** compiled-binary E2E tests and live macOS `sandbox-exec` kernel escape tests
- **Vulnerability scan:** `govulncheck ./...` on Go **`1.26.11`** (**0 vulnerabilities**)
- **Requirements & docs gates:** `scripts/prd-gate.sh` (**211/211** v1.0), `scripts/prd-v2-gate.sh` (**44/44** v2.0 file-and-test verified, **255/255** total in [`docs/traceability.md`](docs/traceability.md)), and `scripts/docs-check.sh`
- **Performance & real-PTY visual gates:** `scripts/perf-check.sh` (all 8 budgets `PERF-1..7, 10` green) and `scripts/tui-shots/run.sh` (**51/51** deterministic real-PTY TUI scenarios)

---

## What Gravity refuses to do

- **Never touches git unasked (`GIT-1..4`):** read-only git inspection is allowed; commits happen only when explicitly asked (or confirmed from the draft-only `/diff` commit prompt); force-push, hard reset, branch deletion, and rebase always require approval (`POL-4`).
- **Never leaks secrets (`WS-6`, `SEC-1`, `SEC-2`, `CFG-5`):** secret-shaped values are refused in config files and `mcp.json`, never copied by `gty migrate` / `gty mcp import`, and redacted across `.env` reads, `grep`, shell output (with post-command workspace rescan), memory, session logs/exports, diagnostic logs, and `gty doctor --bundle`.
- **Never runs commands unconfined silently (`SBX-1..6`):** shell commands, `!cmd` escapes, stdio MCP servers, plugin hooks, LSP servers, and `code_mode_exec` run inside Seatbelt or `bubblewrap` by default. Without a working sandbox, commands fail closed unless `--no-sandbox` or `--host-is-sandboxed` is passed explicitly.
- **Never auto-trusts repo MCP servers or loosens user policies (`POL-1`, `MCP-3`, `CFG-3`):** repository `.mcp.json` / `.gravity/mcp.json` servers are ignored until explicitly opted in per server with SHA-256 content-hash pinning (invalidated on any change); repo policies and sensitive config keys can only narrow user settings, never widen them.
- **Never swaps backends silently (`AUTH-11`) or silently violates ZDR (`MODEL-14`):** subscription refusals never cross quietly onto a metered API key; failover follows only an explicit user-declared chain (`gty auth failover`); `--zdr` / `/zdr` fails closed with `ZDR_UNAVAILABLE` whenever Zero Data Retention cannot be enforced.
- **Never phones home (`SEC-4`):** telemetry is strictly off by default. See [`docs/privacy.md`](docs/privacy.md).

---

## Documentation & interactive visuals

| Document | What it covers |
|---|---|
| **[`CHANGELOG.md`](CHANGELOG.md)** | Full release notes for `v0.2.0` (all PRD v2 capabilities & 11 live-testing fixes) and `v0.1.0-rc1` / `rc2` |
| **[`docs/architecture.md`](docs/architecture.md)** | Single-process Go design, agent loop, context masking/compaction, edit engine, session durability, Mermaid flows |
| **[`docs/comparisons.md`](docs/comparisons.md)** | Measured `v0.2.0` comparisons vs `agy`, Claude Code, Codex CLI, Grok Build, OpenCode CLI & T3 Code + API test plan |
| **[`docs/security-model.md`](docs/security-model.md)** | Kernel sandboxing (Seatbelt/bwrap), loopback allowlist proxy, `.env` redaction, policy engine, injection provenance |
| **[`docs/gravity-vs-agy-improvements.md`](docs/gravity-vs-agy-improvements.md)** | 28 prioritized, AI-effort-sized improvements over `agy` |
| **[`docs/privacy.md`](docs/privacy.md)** | Every network destination, local state file/permission, and full purge instructions |
| **[`docs/protocol.md`](docs/protocol.md)** | Frozen `json`, `stream-json`, ACP, and lifecycle hook schemas |
| **[`docs/config.md`](docs/config.md)** & **[`docs/errors.md`](docs/errors.md)** | Settings precedence, named configurations, v2 settings schema, and CI-audited AIP-193 error catalogue |
| **[`docs/credits.md`](docs/credits.md)** | Gemini API billing, AI Pro/Ultra monthly credits, and quota visibility |
| **[`docs/prd.md`](docs/prd.md)**, **[`docs/PRD-v2.md`](docs/PRD-v2.md)** & **[`docs/traceability.md`](docs/traceability.md)** | Full v1.0 & v2.0 technical PRDs and 255/255 (211 v1.0 + 44 v2.0) requirement-to-test traceability |
| **[`STATUS.html`](STATUS.html)** & **[`docs/visualizations/`](docs/visualizations/)** | Project release status report + single-file HTML/SVG charts: [Idle Memory](docs/visualizations/cli-idle-memory.html) · [Binary & Startup](docs/visualizations/cli-binary-startup.html) · [Architecture](docs/visualizations/gravity-architecture.html) |
| **[`SECURITY.md`](SECURITY.md)** & **[`CONTRIBUTING.md`](CONTRIBUTING.md)** | Vulnerability reporting and contributor verification gates (`./scripts/gate.sh`, `go test -race`, `staticcheck`, `govulncheck`, `perf-check.sh`) |

---

## Licence & non-affiliation

Licensed under the **Apache License 2.0** (see [`LICENSE`](LICENSE)), copyright Luke Rhodes.

Gravity is an independent open-source project. It is **not** affiliated with, endorsed by, or sponsored by Google LLC. "Gemini", "Antigravity", and "Google" are trademarks of Google LLC and are used strictly to describe interoperation. Gravity ships no Google credentials and no Google source code or prompts.

[GitHub](https://github.com/lprhodes) · [X](https://x.com/lp_rhodes) · [LinkedIn](https://www.linkedin.com/in/lukerhodes/)
