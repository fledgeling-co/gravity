# Gravity Architecture

Gravity (`gty`) is designed around one guiding constraint: **footprint and reliability follow architecture, not language**. Both `agy` and Gravity are written in Go with Bubble Tea, yet Gravity ships as a **10 MiB** binary that idles at **17.3 MiB RSS in 1 OS process** while enforcing kernel sandboxing, cache-stable context management, and crash-durable sessions.

<p align="center">
  <a href="visualizations/gravity-architecture.html">
    <img src="../assets/gravity-architecture.png" alt="Gravity single-process architecture diagram" width="100%" />
  </a>
</p>

<sub>Interactive single-file HTML version: <a href="visualizations/gravity-architecture.html"><code>docs/visualizations/gravity-architecture.html</code></a></sub>

---

## 1. Process model

Gravity runs as **one OS process** at idle (`PERF-3`: `17.3 MiB RSS`, `1 proc`).

- **In-process goroutines:** the TUI render loop, agent loop, background shell output readers, HTTP loopback allowlist proxy, and all subagents (`explore`, `review`, `worker` — `0.00 MiB`/subagent delta, `0` extra OS processes).
- **On-demand child processes only:**
  1. Sandboxed `run_command` executions (each in its own process group so `Esc` or exit leaves zero orphans).
  2. Lazy stdio MCP servers, spawned on first tool invocation and reaped after a configurable idle timeout (default 10m).
  3. Bounded, sandboxed lifecycle hooks (`pre_tool`, `post_tool`, `user_prompt`, `stop`) and optional configured LSP diagnostics servers.
  4. Optional `agy acp --stdio` child when explicitly using the opt-in `MODEL-9` subscription bridge.

---

## 2. Package map

```text
cmd/gty                  CLI entry point, TopFlags parser, 35 subcommand groups, TUI/headless/ACP/bg wiring
internal/runtime         Agent loop, executor, compaction, POL-3 reviewer, steer/btw, structured & stream-json drivers
internal/loop            Deterministic next-speaker check, 3-layer loop/stall detector, budgets
internal/ctx             Byte-stable prefix builder, nested AGENTS.md tracker, batched masking, 128k compaction, test filter
internal/model           Canonical generateContent transport (incl. InlineData), dynamic catalog, OpenRouter/OpenAI-compat, ZDR
internal/account         Account persistence, failover chain, spend ceilings, cancellable rate-limit auto-resume
internal/edit            Transactional edit engine (read-before-write, hash guard, 2-rung repair, syntax, lazy multi-lang LSPPool & lsp_query)
internal/sandbox         macOS Seatbelt profiles, Linux bubblewrap/Landlock wrappers, extra-dir widening, loopback HTTP/CONNECT proxy
internal/policy          Deny-wins policy merge, permission modes, full POSIX AST compound-command evaluator (POL-7)
internal/workspace       Symlink-safe primary & MultiWorkspace (--add-dir) resolution, .gitignore/.gravityignore, secret redactor/rehydrator
internal/redact          Unified secret redactor across tools, session logs, diagnostic logs, and bundles
internal/untrusted       <untrusted_context> tag neutralizer, ANSI-safe HiddenCharCount provenance, CI corpus
internal/session         Lock-ordered v2 JSONL event log, atomic writes, torn-tail repair, FTS index, resume/fork/export/import
internal/shell           Stateless subprocess runner, process-group kill, background jobs, ready_when probes
internal/mcp             ID-correlated cancel-safe stdio client, HTTP/SSE + OAuth 2.1 PKCE, content-hashed project trust, lazy deferral
internal/plugins         Marketplace store, 4-tab catalog/details/changelog/doctor management, plugin manifests
internal/ext             Lifecycle hooks (sandboxed), multi-source SKILL.md index, agy/claude/codex migration applier
internal/git             Read-only git inspection, isolated session worktrees (-w/--worktree) & .worktreeinclude
internal/memory          Two-scope redacted persistent memory (save_memory/recall_memory) & preview-first /init repo analyzer
internal/codemode        Opt-in sandboxed batch tool scripting (Seatbelt/bwrap + 0600 RPC socket with policy/SBX-3 parity)
internal/schedule        Session-scoped bounded recurring task scheduler (cron/duration, 0600 store, iteration & USD caps)
internal/daemon          Opt-in --bg detached session supervisor over 0600 Unix sockets (0 idle procs)
internal/voice           Opt-in /voice & F5 push-to-talk audio capture and Gemini transcription (voice.enabled=true)
internal/acp             Concurrent-safe stateful JSON-RPC 2.0 ACP server (`gty acp`)
internal/agydrive        Opt-in ACP client driving local `agy` behind Gravity's GatedHost + Unix-socket approvals
internal/agents          In-process goroutine subagents (depth 1, concurrency 3, git worktree writers)
internal/tui             Inline Bubble Tea TUI, Composer v2 (/ & @ completion, !cmd, Ctrl+R/G, media paste, /vim, opt-in suggestions), modals (/mcp, /plugins, /diff, /resume, /agents)
internal/errs            AIP-193 ErrorInfo catalogue (audited bidirectionally against docs/errors.md)
internal/eval            Persistent eval store, paired 95% CI comparator, git-history leak scanner
internal/gemapi          Native Go Gemini API tools (Deep Research Interactions, analyze, image, files)
```

---

## 3. Agent turn, context & verification loop

Every surface — inline TUI, `gty -p` headless (`text` / `json` / `stream-json`), `--screen-reader`, and `gty acp` — drives the exact same single-writer loop:

```mermaid
flowchart LR
    T0["Turn 0<br/>Lazy Env Snapshot +<br/>GEMINI.md / AGENTS.md"] --> VIEW["Working View Builder"]
    VIEW -->|"Byte-Identical Prefix"| MODEL["Streaming Model Call<br/>(Thought Signatures Held Verbatim)"]
    MODEL -->|"Read-Only Batch"| PAR["Parallel Read Dispatch<br/>(Results Returned In Order)"]
    MODEL -->|"Mutating / Command"| SEQ["Serial Gate &amp; Dispatch<br/>(Policy + POL-3 + Hooks + Sandbox)"]
    PAR --> MASK["Batched Masking &amp; 128k Compaction"]
    SEQ --> MASK
    MASK --> VIEW
    MODEL -->|"No Tool Calls"| GUARD{"Next-Speaker &amp;<br/>Loop Detector"}
    GUARD -->|"Open Plan / Unverified<br/>(max 2 nudges)"| VIEW
    GUARD -->|"Repeat Loop x2"| STALL["stalled (Exit 7)"]
    GUARD -->|"Yield"| GATE{"Real Check Passed<br/>After Last Edit?"}
    GATE -->|"Yes"| DONE["done (Exit 0)"]
    GATE -->|"No"| UNVER["done_unverified (Exit 3)"]
```

### Context & prompt-cache invariants (`CTX-1..9`)

```mermaid
flowchart LR
    PREFIX["Immutable Prefix<br/>System Prompt + Frozen Tool Schemas"] --> TURN0["User Turn 0<br/>Repo Instructions + Env Snapshot"]
    TURN0 --> OLD["Older Tool Outputs<br/>Batched Masking (10 at a time once >20)<br/>-> One-Line Artifact Pointers"]
    OLD --> COMP["Over 128k Budget?<br/>Structured State Snapshot<br/>(Verbatim Reqs + Failed Approaches)"]
    COMP --> RECENT["Recent 30% + Current Turn<br/>Kept Verbatim (Thought Signatures Intact)"]
```

- **Implicit cache protection:** System instructions and tool declarations stay byte-identical across turns and sessions (no dynamic dates, repo paths, or mid-session MCP schema mutations injected into the prefix).
- **Balanced history guarantees:** Declining a tool call or compacting history always preserves matched `functionCall` / `functionResponse` pairs so Gemini never rejects a resumed turn with HTTP `400`.
- **32 KB tool output cap (`TOOL-4`):** Oversized outputs stream to a per-run artifact file; the model receives head, tail, byte count, and file path.

---

## 4. Transactional edit engine (`EDIT-1..10`)

1. **Read-before-write & stale-read guard:** Edits fail if the file has not been read this session or if its on-disk content hash changed externally since reading.
2. **Encoding & line-ending fidelity:** Detects UTF-8, UTF-16, and Latin-1 plus LF/CRLF and trailing-newline state, writing back identically via atomic `temp → fsync → rename`.
3. **2-rung repair ladder:** If an exact-unique target fails to match, rung 1 retries with normalized whitespace/indentation (only if uniquely matched); rung 2 can invoke a fast target fixer. Every rung is disclosed in the tool result.
4. **Immediate feedback:** Post-edit syntax checking plus optional sandboxed LSP diagnostics return inline in the same tool response.
5. **True `/rewind`:** Pre- and post-edit snapshots let `/rewind` restore files (preserving original permissions such as `0755` and refusing if modified externally) alongside truncated conversation history — even after `/compact`.

---

## 5. Crash-durable session persistence (`SESS-1..6`)

Sessions live under `$XDG_STATE_HOME/gravity/sessions/<id>/` (`0700` dir, `0600` files):

- **Lock-before-mutate:** `Create` and `Open` acquire a non-blocking exclusive `flock` before touching `meta.json`, migrating schemas, or repairing the log. A second process attaches read-only and refuses all writes (`SESSION_READ_ONLY`).
- **Atomic metadata & history writes:** `meta.json`, `workdir`, and `history.json` write via sibling temp file → `chmod 0600` → `fsync` → `rename`.
- **Torn-tail JSONL recovery:** If a crash truncates the final JSONL line mid-write, `Events()` recovers the valid prefix and the next writable `Open()` truncates the partial tail (`repairTornTail`) under the writer lock before opening `O_APPEND`, keeping `seq` contiguous.
- **Symlink- & history-aware resume:** `workdir` paths are canonicalized via `filepath.EvalSymlinks` (so `/tmp` and `/private/tmp` match), and resume discovery prefers sessions with saved conversation history so empty launches never shadow a resumable conversation.
