<p align="center">
  <img src="assets/banner.png" alt="Gravity: a dark slate orbital icon beside the serif wordmark Gravity, with the line: A fast Go coding agent for Gemini. 10 MiB binary · 17 MiB idle · OS sandboxed · Apache-2.0" width="100%" />
</p>

<p align="center"><strong>A Claude Code replacement for Gemini, until Google's <code>agy</code> catches up.</strong><br />
Single-binary Go coding agent built by <a href="https://github.com/lprhodes">Luke Rhodes</a> — inline Bubble Tea TUI, scriptable headless runtime, kernel sandbox, lazy MCP, and ACP server in 14 MiB.</p>

<p align="center">
  <img alt="Go 1.26+" src="https://img.shields.io/badge/Go-1.26+-2E5AA8">
  <img alt="14 MiB binary" src="https://img.shields.io/badge/binary-14%20MiB-1A1D24">
  <img alt="20 MiB idle" src="https://img.shields.io/badge/idle%20RSS-~20%20MiB%20(1%20proc)-1A1D24">
  <img alt="Tests: 49/49 race pkgs" src="https://img.shields.io/badge/race%20tests-49%2F49%20pkgs-2E7D32">
  <img alt="License: Apache-2.0" src="https://img.shields.io/badge/license-Apache--2.0-5A6170">
</p>

> [!WARNING]
> **Account Policy & Testing Status (read before using subscription auth)**
>
> Gravity was built to bring Claude Code's speed, transparency, sandboxing, and ergonomics to Gemini models while Google's `agy` matures.
>
> - **Subscription ban risk:** Using Gravity against a Google Gemini subscription right now — **even though its `MODEL-9` (`agy` ACP) path is difficult to detect** — is **still likely to get your account banned** under Google's current policies on third-party harnesses.
> - **Not yet thoroughly tested on a real Gemini subscription account:** Because of that ban risk, Gravity has not been run through sustained day-to-day testing on a live Google Gemini subscription account beyond bounded protocol and smoke checks.
> - **Direct Gemini API testing starts from 28 November 2026:** Thorough real-world and benchmark testing is starting shortly using the metered **Gemini API (`--backend=api-key`)**. Use `--backend=api-key` or `--backend=gateway` for safe use today.

---

## Why Gravity exists

`agy` is Google's first-party terminal agent for Gemini 4, and Gemini CLI moved to enterprise-only maintenance in June 2026. On a real developer workstation, `agy` is a 219 MB Go binary that starts in 59 ms / 123.5 MB peak RSS, idles at **341 MB** on its own — and **2,652 MB across 23 processes** when 18 stdio MCP servers are configured — while silently auto-denying shell commands in headless mode.

Gravity keeps the same Go + Bubble Tea stack `agy` uses, without the bloat or black-box stops: **14 MiB** stripped binary, **~20 MiB** idle in **1 OS process**, kernel-enforced macOS Seatbelt / Linux `bubblewrap` sandboxing by default, fail-closed policy and secret redaction, and deterministic headless exit codes.

---

## What sets it apart

<br clear="left" />

<img src="assets/icon-speed-256.png" align="left" width="96" alt="Gravity speed and footprint icon" />

### 14 MiB binary, ~20 MiB idle — one OS process

Gravity starts `gty --version` in **~7.1 ms** (**~14.5 MiB** peak RSS), paints its first interactive TUI frame in **~44 ms**, holds **~20 MiB** idle RSS in **1 process** even with 18 MCP servers configured, keeps a 100-turn session under **11 MiB** heap, and sustains **<1 ms p95** streaming keystroke latency. Replacing `glamour` with lazy-initialized `goldmark` + `lipgloss`, starting stdio MCP servers and LSPs on first use, and bounding GC with `GOMEMLIMIT` are gated on every change by [`scripts/perf-check.sh`](scripts/perf-check.sh).

<br clear="left" />

<img src="assets/icon-sandbox-256.png" align="left" width="96" alt="Gravity OS sandbox and security icon" />

### Kernel-sandboxed, redacted, and fail-closed by default

Every shell command, stdio MCP server, plugin hook, and LSP subprocess runs inside **macOS Seatbelt** or **Linux `bubblewrap`** by default: workspace-only writes (`.git/hooks`, `.git/config`, policy, and MCP config write-denied even inside the repo), `~/.ssh`, `~/.aws`, `~/.config/gcloud`, and keychains read-denied, and OS network disabled behind an in-process loopback HTTP/`CONNECT` allowlist proxy. `.env` and secret files stay usable through one shared redaction path with value-preserving key-level edits. If the sandbox cannot start, commands fail closed (`SANDBOX_UNAVAILABLE`) unless explicitly overridden. See [Security Model](docs/security-model.md).

<br clear="left" />

<img src="assets/icon-loop-256.png" align="left" width="96" alt="Gravity verified coding loop icon" />

### Verified loop, cache-stable context, and true `/rewind`

A coding run finishes as `done` only after a real verification command (tests, build, typecheck, or lint — not `echo test ok`) passes after the final edit; otherwise it reports `done_unverified` (exit `3`). A byte-identical system prompt and tool prefix protect Gemini 4's implicit prompt cache; batched observation masking and 128k structured compaction keep long runs lean without losing requirements or failed approaches; and transactional file snapshots power true file + conversation `/rewind` preserving executable permissions. See [Architecture](docs/architecture.md).

<br clear="left" />

<img src="assets/icon-tools-256.png" align="left" width="96" alt="Gravity MCP, ACP and Gemini tools icon" />

### Lazy MCP, stateful ACP, goroutine subagents, and native Gemini tools

Stdio MCP servers spawn lazily on first use and reap when idle; above 20 MCP tools, Gravity switches to deferred `tool_search` + `mcp_invoke` so declared schemas stay compact. `gty acp` exposes a stateful multi-turn ACP stdio server for editors and benchmark harnesses (`harbor`), subagents run as in-process goroutines (`0` extra OS processes, isolated git worktrees for writers), and native Go `gty research` (90m resumable Deep Research), `analyze`, `image`, and `files` share one account and credit model.

<br clear="left" />

---

## How Gravity compares to `agy`, Claude Code, Codex, and Grok

All footprint numbers below were measured on macOS Apple Silicon (November 2026). Full methodology, capability matrix, and the 28-item `agy` engineering diff live in **[`docs/comparisons.md`](docs/comparisons.md)** and **[`docs/gravity-vs-agy-improvements.md`](docs/gravity-vs-agy-improvements.md)**.

<p align="center">
  <a href="docs/visualizations/cli-idle-memory.html">
    <img src="assets/cli-idle-memory.png" alt="Idle TUI core RSS across Gravity (17.3 MB), Claude Code (247 MB), Grok Build (268 MB), agy core (341 MB, or 2,652 MB with 18 eager MCP servers), and Codex (516 MB)" width="100%" />
  </a>
</p>

### Measured footprint (`macOS arm64`)

| CLI Harness | Language | Binary Size | `--version` (median) | Startup Peak RSS | Idle Core RSS | Idle Procs |
|---|---|---:|---:|---:|---:|---:|
| **Gravity (`gty v2.0`)** | **Go 1.26** | **14 MB** | **7.1 ms** | **14.5 MB** | **20.4 MB** | **1** |
| Claude Code `2.1.330` | TS (native) | 347 MB | 13 ms | 26.1 MB | 247 MB | 1 |
| Grok Build `1.0.89` | Rust | 182 MB | 11 ms | 20.4 MB | 268 MB | 2 |
| `agy 1.5.14` | Go 1.26 | 219 MB | 59 ms | 123.5 MB | 341 MB *(2,652 MB w/ 18 MCPs)* | 1 *(23 w/ MCPs)* |
| Codex `0.169.1` | Rust | 268 MB | 11 ms | 19.2 MB | 516 MB | 7 |
| `cursor-agent 2026.10.01` | TS (launcher) | n/a | 240 ms | 187.3 MB | — | n/a |

<sub>Open interactive single-file charts: <a href="docs/visualizations/cli-idle-memory.html">Idle TUI Memory</a> · <a href="docs/visualizations/cli-binary-startup.html">Binary Size &amp; Startup</a></sub>

### Capability & safety comparison

| Capability | Gravity (`gty`) | `agy` (`1.5.18`) | Claude Code | Codex | Grok Build |
|---|---|---|---|---|---|
| Default OS sandbox (shell + MCP + hooks) | **Yes, fail-closed** | Review / regex | Opt-in `/sandbox` | Yes (bwrap/Seatbelt) | Off by default |
| Network off + loopback allowlist proxy | **Yes** | No | Configurable | Yes | Partial |
| Lazy stdio MCP startup + idle reaping | **Yes (1 proc idle)** | Eager (23 procs) | Router / per-server | Per-server | Per-server |
| Headless policy + typed exit codes | **Yes (`0..7, 130`)** | Silent auto-deny | Yes | Yes | Yes |
| Value-preserving `.env` redaction + edits | **Yes (unified path)** | Path checks | Deny / hooks | Sandbox | Basic |
| File + conversation `/rewind` | **Yes (perms-safe)** | Chat only | Checkpoints | Git / undo | Chat only |
| In-process goroutine subagents (`0` procs) | **Yes** | Subprocesses / swarm | Subagents | Workers | Subagents |
| Built-in Gemini Deep Research / `analyze` | **Yes (native Go)** | No | No | No | No |
| Open source licence | **Apache-2.0** | Closed | Closed | Apache-2.0 | Closed |

> **Benchmark honesty:** Paired task-success evaluations on the direct Gemini API (`--backend=api-key`) begin **from 28 November 2026** (starting with held-out multi-repo coding tasks and Terminal-Bench via `gty acp` + Harbor). Gravity ships built-in paired evaluation tooling (`gty eval run` / `report --compare`) and a Harbor ACP manifest (`eval/harbor/gravity-acp.json`), and will publish reproducible held-out numbers once the Gemini API runs complete.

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
    U["User Prompt / Turn 0 Env Snapshot"] --> CTX["Assemble Working View<br/>(Stable Prefix + Batched Masking)"]
    CTX --> LLM["Stream Model Call<br/>(Thought Signatures Preserved)"]
    LLM -->|"Tool Calls"| GATE["Policy Gate + POL-3 Reviewer<br/>+ pre_tool Hooks"]
    GATE -->|"Allowed"| EXEC["Sandboxed Executor<br/>(Seatbelt / bwrap + Redaction)"]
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
    CHOICE -->|"--backend=api-key<br/>(Recommended · Testing from 28 Nov 2026)"| API["Direct Gemini API<br/>generativelanguage.googleapis.com"]
    CHOICE -->|"--backend=gateway<br/>(Recommended for Evals)"| GW["OpenAI-Compatible Gateway<br/>AI_GATEWAY_URL"]
    CHOICE -->|"--backend=subscription<br/>(Opt-in · High ToS Ban Risk)"| SUB["MODEL-9: Drive Local agy over ACP<br/>Gravity GatedHost + OS Sandbox"]
    API --> LOOP["Single-Process Gravity Runtime"]
    GW --> LOOP
    SUB --> WARN["Warning: Difficult to detect, but likely to<br/>trigger Google account ban under current policy"]
    WARN --> LOOP
```

Full component diagrams, context compaction mechanics, and durability invariants are documented in **[`docs/architecture.md`](docs/architecture.md)** and **[`docs/security-model.md`](docs/security-model.md)**.

---

## Install & quick start

Requires **Go 1.26+** (macOS Apple Silicon or Linux; Windows via WSL2).

```bash
# Install directly via Go
go install github.com/fledgeling-co/gravity/cmd/gty@latest

# Or clone and build a stripped 14 MiB binary locally
git clone https://github.com/fledgeling-co/gravity.git
cd gravity
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=0.2.0-rc1" -o ~/.local/bin/gty ./cmd/gty
gty --version
```

Signed, Apple-notarized, and stapled macOS `.dmg` builds are produced with [`scripts/make-macos-dmg.sh`](scripts/make-macos-dmg.sh) and verified with [`scripts/release-check.sh`](scripts/release-check.sh) (`spctl --assess`, `xcrun stapler validate`, SPDX-2.3 SBOM, and SHA-256 checksums).

### Configure with a Gemini API key (recommended)

```bash
export GEMINI_API_KEY="your-key"
# or store it in your OS keychain (never written to config files):
gty auth login --backend=api-key

gty doctor                                         # verify sandbox, auth, MCP & terminal (0 tokens)
gty --backend=api-key                              # launch interactive inline TUI (/, @, !cmd, /diff, /mcp, /plugins, /vim, /agents)
gty --backend=api-key "fix tests"                  # start interactive TUI pre-seeded with a prompt
gty --backend=api-key -p "fix tests" --permission=auto
gty --backend=api-key -p "audit pkg/" --output-format=json --json-schema=./schema.json
gty --backend=api-key -p "fix bug" --output-format=stream-json
gty --backend=api-key --bg -p "run full suite"     # opt-in detached background session (0 idle daemon procs)
gty agents                                         # active/settled sessions & nested subagent inbox dashboard
gty -w feature-x --backend=api-key                 # launch inside an isolated managed git worktree
gty acp --backend=api-key --permission=auto        # stateful stdio JSON-RPC 2.0 ACP server
gty --screen-reader --backend=api-key              # linear append-only accessible transcript
```

### Native Gemini API tools (requires billing-enabled `api-key` account)

```bash
gty research "compare Go 1.26 GC changes" [--max] [--timeout=90m]  # resumable Deep Research
gty analyze architecture.png "list the trust boundaries"           # image / PDF / audio / video
gty image "minimalist dark blueprint" --out=diagram.png            # image generation
gty files list | delete <name>                                     # Gemini Files API
gty tts "summary" --out=clip.wav                                   # lazy CLI bridge when installed
```

Run `gty help` for 6-section man-page help across all **35 subcommand groups** (`sessions`, `models`, `mcp`, `policy`, `config`, `auth`, `usage`, `eval`, `plugin`, `marketplace`, `skills`, `tools`, `acp`, `migrate`, `worktree`, `memory`, `init`, `completions`, `update`, `attach`, `logs`, `stop`, `queue`, `agents`, `research`, `analyze`, `image`, `files`, `agent`, `info`, `doctor`, and more).

### v2.0 interactive & scripting highlights

- **Composer v2 & inline media (`TUI-20..24`, `MM-1`, `TUI-30`, `TUI-32`):** sub-20ms cursor-aware `/` (commands + multi-skill) and `@`/`@@` workspace completion, sandboxed `!cmd`/`!!cmd` shell escape, `Ctrl+R` history search, `Ctrl+G` external `$EDITOR`, inline PNG/JPEG/WebP/PDF paste & on-demand `Ctrl+V` clipboard chips, `/vim` modal editing, and opt-in `/voice` (`F5`, `voice.enabled=true`) + opt-in ghost suggestions (`ui.prompt_suggestions=true`).
- **Live turn control & session workflows (`TUI-25..29`, `SESS-7..10`, `TUI-31`):** `Alt+Enter`/`/steer` mid-turn steering + FIFO follow-up queue, isolated read-only `/btw` side queries, `/resume` picker (`-c`/`-r`), `/fork --pick`, redacted `/export` & guarded `import`, interactive `/diff` viewer, opt-in `--bg` detached sessions (`attach`/`logs`/`stop`/`queue`), and the `/agents` / `gty agents` inbox dashboard (`←` on empty idle prompt).
- **MCP v2, LSP, AST policy, memory & automation (`MCP-1..4`, `EXT-10..14`, `EDIT-11..12`, `CTX-10..12`, `POL-7`, `MEM-1..2`, `MODEL-14`, `CLI-9..10`):** HTTP/SSE MCP + OAuth 2.1 PKCE + content-hashed project `.mcp.json` trust + `/mcp` & 4-tab `/plugins` modals, lazy sandboxed multi-language LSP + `lsp_query`, nested `AGENTS.md` user-turn discovery, POSIX AST compound-command policy, persistent `/memory` & preview-first `/init`, OpenRouter/OpenAI-compat gateway + fail-closed `/zdr` + `/fast` + auto-resume, opt-in sandboxed `code_mode_exec` (`codemode.enabled=true`), session `/schedule`, shell `completions`, and checksum-verified `gty update`.

---

## What Gravity refuses to do

- **Never touches git unasked (`GIT-1..4`):** read-only git inspection is allowed; commits happen only when explicitly asked or via `/commit`; force-push, hard reset, branch deletion, and rebase always require approval (`POL-4`).
- **Never leaks secrets (`WS-6`, `SEC-1`, `SEC-2`, `CFG-5`):** secret-shaped values are refused in config files and redacted across `.env` reads, `grep`, shell output (with post-command workspace rescan), session logs, diagnostic logs, and `gty doctor --bundle`.
- **Never runs commands unconfined silently (`SBX-1..6`):** shell commands, stdio MCP servers, plugin hooks, and LSP servers run inside Seatbelt or `bubblewrap` by default. Without a working sandbox, commands fail closed unless `--no-sandbox` or `--host-is-sandboxed` is passed explicitly.
- **Never trusts repo-supplied MCP servers or loosens user policies (`POL-1`):** `.gravity/mcp.json` is ignored automatically; repo policies can only narrow user policies; negative repo budget overrides cannot disable positive user spend ceilings.
- **Never swaps backends silently (`AUTH-11`):** subscription refusals never cross quietly onto a metered API key; failover follows only an explicit user-declared chain (`gty auth failover`).
- **Never phones home (`SEC-4`):** telemetry is strictly off by default. See [`docs/privacy.md`](docs/privacy.md).

---

## Documentation & interactive visuals

| Document | What it covers |
|---|---|
| **[`docs/architecture.md`](docs/architecture.md)** | Single-process Go design, agent loop, context masking/compaction, edit engine, session durability, Mermaid flows |
| **[`docs/comparisons.md`](docs/comparisons.md)** | Measured `v0.2.0-rc1` comparisons vs `agy`, Claude Code, Codex CLI, Grok Build, OpenCode CLI & T3 Code + API test plan |
| **[`docs/security-model.md`](docs/security-model.md)** | Kernel sandboxing (Seatbelt/bwrap), loopback allowlist proxy, `.env` redaction, policy engine, injection provenance |
| **[`docs/gravity-vs-agy-improvements.md`](docs/gravity-vs-agy-improvements.md)** | 28 prioritized, AI-effort-sized improvements over `agy` |
| **[`docs/privacy.md`](docs/privacy.md)** | Every network destination, local state file/permission, and full purge instructions |
| **[`docs/protocol.md`](docs/protocol.md)** | Frozen `json`, `stream-json`, ACP, and lifecycle hook schemas |
| **[`docs/config.md`](docs/config.md)** & **[`docs/errors.md`](docs/errors.md)** | Settings precedence, named configurations, and CI-audited AIP-193 error catalogue |
| **[`docs/credits.md`](docs/credits.md)** | Gemini API billing, AI Pro/Ultra monthly credits, and quota visibility |
| **[`docs/prd.md`](docs/prd.md)**, **[`docs/PRD-v2.md`](docs/PRD-v2.md)** & **[`docs/traceability.md`](docs/traceability.md)** | Full v1.0 & v2.0 technical PRDs and 255/255 (211 v1.0 + 44 v2.0) requirement-to-test traceability |
| **[`docs/visualizations/`](docs/visualizations/)** | Single-file editorial HTML/SVG charts: [Idle Memory](docs/visualizations/cli-idle-memory.html) · [Binary & Startup](docs/visualizations/cli-binary-startup.html) · [Architecture](docs/visualizations/gravity-architecture.html) |
| **[`SECURITY.md`](SECURITY.md)** & **[`CONTRIBUTING.md`](CONTRIBUTING.md)** | Vulnerability reporting and contributor verification gates (`go test -race`, `staticcheck`, `perf-check.sh`) |

---

## Licence & non-affiliation

Licensed under the **Apache License 2.0** (see [`LICENSE`](LICENSE)), copyright Luke Rhodes.

Gravity is an independent open-source project. It is **not** affiliated with, endorsed by, or sponsored by Google LLC. "Gemini", "Antigravity", and "Google" are trademarks of Google LLC and are used strictly to describe interoperation. Gravity ships no Google credentials and no Google source code or prompts.

[GitHub](https://github.com/lprhodes) · [X](https://x.com/lp_rhodes) · [LinkedIn](https://www.linkedin.com/in/lukerhodes/)
