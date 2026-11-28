# Comparing Gravity Against `agy`, Claude Code, Codex, Grok & Peer CLIs

Gravity was built for one practical reason: **to provide a Claude Code–caliber terminal workflow for Gemini models until Google's `agy` catches up** — fast cold start, tiny idle footprint, kernel sandboxing by default, transparent permissions, and deterministic headless automation.

---

## 1. Idle memory & process footprint

<p align="center">
  <a href="visualizations/cli-idle-memory.html">
    <img src="../assets/cli-idle-memory.png" alt="Idle TUI core RSS comparison across Gravity, Claude Code, Grok Build, agy, and Codex" width="100%" />
  </a>
</p>

<sub>Interactive single-file HTML with accessible data table: <a href="visualizations/cli-idle-memory.html"><code>docs/visualizations/cli-idle-memory.html</code></a></sub>

### Measured process breakdown (`macOS arm64`, idle TUI, no prompt sent)

| Harness | Core / Process-Tree RSS | Processes | What accounts for the footprint |
|---|---:|---:|---|
| **Gravity (`gty 0.1.0-rc1`)** | **17.3 MB** | **1** | Single Go binary; lazy stdio MCP (0 children at idle), lazy `goldmark`+`lipgloss`, `GOMEMLIMIT=256MiB` |
| Claude Code `2.1.330` | 247 MB | 1 | Native TS runtime; MCP routed over a single HTTP router |
| Grok Build `1.0.89` | 268 MB | 2 | Rust CLI + companion helper process |
| `agy 1.5.14` (core only) | 341 MB | 1 | Go binary with heavy eager imports (`glamour`, bundled browser/analytics components) |
| Codex `0.169.1` | 516 MB | 7 | TUI (148 MB) + `app-server` (275 MB) + daemon (72 MB) + git marketplace fetchers |
| `agy 1.5.14` (with 18 MCPs) | **2,652 MB** | **23** | Core 341 MB + 22 eagerly spawned Node/`npx` stdio MCP child processes at launch |

> **Why this matters:** A minimal idle Go 1.26 program measures ~9.2 MB RSS (and `fzf` holding 10,000 items idles at 8.0 MB). `agy`'s 341 MB core and 2.65 GB MCP footprint come from eager initialization and eager child spawning, not from Go itself.

---

## 2. Binary size & cold startup latency

<p align="center">
  <a href="visualizations/cli-binary-startup.html">
    <img src="../assets/cli-binary-startup.png" alt="Binary size comparison across Gravity, Grok Build, agy, Codex, and Claude Code" width="100%" />
  </a>
</p>

<sub>Interactive single-file HTML: <a href="visualizations/cli-binary-startup.html"><code>docs/visualizations/cli-binary-startup.html</code></a></sub>

| Harness | Language | Binary Size | `--version` (median) | `--version` Peak RSS | Launch to Frame 1 |
|---|---|---:|---:|---:|---:|
| **Gravity (`gty 0.1.0-rc1`)** | **Go 1.26** | **10 MB** | **6.35 ms** | **14.0 MB** | **43.8 ms** |
| Grok Build `1.0.89` | Rust | 182 MB | 11 ms | 20.4 MB | — |
| Codex `0.169.1` | Rust | 268 MB | 11 ms | 19.2 MB | — |
| Claude Code `2.1.330` | TS (native) | 347 MB | 13 ms | 26.1 MB | — |
| `agy 1.5.14` | Go 1.26 | 219 MB | 59 ms | 123.5 MB | — |
| `cursor-agent 2026.10.01` | TS (launcher) | n/a | 240 ms | 187.3 MB | — |

Additional live Gravity runtime budgets gated in CI (`scripts/perf-check.sh` + Go perf tests):
- **100-turn active session live heap (`PERF-4`):** `10.53 MiB` (budget `≤ 150 MiB`)
- **3 concurrent goroutine subagents (`PERF-5`):** `0.00 MiB/subagent`, `0` extra OS processes (budget `≤ 10 MiB`, `0` procs)
- **Streaming keystroke-to-screen latency (`PERF-6`):** `0.38 ms p50` / `0.84 ms p95` (budget `≤ 50 ms p95`)

---

## 3. Feature & safety comparison matrix

| Area | Gravity (`gty`) | `agy` (`1.5.18`) | Claude Code | Codex | Grok Build | Gemini CLI |
|---|---|---|---|---|---|---|
| Primary model focus | Gemini 4 (provider-neutral interface) | Gemini 4 (first-party) | Claude | OpenAI / GPT | Grok | Gemini (enterprise-only since Jun 2026) |
| Default OS sandbox | **Seatbelt / bwrap (fail-closed)** | Model review / regex | Opt-in `/sandbox` | Seatbelt / bwrap | Opt-in Landlock/Seatbelt | Opt-in container |
| Sandboxed stdio MCP & hooks | **Yes (`SBX-6`)** | No | No | Partial | No | No |
| Loopback network allowlist proxy | **Yes (OS net off)** | No | Configurable | Yes | Partial | No |
| Lazy stdio MCP + idle reaping | **Yes (10m default)** | Eager at launch | Router / per-server | Per-server | Per-server | Eager |
| Deferred MCP tool search (>20 tools) | **Yes (`tool_search`)** | Native / lazy | Tool search | Native | Native | No |
| Headless policy & typed exit codes | **Yes (`0..7, 130`)** | Silent auto-deny | Yes | Yes | Yes | Basic |
| Unified `.env` redaction + key-preserving edits | **Yes (`WS-6`)** | Path warnings | Deny / hooks | Sandbox | Basic | Basic |
| Untrusted repo MCP refusal | **Yes (automatic)** | Trust prompt | Trust prompt | Trust prompt | Trust prompt | Trust prompt |
| File + conversation `/rewind` | **Yes (perms preserved)** | Chat rewind | Checkpoints | Git / undo | Chat only | Checkpoints |
| Verification completion gate | **Yes (`done` vs `done_unverified`)** | Self-report | Hooks | Hooks | Self-report | Next-speaker |
| Stateful stdio ACP server | **Yes (`gty acp`)** | Yes (`agy acp`) | Via adapters | Via adapters | Yes | No |
| Native Gemini Deep Research / `analyze` | **Yes (90m resumable)** | No | No | No | No | No |
| Privacy manifest + telemetry off by default | **Yes (`docs/privacy.md`)** | Side analytics traffic | Configurable | Configurable | Configurable | Configurable |
| Open-source licence | **Apache-2.0** | Closed | Closed | Apache-2.0 | Closed | Apache-2.0 |

For a prioritized, AI-effort-sized list of **28 specific engineering improvements** over `agy`, see **[`docs/gravity-vs-agy-improvements.md`](gravity-vs-agy-improvements.md)**.

---

## 4. Real-world testing & benchmark plan (starting 28 November 2026)

### Why subscription testing was held back
Google's current enforcement policies against third-party harnesses carry a real account-ban risk — even when driving `agy` over ACP (`MODEL-9`) makes detection difficult at the request level. Because of that risk, Gravity **has not been subjected to sustained real-world usage or large benchmark sweeps on a live Google Gemini subscription account**.

### What is verified today vs what starts from 28 November 2026
- **Verified today:**
  - Full automated suite (`43/43` Go packages under `-race`, `0` `staticcheck` warnings, `211/211` PRD traceability checks, `40/40` interactive PTY visual scenarios, live macOS `sandbox-exec` kernel escape tests, and all 7 live performance budgets).
  - Bounded live smoke tests on direct Gemini API (`--backend=api-key`) across coding/Seatbelt edits, stateful multi-turn `gty acp`, stateful `--screen-reader`, `--attempts`, `--review`, `gty analyze`, `gty image`, `gty files`, and Deep Research Interactions API job creation.
- **Starting shortly (from 28 November 2026) on the direct Gemini API (`--backend=api-key`):**
  - Sustained day-to-day engineering use on direct Gemini API billing (zero subscription ToS risk).
  - Paired, effort-matched, held-out benchmark sweeps (`pass^3` with 95% paired confidence intervals via `gty eval run` / `report --compare`) comparing Gravity against `mini-swe-agent` and baseline reference scores on multi-file coding suites and Terminal-Bench via Harbor (`eval/harbor/gravity-acp.json`).
  - Long-horizon context ablation measuring implicit prompt-cache hit rates and cost per accepted task under Gravity's batched masking and 128k structured compaction.
