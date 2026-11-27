# Gravity (`gty`) — technical PRD

Status: draft 2 · 23 November 2026 · owner: Luke Rhodes · supersedes draft 1 of the same date

Gravity is an open-source coding agent for Gemini models: a terminal UI and a headless runtime in one Go binary, built to replace Google's `agy` CLI for day-to-day Gemini work. It should run lighter and stop less often than `agy`, match the best measured harness on task success, and read to a Google engineer as something their own team could have shipped.

Draft 2 adds what draft 1 lacked: the Gemini API mechanics a harness must get right (Interactions API, thought signatures, thinking levels, caching), a system-prompt specification, the techniques Google's own two harnesses use, the techniques behind the best published Gemini results on Terminal-Bench, and concrete Google design and CLI conventions.

## How to read this document

Requirements carry stable ids (`LOOP-3`, `EDIT-2`) so plans, tests and reviews can point at one. "Must" is a release-1.0 requirement; "should" is a release-1.0 target that may slip with a recorded reason; "may" is optional. Every number either cites its source or is marked as a target set by this document. Statements assembled by reasoning rather than read from a source are marked *inference*.

Citations point into `docs/research/`, copied there so line numbers and contents stay fixed:

| Tag | File | What it is |
|---|---|---|
| `G:n` | `research/gemini-deep-research.md`, line n | Gemini Deep Research report, Dossier run `dr_46e8ea716fa4c9a4` (195 sources; 2 dead, 15 bot-blocked at verification) |
| `O:n` | `research/openai-deep-research.md`, line n | OpenAI gpt-6.1-sol deep research report, Dossier run `dr_d48a0409aafcfc18` (150 sources, all resolving) |
| `R§…` | `research/gemini-mechanics-and-google-conventions.md`, named section | Targeted research run `dr_31d44d7b63b4c625` and its addenda: Gemini API docs, Gemini CLI source at commit `eecccfc`, the `gemini-api` CLI and Deep Research pages, Terminal-Bench harness write-ups, Google conventions |
| `L1`–`L11` | `research/agy-binary-findings.md` | Strings inspection of the installed `agy` 1.5.14 binary |
| `M1`–`M5` | `research/measurements-2026-11-23.md` | Startup, memory and benchmark measurements on the owner's Mac |
| `D1`, `D2` | `decisions/2026-11-23-gemini-harness-foundation.html`, `decisions/2026-11-23-go-vs-rust.html` | Decision-panel records |
| `SDK` | `google.golang.org/genai` at commit `a44bc4a` (20 Nov 2026) | Read directly: `client.go`, `types.go`, `interactions/` |
| `P1`–`P6` | `research/perch-agy-auth.md` | How Perch's Relay presents as `agy` and authenticates, read from `~/Dev/perch` at commit `772ac8a87` |

The research reports disagree in places. Where they do, this document says which it follows and why.

## 1. Problem

`agy` is the only supported first-party terminal agent for Gemini on individual accounts. Gemini CLI, its open-source predecessor, moved to enterprise-only on 18 June 2026, and its README says it is not tuned for Gemini 4 and should not be used to benchmark it [G:43, O:90]. `agy` is a closed Go binary built on the same `google.golang.org/genai` SDK Gravity will use [L1, L11], with these measured problems:

- **Memory and processes.** Idle in its TUI with no prompt sent, `agy` used 2,652 MB across 23 processes: 341 MB for `agy` itself and 22 eagerly started MCP server processes from the user's configuration [M2, M5]. Claude Code idles at 247 MB in one process; Codex at 516 MB in seven [M2].
- **Startup.** `agy --version` takes 59 ms and peaks at 124 MB, against 11–13 ms and 19–26 MB for Codex, Grok Build and Claude Code [M1].
- **Headless runs fail silently.** In headless mode `agy` auto-denies any tool needing the `command` permission and returns nothing [L6]. Two of the owner's decision panels lost a lane to this.
- **Instability.** The Gemini report records 500+ open beta issues and shared-backend terms-of-service bans during the June 2026 cutover [G:44]; low confidence, from community trackers.

Task success is not one of the problems. On the owner's benchmark, with Gemini 4 Argon at matched effort, `agy` ties mini-swe-agent (93.8% vs 91.7% over 48 low-effort tasks, +2.1 ± 7.1 pp) and uses about 2.5× fewer tokens at low and medium effort [M3]. Gravity has to keep both properties: mini-swe-agent's accuracy and `agy`'s token economy.

## 2. Goals

1. **Replace `agy` for the owner's Gemini work**, interactive and headless, without a regression in task success on `diolog-swe-bench`.
2. **Be the lightest serious harness measured**: one process at idle, far below Claude Code's 247 MB (budgets in §19).
3. **Never stop silently.** Every run ends with a stated outcome: done with evidence, blocked on a named thing, or out of budget.
4. **Feel Google-built** through engineering conventions, design language and Gemini-native capability (§16, §17), within the trademark constraint in §22.
5. **Publish evidence**: a reproducible, paired, same-model benchmark report against `agy` and mini-swe-agent that a Google reviewer can rerun.
6. **Reach the owner's subscription** by presenting as the `agy` CLI to Google's Cloud Code Assist endpoint and authenticating the way `agy` does, so Gravity runs on the owner's existing Gemini access without a metered API key (§8.4). This is what makes Gravity a daily driver rather than a benchmark tool with a bill.

## 3. Non-goals for 1.0

- **A metered-only auth story.** Gravity authenticates two ways: a Gemini API key or Vertex AI (for benchmarking and for users who want it), and the `agy`-identity subscription path (§8.4), which is the default for the owner's interactive use. The second reuses the owner's own Gemini subscription through Google's Cloud Code Assist endpoint. Driving the separate `agy` binary over ACP (MODEL-9) stays as a fallback for the same quota.
- **An IDE extension, a web UI or cloud-hosted agents.** Editors connect through ACP (EXT-6). Google's managed Antigravity agent runs only in Google-hosted sandboxes [R§Gemini API mechanics]; Gravity may use it as a benchmark baseline, not as a backend.
- **First-class parity for Claude or GPT models.** The model interface stays provider-neutral, but 1.0 tunes, tests and benchmarks Gemini only, because harness rankings do not transfer across models [G:100, O:373].
- **Native Windows.** macOS (Apple silicon) and Linux in 1.0; Windows through WSL2.
- **A vector index of the repository.** Agentic search is the default in every first-party harness reviewed [G:28, O:68], and no benchmark shows an index winning on the owner's kind of repository [O:431].
- **Autocomplete or inline completions.**
- **Gravity as an MCP server, a library or an SDK.** Gravity is an MCP *client* (§15.1) and an ACP *server* for editors (EXT-6); it does not expose its own tools as an MCP server, ship as an importable Go library, or offer a stable programmatic API beyond the CLI and `stream-json` (CLI-6) for 1.0.
- **Multi-user or hosted/server mode.** Gravity is a single-user local tool; no shared server, no multi-tenant state, no remote control plane.

## 4. Users and jobs

| User | Job | What decides success |
|---|---|---|
| The owner, interactive | Change a real repository with Gemini: features, fixes, refactors, reviews | Fewer stops, less memory, faster start than `agy`; same or better outcomes |
| The owner, headless | Run Gemini as a lane in decision panels, research and benchmark pipelines (`gty -p`) | A machine-readable result or a machine-readable reason, never an empty answer |
| Benchmark runners | `diolog-swe-bench`, Terminal-Bench and SWE-bench Pro adapters | Deterministic configuration, full trace, accurate token and cost accounting |
| Google engineers reading the repo | Judge whether the owner can maintain a Google-grade agent | Design docs, tests, evidence and code quality they recognise |

## 5. Architecture

### 5.1 Decisions already taken

- **Greenfield Go**, not a Gemini CLI fork, a Rust rewrite, or a shell around `agy` [D1, D2]. `agy` is Go with a charmbracelet TUI and the go-genai SDK [L1, L11]. Both reports advise owning a small loop rather than forking a large TUI ("Do not fork a full terminal UI merely to obtain an agent loop") [O:301, G:178]. Rust wins only the startup floor: a minimal idle Go program measures 9.2 MB and a Go TUI 8.0 MB [M5], while Codex's Rust core idles at 495 MB [M2]. Footprint follows design, not language [D2].
- **One foreground loop with optional policies.** Both reports converge on a single adaptive loop that owns all writes, with planning, delegation, compaction and candidate search as replaceable policies rather than mandatory stages [O:58, O:261, G:3, G:63].
- **One `generateContent`/`streamGenerateContent` transport** for every backend, decided by panel on 23 November 2026 (§8.1), not the Interactions API — the subscription path speaks only Cloud Code's `streamGenerateContent` and Gravity resends history for masking, so the Interactions API's advantages are unusable [P7, §13].

### 5.2 Process model

Gravity is one OS process. Subagents, background jobs, the TUI and MCP clients are goroutines inside it. Child processes exist only for (a) shell commands the model runs, (b) stdio MCP servers, started on first use (EXT-2), and (c) an optional `agy` backend (MODEL-9). Nothing else forks at idle.

### 5.3 Components

```text
cmd/gty                  entry point, flag parsing, subcommands
internal/session         durable event log (JSONL) + SQLite FTS index; resume, fork, rewind
internal/loop            the single-writer agent loop, budgets, stop logic, loop detection
internal/prompt          system-prompt templates, versioning, golden tests (§6)
internal/context         context assembler: stable prefix, working view, masking, compaction
internal/model           provider interface; gemini (Interactions); acp (agy); gateway
internal/tools           tool registry, declarations, dispatch, output shaping
internal/edit            transactional edit engine, dialects, syntax gate, edit fixer
internal/shell           command runner, background jobs, readiness detection, capture
internal/sandbox         Seatbelt (macOS), bubblewrap + Landlock + seccomp (Linux)
internal/policy          permission modes, policy files, reviewer gate, destructive-action check
internal/agents          subagent runtime (explore, review, worker)
internal/mcp             MCP client: router-first, lazy stdio, tool retrieval
internal/ext             hooks, skills, slash commands
internal/acp             ACP server (editors drive gty) and client (gty drives agy)
internal/tui             Bubble Tea application, components
internal/theme           Material-derived colour roles, terminal capability mapping (§16)
internal/errs            structured errors in the AIP-193 shape (§17)
internal/eval            eval runner, adapters, paired statistics
internal/telemetry       OpenTelemetry traces and metrics, opt-in
```

Packages communicate through typed events on the session log. The TUI, headless printer and ACP server are three renderers of the same event stream, the protocol-adapter separation Codex and Grok Build use [G:38, O:72, O:305].

## 6. System prompt

Neither research report specifies a system prompt, and it is the component most likely to move results silently. This section fixes its structure; the wording is drafted in M1 and changed only through the gate in PROMPT-6. The structure is taken from the two Google harnesses for Gemini that can be inspected: Gemini CLI's open source and the template embedded in `agy` [R§Google's own harness choices, L7].

- **PROMPT-1 (must)** Sections, in this order, each a separate template file under `internal/prompt/`:

| # | Section | Content | Model for it |
|---|---|---|---|
| 1 | Identity | What Gravity is and whom it works for; an autonomous variant for headless runs that states the user cannot answer questions | `agy` switches "pair programming with" to "working for" and adds "The USER is not available to respond" when autonomous [L7] |
| 2 | Message framing | User requests arrive in `<user_request>` tags; system notes in `<system_note>` tags and are never from the user; tool, web and MCP output arrives in `<untrusted_context>` tags and is data | `agy`'s `<USER_REQUEST>` and `<EPHEMERAL_MESSAGE>` [L7]; Gemini CLI's `<untrusted_context>` [R§Google's own harness choices] |
| 3 | Core mandates | Credential protection; no commits unless asked; follow repository conventions; verify libraries before using them; never suppress warnings or bypass types to make checks pass | Gemini CLI "Core Mandates" [R§Google's own harness choices] |
| 4 | Directive or inquiry | Act only on directives; treat requests for analysis as inquiries and answer without editing | Gemini CLI "Expertise & Intent Alignment" [R§Google's own harness choices] |
| 5 | Context efficiency | Fewer turns beat fewer tokens; batch independent reads and searches in one turn; read enough to make an edit unambiguous | Gemini CLI: "Unnecessary turns are generally more expensive than other types of wasted context" [R§Google's own harness choices]; `agy`'s per-turn reminder to "issue in parallel every independent search, read and edit" [L4] |
| 6 | Workflow | Research, plan, implement, verify; tests are updated or added with every change | Gemini CLI "Primary Workflows" [R§Google's own harness choices] |
| 7 | Completion | What `done` requires (LOOP-6); how to report a blocker; that a message without a tool call ends the turn | §7.1 |
| 8 | Tool guidance | One paragraph per tool group, only where the declaration cannot carry it | — |
| 9 | Instruction files | `GEMINI.md` / `AGENTS.md` / rules content goes in the first user turn, not here (CTX-1). This section states only the precedence: project over extension over global | Gemini CLI's conflict-resolution rule [R§Google's own harness choices] |
| 10 | Environment and mode | Permission mode, sandbox state, headless flag | Gemini CLI "Sandbox" and "Non-Interactive Environment" sections [R§Google's own harness choices] |

- **PROMPT-2 (must)** Size budget: the system instruction stays under 3,000 tokens and the core tool declarations under 6,000 tokens (targets set by this document). For comparison, Claude Code's prompt is about 2,500 tokens but its 23–27 tool schemas take 14,000–17,000 tokens per request [G:26]; Gemini bills every declaration on every request [R§Gemini API mechanics].
- **PROMPT-3 (must)** The system instruction and tool declarations are byte-identical across turns of a session and across sessions of the same Gravity version and mode, so the implicit-cache prefix holds (CTX-1). Per-session facts (date, repository, mode changes) go into user-turn messages.
- **PROMPT-4 (must)** No instruction asks the model to write out its reasoning in the reply, and none tells it to "think step by step". Gemini 4 thinks at the configured level (MODEL-3); reasoning in the visible reply costs output tokens at the output price.
- **PROMPT-5 (must)** Prompts never claim to be from Google or name Google as the author.
- **PROMPT-6 (must)** Every prompt change is a versioned file with a hash recorded on each run, and merges only after a paired eval against the previous version on the development set (§18.3). Meta-Harness's automated search found prompt and completion-flow edits regressed results by up to 6.7 points even when "the local hypothesis sounds reasonable", while purely additive changes were safe [R§Top Terminal-Bench techniques].
- **PROMPT-7 (should)** A progress-update tool, `update_topic(title, summary)`, for multi-step work: called at the start, at each change of subgoal (every 3–10 turns) and at the end, never for single lookups. Gemini CLI ships this pattern with these rules [R§Google's own harness choices]; it gives the TUI a section heading per phase without parsing prose.

## 7. The agent loop

- **LOOP-1 (must)** One loop owns every workspace write. Subagents may read, search and run read-only commands; only a worker in an isolated git worktree may write (AGENT-4) [G:10, O:220].
- **LOOP-2 (must)** A turn is: assemble context → call the model (streaming) → validate and dispatch tool calls → record observations → decide whether to continue. Independent read-only calls in one response run concurrently; writes and workspace-touching commands run in the order emitted. Results return to the model all together, after every call of the step has finished, in the order the calls were made, because Gemini rejects interleaved calls and results with a 400 [R§Gemini API mechanics].
- **LOOP-3 (must)** A model response with no tool call is a report, not proof the task is done. Gravity decides who speaks next in two stages. First, deterministic rules: if the last message was a tool result, or empty, the model continues; if it ends with a question addressed to the user, the user speaks. Otherwise, a fast model reads only the last response and returns `model` or `user` in a constrained schema. If the answer is `model`, or the plan (PLAN-1) has open items and the response names no blocker, Gravity sends one continuation message listing the open items. It sends at most 2 automatic continuations per task, then ends the run as `stalled`. Gemini CLI ships this two-stage next-speaker check for Gemini [R§Google's own harness choices]; Anthropic documents the same early stop and the same fix for Claude Opus 5.5 [vendor guidance]. M0 measures how often Gemini 4 stops early in Gravity before the fast-model stage is switched on by default.
- **LOOP-4 (must)** Budgets are enforced by the loop: maximum turns, maximum total tokens, maximum dollars, maximum wall-clock. Each run declares them; defaults are set in M1 from baseline runs. Hitting a budget ends the run with outcome `budget_exhausted` and the name of the budget.
- **LOOP-5 (must)** Loop detection in three layers, with Gemini CLI's thresholds as starting defaults [R§Google's own harness choices]: (a) 5 identical consecutive tool calls (same tool, same arguments); (b) the same 50-character chunk of model text repeated 10 times; (c) from turn 30, a fast-model check every 5–15 turns, acting only at confidence ≥ 0.9. A first detection sends one corrective message naming the loop; a second ends the run as `stalled`. Separately, 3 consecutive turns with no tool call count as idle and trigger LOOP-3. The 40× token-per-solve gap between Goose and OpenCode came from OpenCode averaging 10× more no-action turns [G:100, O:374].
- **LOOP-6 (must)** Completion gate. A coding task may finish as `done` only if, after the last workspace edit, the run executed at least one verification command (tests, build, type-check or a user-declared check) and recorded its exit status. A task the model judges to need no verification must say so in its final message, and the run is marked `done_unverified`. External execution, not self-assurance, is the signal [O:264]; METR found roughly half of test-passing PRs were not mergeable, so the gate is necessary, not sufficient [O:387].
- **LOOP-7 (must)** Turn-0 environment snapshot. Before the first model call Gravity runs one compound, read-only command, capped at 15 seconds and failing silently, and puts its output in the first user turn: working directory, top-level listing capped at 20 entries, git branch and status, versions of Go, Python, Node, Java, Rust, GCC and G++ where present, package-manager availability and free memory. Meta-Harness's best Terminal-Bench 2.0 change was exactly this snapshot, about 80 lines, "purely additive", saving the 2–4 turns agents spend probing the environment [R§Top Terminal-Bench techniques, G:52].
- **LOOP-8 (should)** Effort per phase. LangChain's same-model gain on Terminal-Bench 2.0 (52.8% → 66.5%) used higher effort for planning and verification and lower for execution; all-`xhigh` scored 53.9% [O:364]. Gravity exposes thinking level per phase (plan, act, verify), within the levels the model supports (MODEL-3), and M2 measures whether varying it beats a flat level on Gemini 4.
- **LOOP-9 (may)** Time signals: with a wall-clock budget, append `elapsed Ns / Ms` to tool-result messages. Documented for Claude Opus 5.5 [vendor guidance]; unmeasured on Gemini, off by default.

### 7.1 Completion check

- **LOOP-10 (should)** When the model declares completion, Gravity may run a second-pass check: the model re-reads the original request (verbatim, from the session log) and the final diff, and answers a fixed checklist — every requirement addressed, verification run after the last edit, nothing left half-done, no needed files or services cleaned up. Terminus-KIRA uses a double-confirmed, multi-perspective completion check that includes the original instruction and reaches 74.8% on Terminal-Bench 2.0 with Gemini 3.1 Pro [R§Top Terminal-Bench techniques]. KIRA publishes no ablation of it, and Meta-Harness found completion-flow changes risky and an over-eager cleanup instruction harmful [R§Top Terminal-Bench techniques], so LOOP-10 ships behind a flag and becomes a default only if the M2 ablation shows a gain.

### 7.2 Run outcomes

Every run ends with exactly one of: `done`, `done_unverified`, `blocked` (with the blocker), `needs_approval` (headless only, with the exact action and policy rule that stopped it), `budget_exhausted` (with the budget), `stalled`, `error` (with the error reason, §17). Headless mode maps each to a distinct exit code (CLI-5).

## 8. Model layer

### 8.1 Transport

Decided by panel on 23 November 2026, 4–0 (`docs/decisions/2026-11-23-api-layer.html`): Gravity builds one `generateContent`/`streamGenerateContent` transport for every backend, not the Interactions API. The subscription path (§8.4) speaks only Cloud Code's `streamGenerateContent` [P7], so a generateContent transport and its caller-owned signature rules (MODEL-3) must exist under any design; the Interactions API's two advantages — automatic signature handling and server-held state — are then saving nothing and unusable (Gravity resends history for masking, §13). One transport exercises the daily subscription path, the metered backends and the `diolog-swe-bench` gateway on the same code.

- **MODEL-1 (must)** Gravity calls the `generateContent` family. The `subscription` backend posts to Cloud Code's `v1internal:streamGenerateContent?alt=sse` raw (§8.4, not in the SDK); the `api-key` and `vertex` backends use the Go SDK's `client.Models.GenerateContentStream` with `Backend: genai.BackendGeminiAPI` or `genai.BackendVertexAI` [SDK]. The canonical conversation is held in generateContent's content/part shape behind a narrow backend interface, so backends differ only in auth, endpoint and envelope — never in history, streaming or signature logic. The Interactions API is not used in 1.0 (MODEL-12 keeps a deferred stateless adapter).
- **MODEL-2 (must)** Gravity owns the conversation and sends it in full each turn, because masking and compaction (§13) need the history on the client. Every model-generated step — `thought`, `function_call`, `tool_search_call` and `tool_search_result` — is resent byte-identical, signature included; altering one returns a 400 [R§Gemini API mechanics]. Server-held state (`store=true`, `previous_interaction_id`) is an Interactions-only feature Gravity does not use, because client-side history is what masking and compaction act on.
- **MODEL-3 (must)** Thought signatures are preserved exactly where they arrived, under the generateContent rules Gravity owns: the first `functionCall` part of each step carries its signature or the request is a 400; parallel calls are returned all-calls-then-all-results; interleaving them is a 400 [R§Gemini API mechanics]. Gravity's history keeps the response objects rather than re-deriving parts; when streaming, a signature can arrive in an empty text part, so Gravity reads to the finish reason before storing the step [R§Gemini API mechanics]. Masking and compaction touch only completed earlier turns; the current turn's model steps are never edited (*inference* from the rule that only the current turn is validated [R§Gemini API mechanics]). A unit test fails the build if any history transform changes a current-turn model step.
- **MODEL-4 (must)** Requests set no `temperature`, `top_p` or `top_k`. Gemini 4 ignores them, and Gemini's documentation says future generations will return HTTP 400 for them [R§Gemini API mechanics]. Requests never end with a model turn: prefilling is no longer supported and returns 400 [R§Gemini API mechanics]. Format control uses the system instruction or structured outputs instead.
- **MODEL-5 (must)** Thinking level is set explicitly per request. On the public API, Gemini 4 Argon supports `low`, `medium` (its default) and `high` [R§Gemini API mechanics]; on the subscription (Cloud Code) path, `xhigh` is additionally reachable as the integer `100` [P7]. Google's advice is to run evaluations at all levels and pick the lowest that meets the quality bar [R§Gemini API mechanics]; M0 does that on `diolog-swe-bench`, and measures whether subscription-only `xhigh` is worth a backend-specific level.
- **MODEL-6 (must)** Output and timeouts: `max_output_tokens` is at least 32,768 by default, which Google recommends for agentic coding because thinking and output share the cap; HTTP client timeouts are at least 15 minutes; requests whose output may exceed 65,536 tokens use background long decode and concatenate the continuation hops [R§Gemini API mechanics].
- **MODEL-7 (must)** Token accounting reads usage on every response — input, cached input, output and thinking tokens (`CachedContentTokenCount` and `ThoughtsTokenCount` in the SDK types) [SDK] — and computes dollars from a per-model price table shipped as data and overridable in config (prices in §8.2). Cost per accepted task, including failed attempts, is the headline efficiency metric [O:232, O:341].
- **MODEL-8 (must)** Retries: exponential backoff with jitter on 429, 500, 503 and 504, a cap per call, each retry recorded as its own event. No silent failover to a different model.
- **MODEL-9 (must)** An `agy` backend over ACP, so a task can run with `agy` as the engine and Gravity as the shell: the same-model baseline for every eval (EVAL-2) and a lower-risk path onto subscription quota. Proposed by two lanes of the first panel [D1].
- **MODEL-10 (should)** An OpenAI-compatible gateway backend (Vercel AI Gateway), so Gravity can run inside `diolog-swe-bench`, whose Gemini rows run through that gateway [M3].
- **MODEL-11 (must)** Model ids are data, not code. `gty models list` shows what the backend serves; the default lives in user config. The owner's benchmark routes Gemini 4 Argon as `vercel_ai_gateway/google/gemini-4-argon` [M3].
- **MODEL-12 (deferred)** A stateless Interactions adapter (`store=false`) behind the same backend interface, added only if Google deprecates `generateContent` on `api-key`/Vertex or gates a needed capability behind Interactions. Holding the canonical history in content/part shape (MODEL-1) keeps this a single adapter, not a rewrite of masking or compaction. Not built for 1.0.
- **MODEL-13 (must)** A cap on concurrent in-flight model calls, default 4, across the main loop, subagents (AGENT-3) and helper models (the next-speaker, loop, fixer and reviewer calls), so a wide fan-out cannot burst past the account's rate limit (AUTH-16) or the owner's intent. A call that would exceed the cap waits; the cap is config, and the per-account rate limit (GEM-8) lowers it automatically when known.

### 8.2 Models and roles

The Gemini 4 family has four models [R§Gemini API mechanics, docs index]. Google's descriptions decide the starting roles; M0 measures them.

| Model id | Google's description | Starting role in Gravity |
|---|---|---|
| `gemini-4-argon` | "efficient Gemini 4 frontier reasoning model with faster responses and lower token spend per turn compared to Gemini 4 Carbon" | Default main loop (benchmarked in [M3]) |
| `gemini-4-carbon` | "Google's latest Gemini 4 model for coding, reasoning, science, and agents" | Hard tasks; `--attempts` diversity (VER-3) |
| `gemini-4-neon` | "frontier-level intelligence with fast end-to-end task completion across complex software engineering" | Candidate main loop; measured in M0 |
| `gemini-4-hydrogen` | "speed and efficiency for everyday coding and agentic workflows"; default model of Google's managed Antigravity agent | Subagents (`explore`, `review`) |
| a Gemini Flash variant | Fast, low-cost | Next-speaker check, loop check, edit fixer, `auto`-mode reviewer |

Known pricing, Gemini 4 Argon, per million tokens: $2 input, $10 output including thinking, $0.10 cached input until 30 November 2026; $4, $20 and $0.20 from 1 December 2026; not on the free tier; Google Search grounding billed per query [R§Gemini API mechanics]. Known prices per 1M tokens (input / output incl. thinking / cached): Carbon $2 / $10 / $0.10 introductory (doubling 1 Dec), Neon $3 / $15 / $0.15, Hydrogen $1.50 / $7.50 / $0.075; defaults Carbon `medium`, Neon and Hydrogen `high` [R§Addendum]. The Flash helper price is still open (§24).

### 8.3 Cost model for planning (*inference*)

Assumptions: 80% of a task's tokens are input, 70% of input tokens hit the implicit cache, 20% are output or thinking; Argon introductory prices. Cost per task ≈ T × (0.24 × $2 + 0.56 × $0.10 + 0.20 × $10) / 10⁶ ≈ T × $2.54 per million. At mini-swe-agent's median of 136k–368k tokens per task on `diolog-swe-bench` [M3], that is about $0.35–$0.93 per task now and about twice that from 1 December. M0's baseline matrix (80 tasks × 3 thinking levels × 3 runs, mini-swe-agent on the metered API; `agy` on subscription) is 720 metered runs, roughly $250–$670 at introductory prices. The real figure replaces this estimate after the first 20 runs. The subscription path (§8.4) carries no per-token bill, which is why it is the default for interactive use and the metered API is reserved for benchmarking.

### 8.4 Authentication and `agy` identity

Gravity reaches the owner's Gemini subscription the way `agy` does: by presenting as the Antigravity CLI to Google's Cloud Code Assist endpoint and holding a Google OAuth token it obtained itself. Perch's Relay already implements this on macOS [P1–P6]; Gravity reimplements it in Go, cross-platform. This is interoperation with the owner's own subscription, and it is the owner's explicit requirement. It also carries a real terms-of-service risk (§8.6), which is why it is a documented, opt-in auth mode rather than a silent default on first run.

Three auth modes, chosen in config or by `gty auth login`:

| Mode | Credential | Billing | Use |
|---|---|---|---|
| `subscription` | Google OAuth, presenting as `agy` (AUTH-1..6) | The owner's Gemini subscription, no per-token bill | Default for interactive work |
| `api-key` | `GEMINI_API_KEY` or keychain | Metered Gemini API | Benchmarking; users without a subscription |
| `vertex` | Application Default Credentials | Vertex AI billing | Google Cloud users; `--project`, `--location` |

#### Presenting as `agy`

- **AUTH-1 (must)** On the `subscription` backend, requests go to Google's Cloud Code Assist endpoint (`https://cloudcode-pa.googleapis.com`, with the `daily-` host selectable), with `?alt=sse` on streaming calls [P1]. The endpoint gates on the caller's product string and refuses an honest client with `UNSUPPORTED_CLIENT` [P1, P2], so Gravity must send the Antigravity CLI's identity to be served.
- **AUTH-2 (must)** The `User-Agent` is built, not copied: `antigravity/cli/<version> (aidev_client; os_type=<goos>; arch=<goarch>; cl=<changelist>; auth_method=<method>)` [P2]. `os_type` is Go's `GOOS` and `arch` is Go's `GOARCH`, the values the endpoint's own Go client sends; `content-type` is `application/json` and `Authorization` is set last [P2].
- **AUTH-3 (must)** `version` and `cl=` are read from the installed `agy` binary, never hard-coded: `version` from `agy --version` (run once at startup, cached, stdin/stderr to `/dev/null` because the `version` subcommand opens a TTY and an unread stderr pipe deadlocks at 64 KB), and `cl=` from the Blaze stamp `changelist ([0-9]{4,}) with baseline` [P2]. A guessed changelist fails the gate [P2]. If no `agy` binary is found, the `subscription` backend is unavailable and `gty doctor` says so with the fix; `api-key` and `vertex` do not need the binary.
- **AUTH-4 (must)** `auth_method` is one of the binary's own classification strings — `business`, `paygo`, `standard-tier`, `free-tier` [P2] — set from the signed-in account's tier, defaulting to the tier the subscription backend is for. It is a classification, never a token [P2].

#### Logging in

- **AUTH-5 (must)** `gty auth login` runs Google's installed-app OAuth with PKCE: authorize at `https://accounts.google.com/o/oauth2/auth`, exchange at `https://oauth2.googleapis.com/token`, a one-shot `127.0.0.1` loopback listener on an OS-assigned port at `/auth/callback`, scopes `cloud-platform`, `userinfo.email` and `userinfo.profile`, `grant_type=authorization_code` with a code verifier and a `state` check [P3]. The loopback parse is strict: only a `GET` of the expected path with the expected state counts [P3].
- **AUTH-6 (must)** The OAuth client id and secret are scanned from the installed `agy` binary, not baked into Gravity, because a baked constant goes stale the moment Google rotates it, as a silent `invalid_client` [P4]. Patterns: id `[0-9]{6,}-[a-z0-9]{20,}\.apps\.googleusercontent\.com`, secret `GOCSPX-[A-Za-z0-9_-]{20,28}`, anchored so a rebuilt binary that moves them is still readable, and memoised per binary path and mtime because the scan reads ~176 MB [P4]. The installed-app secret is not confidential (RFC 8252 §8.5) — it ships in a binary every user has — but Gravity never logs it [P4]. The scan cannot tell which id pairs with which secret, so all pairings are tried in order; a wrong pair is one `invalid_client` and changes no state [P4].

#### Token storage and reuse

- **AUTH-7 (must)** Gravity stores its own OAuth token pair in the OS keychain (macOS Keychain, Linux Secret Service over `zalando/go-keyring` semantics, the same library `agy` uses [P6]) under a Gravity-owned service name, not `agy`'s item, so reading it never raises a foreign-item prompt [P5]. Tokens never go into a config file (SEC-1).
- **AUTH-8 (should)** `gty auth login --import-agy` reuses an existing `agy` login instead of a fresh browser flow: it reads `agy`'s active account from `~/.gemini/google_accounts.json` and its token from the same keyring service `agy` writes [P6]. The read is bounded — at most one keyring read in flight, awaited for a bounded time, and an unprompted read that never returns is a reported state, not a hang [P5]. An expired or unchanged token is never sent (AUTH-9).
- **AUTH-9 (must)** Access tokens are refreshed through `https://oauth2.googleapis.com/token` with the refresh token before expiry, each refresh recorded as its own event (MODEL-8); a failed refresh ends the run with reason `SUBSCRIPTION_AUTH_EXPIRED` and the exact re-login command, never a silent fall-through to a different credential.

#### The response shape

- **AUTH-10 (must)** The Cloud Code Assist endpoint wraps the Gemini request and response in an outer envelope (a bootstrap/binding step precedes model calls, and a usage endpoint reports quota) [P1]; `internal/model/gemini` has a `subscription` transport that adapts between Gravity's internal request and that envelope, so the rest of the loop is unchanged whether the backend is `subscription`, `api-key` or `vertex`. Thought signatures, thinking levels, tools and streaming (§8) are identical across the three; only transport, identity and billing differ.

### 8.5 Risk and scope of the `agy`-identity path

This path presents Gravity to Google as the Antigravity CLI and spends the owner's subscription. It is interoperation with the owner's own account, built from the public client credentials every `agy` user already holds [P4], at the owner's explicit request. Two things bound it:

- **Terms of service.** The Gemini report records shared-backend terms-of-service bans during the June 2026 cutover [G:44]. Using a non-Google client against the subscription endpoint may breach Google's terms and risks the account, however the credentials were obtained. Gravity states this in `gty auth login`'s first run and in the README; the owner accepts the risk for their own account, and Gravity never enables this mode for anyone without that explicit step.
- **Distribution.** The scanned client credentials and the impersonated identity are not shipped in Gravity's binary (AUTH-3, AUTH-6); they are read at runtime from the user's own installed `agy`. So a Gravity release contains no Google credential and no copied Google code, only the knowledge of where `agy` keeps its own. A user without `agy` installed uses `api-key` or `vertex`.

### 8.6 Refusals, multiple accounts and failover

#### Handling a refusal

- **AUTH-11 (must)** Decided by panel on 23 November 2026 (`docs/decisions/2026-11-23-authq9.html`). When a backend refuses — `UNSUPPORTED_CLIENT`, bootstrap declined, no project, model not offered, `SUBSCRIPTION_AUTH_EXPIRED`, a rate-limit or quota-exhausted response — Gravity ends the turn with the named reason and the fix; it never swaps backend silently. Before declaring an auth-expired refusal it attempts one bounded token refresh (MODEL-8), which repairs the primary path directly. An interactive session then offers the next account or backend as a one-key choice; a headless run exits non-zero with the reason (`needs_approval` or `error`). An opt-in setting `on_refusal: acp` may auto-fall back to the `agy`-over-ACP backend (MODEL-9) for a transient refusal — interactive only, never for an identity or terms-of-service refusal, never headless — so the convenience is a recorded choice rather than a default that would import `agy`'s silent auto-deny. Gravity never auto-falls back to a metered backend: crossing to money (AUTH-13) is always the user's explicit choice.

#### Multiple accounts

- **AUTH-12 (must)** Gravity holds more than one account. Each is a record of an auth mode (`subscription`, `api-key`, `vertex`), its own keyring-stored token or key (AUTH-7), the signed-in email where known, and the tier. `gty auth login` adds one and `--import-agy` imports `agy`'s active account (AUTH-8); `gty auth list` shows them with their mode, tier and remaining quota (AUTH-16); `gty auth switch <id>` changes the active account; `gty config set default-account <id>` sets the session default. `agy` itself tracks `active` and `old` accounts in `~/.gemini/google_accounts.json` [P6], so an imported subscription account follows `agy`'s active choice unless overridden.
- **AUTH-13 (must)** A failover chain is an ordered list of accounts the user declares (`gty config set failover <id>,<id>,…`). When the active account hits its limit — a quota-exhausted or rate-limit refusal (AUTH-11), or a subscription `remainingFraction` at zero (AUTH-16) — Gravity advances to the next account in the chain, records the switch as an event, and tells the user which account it moved to and why. The chain is explicit: Gravity never adds an account to it automatically, and a step that would cross from a subscription account to a metered one is taken only if the user put the metered account in the chain, which is their standing consent for that spend (the money rule of AUTH-11). A headless run follows the chain the same way, since every step is pre-declared; when the chain is exhausted the run ends `budget_exhausted` with the accounts it tried.
- **AUTH-14 (should)** A per-account and per-chain spend ceiling (dollars for metered accounts, or a stop before a subscription's last N%) ends a run with `budget_exhausted` rather than draining an account; `agy` exposes a session spend ceiling of its own [L4-adjacent: `agy` strings carry `SessionSpendCeiling` settings], and Perch models one in `SessionSpendCeilingSettings`. The ceiling is config, defaulting to off.

### 8.7 Gemini API tools and credit visibility

Beyond the coding loop, Gravity exposes the Gemini API's non-chat tools — the surface Google's own stateless `gemini-api` CLI covers [R§Gemini API CLI] — so the owner can use them from inside the harness instead of shelling out. This is additive to the model layer and shares its accounts and credit accounting.

- **GAPI-1 (must)** Decided by panel on 23 November 2026, 4–0 (`docs/decisions/2026-11-23-gapiq3.html`): the high-value tools are **native Go**, the long-tail media tools **shell out** only when present. Native and in-process, registered unconditionally in both modes: `generate` (text), `analyze` (PDF, image, audio, video, CSV, YouTube URL), `image` (generate or edit, Nano Banana), `files` (upload, list, delete), `models` (list), and `research` (Deep Research via the Interactions API, GAPI-3) — these are the tools a coding agent actually uses, the Go SDK already covers them, and keeping them in-process keeps account and credit accounting (§8.6) in one place. The long-tail media tools `tts` (Lyria-adjacent speech), `music` (Lyria), `video` (Veo), `transcribe` are **off by default** and register only when the `gemini-api` CLI is detected on `PATH` or named by `--gemini-api-bin`, or when `--enable-media-tools` is set; a media call spawns the CLI as a subprocess only on demand, so one-process-at-idle (PERF-3) holds. Each tool runs on an `api-key` account with billing and Google AI plan credits (AUTH-16); a free-tier-only account is told to set up billing (AUTH-16a).
- **GAPI-1a (must)** When Gravity shells out to the `gemini-api` CLI, it passes its own active account's credential into the subprocess (environment), never letting the CLI use its own stored auth, so the spend draws on the right account and stays inside Gravity's credit accounting (§8.6) — the risk the panel flagged. In headless mode a media tool requested when the CLI is absent or its auth cannot be reconciled fails fast with a structured, actionable error (ERR-5), never an install prompt.
- **GAPI-2 (must)** Each is reachable two ways: as a **TUI slash command** (`/image`, `/tts`, `/video`, `/analyze`, `/transcribe`, `/research`, `/files`) for the owner, and as a **tool the coding agent may call** mid-task when the policy allows it, so the agent can, for example, analyse a PDF the task references or generate a diagram. Media and agent tools are policy-gated like any other tool (§12.2) because they spend credit.
- **GAPI-3 (must)** Deep Research is a managed agent, not a model: it runs only on the Interactions API in background mode, with `deep-research-preview-04-2026` (standard) or `deep-research-max-preview-04-2026` (max) [R§Deep Research]. This is the one place Gravity uses the Interactions API (MODEL-1's generateContent transport is for the coding loop); It runs on an `api-key` account funded by the Google AI plan's monthly credits (AUTH-16), not the Cloud Code subscription quota, because the managed-agent Interactions endpoint is the public `/v1beta/interactions`, not the subscription path's `v1internal` surface (so whether a subscription account can run it at all is open, GAPI-Q2). `gty research "<question>"` and the agent's `/research` tool create the interaction with `background=True`, poll `status` to `completed` or `failed`, and return the cited report; the built-in tools `google_search`, `url_context` and `code_execution` are on by default [R§Deep Research]. Because it "can take several minutes", it runs as a background job (§11) the user can leave and return to, never blocking the turn.
- **GAPI-4 (should)** Managed-agent plumbing from the CLI — `environments` (sandboxes), `credentials`, `webhooks`, `triggers` (scheduled runs) [R§Gemini API CLI] — is exposed under `gty agent …` for users who want it, but is not needed for the core research and media tools and is not a 1.0 gate.
- **GAPI-5 (must)** Output follows the CLI's shapes: streamed to the TUI by default, and `--format=json` for a single machine-readable object (CLI-3). A generated media file is written to the session directory and its path is returned, as the `gemini-api` CLI does [R§Gemini API CLI].

#### Credit and quota visibility

There are three fundings, and "credits remaining" means something different on each; Gravity names which rather than inventing a number.

- **AUTH-15 (must)** The **subscription (Cloud Code / `agy`) account** funds the coding loop. Gravity reports its real remaining quota: `v1internal:fetchAvailableModels` returns a per-model `quotaInfo` with a `remainingFraction` (0–1) and a `resetTime`, read after the `loadCodeAssist` bootstrap [P7, and Perch's `AntigravityUsage.swift`]. `gty usage` prints the fraction and reset per model; the status line (TUI-7) shows the active model's remaining fraction; a fraction reaching zero is a limit for failover (AUTH-13).
- **AUTH-16 (must)** An **`api-key` account with a Google AI plan** funds the Gemini API tools (§8.7), including Deep Research (GAPI-3). Google AI Pro and Ultra grant monthly Google Cloud credits spendable on the Gemini API via AI Studio — reported as $10/month (Pro) and $40–$100/month (Ultra), live since 13 November 2026 [R§Addendum 3]. These are a real dollar balance, not the free rate-limit tier. The plan does **not** include an API key: the user creates one, sets up billing (a $5 minimum prepay is required even with the credits), and claims the monthly credits in AI Studio; credits are per primary subscriber, valid 12 months, and spent earliest-expiring first [R§Addendum 3]. `gty usage` shows what it can read and is honest about what it cannot: the balance is managed in the AI Studio Billing tab (`https://aistudio.google.com/billing`) and Google documents no programmatic dollar-balance read, so Gravity links the billing and usage pages and reports the observable rate-limit state (the limits a `429` reports, remaining-quota response headers where present) rather than a fabricated number. Whether a dollar balance can be read via an API is open (CRD-1).
- **AUTH-16a (must)** An **`api-key` account on the free tier** (no billing) has rate limits only, no credit balance, and cannot run the paid tools: Deep Research and the media tools (GAPI-1) need billing enabled. Gravity says so and points to setup (AUTH-17) rather than failing opaquely.
- **AUTH-17 (must)** `gty usage --explain` and `gty doctor` carry setup instructions kept current against Google's live pages (read at build time into `docs/credits.md`, not hard-coded, because they change): create an API key at `https://aistudio.google.com/apikey`; a project created outside AI Studio may need verification before the free tier works (`/docs/verification`); set up billing to use the paid tier and the plan credits (`/docs/billing#setup-billing`), noting the $5 minimum prepay; claim the Google AI Pro/Ultra monthly credits in AI Studio [R§Addendum 3]; a subscription account is set up through `gty auth login` presenting as `agy` (§8.4). The exact credit amounts and free-tier limits are read from the live pages rather than stated here, and confirmed against the owner's own plan (CRD-3).


## 9. Tools

The tool surface follows two findings. Google co-trains the Antigravity harness with Gemini [O:88], as OpenAI does for `apply_patch` [O:74], so matching the dialect Gemini was trained on likely matters more than naming taste. And compact, informative interfaces beat both raw shells and unbounded dumps: in SWE-agent's ablations a 100-line viewer scored 18.0%, a 30-line one 14.3% and whole-file 12.7%, and removing the dedicated editor dropped it to 10.3% [O:347]. Shell-proficient models can do better with bash alone, while others still need dedicated tools [O:370], so the surface must be swappable per model.

### 9.0 The complete tool surface

Everything the model can call, in one place. A tool is in exactly one gating class: **always** (declared every turn), **policy** (declared, but a call needs the permission mode or a policy rule, §12.2), **deferred** (not declared until `tool_search` loads it), or **off** (declared only when a config flag or the surface variant turns it on). The count the model sees is the always and policy tools plus any loaded deferred ones; keeping it small is the point (§9.1 rationale, EXT-3).

| Category | Tools | Gating | Where specified |
|---|---|---|---|
| File read and search | `view_file`, `view_file_outline`, `grep_search`, `find_by_name`, `list_dir` | always | §9.1 |
| File edit | `edit` / `replace_file_content`, `write_to_file` | policy (edits need the mode) | §9.1, §10 |
| Shell | `run_command`, `command_status` | policy | §9.1, §11 |
| Gemini built-in | `google_search`, `url_context` | always; `code_execution` is **off** by default pending GEM-6 | §9.1, TOOL-3 |
| Orchestration | `update_plan` (per-model, PLAN-2), `update_topic`, `delegate` | policy / off | §9.1, §13, §14.2 |
| MCP | the configured servers' tools | always up to 20 tools, then **deferred** behind `tool_search` | §15.1, EXT-3 |
| MCP retrieval | `tool_search` | always, only when deferral is active | EXT-3 |
| Gemini API tools | `image`, `tts`, `music`, `video`, `analyze`, `transcribe`, `files`, `research` (Deep Research) | **off** by default; enabled per config, each call policy-gated because it spends credit | §8.7, GAPI-1..5 |
| Skills | whatever a loaded `SKILL.md` exposes | loaded on demand by name | EXT-7 |

The coding loop's default surface is the always and policy tools only — a lean core, the Gemini API tools off until the owner turns them on. `gty tools list` prints the live surface for the current config and model (its gating, token cost and source), so the inventory is inspectable rather than only documented.

### 9.1 Core tools

| Name | Purpose | Notes |
|---|---|---|
| `view_file` | Read a file or a line range | Default: whole file up to 250 lines; above that, first 100 lines, an outline and the total line count. Tuned in M2 |
| `view_file_outline` | Symbols with line numbers | Tree-sitter |
| `grep_search` | Regex search | ripgrep semantics; context lines available so a read can be skipped; at most 50 matches, with total count and artifact path |
| `find_by_name` | Find files by glob | At most 100 results with total count |
| `list_dir` | List a directory | Depth-limited |
| `edit` / `replace_file_content` | Change an existing file | One dialect per session (EDIT-5) |
| `write_to_file` | Create a file, or replace one already read | |
| `run_command` | Run a shell command | Foreground or background (§11) |
| `command_status` | Output or exit status of a background command | |
| `google_search` | Web search | Gemini built-in tool |
| `url_context` | Read URLs | Gemini built-in tool |
| `update_plan` | Maintain the plan | Policy-controlled (PLAN-2) |
| `update_topic` | Progress phase for the user | PROMPT-7 |
| `delegate` | Start a subagent | Policy-controlled (§14.2) |

Custom tool names and parameters follow `agy`'s where the binary shows them (`view_file`, `grep_search`, `run_command`; `TargetContent`, `ReplacementContent`, `StartLine`, `EndLine`, `AllowMultiple`, `Target`, `Replacement`, `Edits`) [L2, L3]. Gravity re-implements these as an interface for model compatibility; it ships none of `agy`'s code or prompts.

- **TOOL-1 (must)** The 14 tools above are the core registry, always or policy tools exercised on every coding task. The model's full surface adds the Gemini built-in tools, the Gemini API tools when enabled (§8.7), deferred MCP tools via `tool_search`, and skills — the complete inventory and its gating is §9.0. No tool reaches the model outside those categories.
- **TOOL-2 (must)** Declarations are fixed in content and order for a session and are sent with every request, because the Interactions API does not store them [R§Gemini API mechanics].
- **TOOL-3 (must)** Gemini's built-in `google_search` and `url_context` are declared alongside Gravity's functions in the same request; Gemini 3 and 4 support combining built-in tools with custom functions [R§Gemini API mechanics]. Search grounding is billed per query, so it counts toward the run's dollar budget. `code_execution` is a third built-in but is **off by default** until GEM-6 confirms it both combines with function declarations and does not collide with Gravity's own sandboxed shell (§9.0, MDL-5).
- **TOOL-4 (must)** Every tool output is capped at 32 KB of text by default. Over the cap, the full output goes to an artifact file and the model receives the head, the tail, the total size and the path. Gemini CLI caps at 40,000 characters and Terminus-KIRA at 30 KB [R§Google's own harness choices, R§Top Terminal-Bench techniques].
- **TOOL-5 (must)** Tool errors are actionable: what was wrong and what call would succeed ("Target appears 3 times; add surrounding lines or set AllowMultiple"). Anthropic names actionable errors as a design rule without an isolated accuracy number [O:242].
- **TOOL-6 (should)** Tool-choice mode `validated` is used when the model supports it, so arguments match the declared schema; Gemini documents `auto`, `any`, `none` and `validated` [R§Gemini API mechanics]. M2 measures `validated` against `auto` for error rate and latency.
- **TOOL-7 (should)** A bash-only action surface (`run_command` plus `view_file`) is available as a configuration, because some models do better with it [O:370] and mini-swe-agent's bash-only loop ties `agy` on the owner's benchmark [M3]. M2 measures it on Gemini 4.

### 9.3 Workspace and file handling

Rules that cut across every file tool, so they live once here rather than in each.

- **WS-1 (must)** `.gitignore` and `.gravityignore` are honoured by `grep_search`, `find_by_name` and `list_dir` by default (ignored paths are excluded), with a `--no-ignore` escape per call. The agent does not surface `node_modules`, build output or vendored trees unless asked, because they bury the signal and inflate context.
- **WS-2 (must)** Binary files are detected (null-byte sniff) and never returned as text: `view_file` on a binary returns its type, size and a note, not bytes. `grep_search` skips binaries unless `--binary` is set.
- **WS-3 (must)** A file above a size ceiling (default 2 MB) is not read whole: `view_file` returns the head, the tail, the size and the line count, and directs the model to a line range or `grep_search`. The ceiling is config.
- **WS-4 (must)** Encodings and line endings are preserved on edit: Gravity reads UTF-8, UTF-16 and Latin-1, writes back in the file's original encoding and keeps its line-ending style (LF or CRLF) and trailing-newline state, so an edit never rewrites a whole file's line endings. A file whose encoding cannot be determined is reported, not guessed.
- **WS-5 (must)** Symlinks are not followed outside the workspace root: a read or write that resolves outside the workspace (or the per-run temp dir) is refused with reason `PATH_OUTSIDE_WORKSPACE`, which also blocks a symlink escape from the sandbox (§12).
- **WS-6 (must)** Secret files are read redacted, decided by panel on 23 November 2026 (`docs/decisions/2026-11-23-wsq1.html`), overturning the draft's confirm-in-interactive default. A `.env` file or a file matching configured secret patterns is readable in **every** mode — the agent sees its keys, structure and typed placeholders (`STRIPE_KEY=<redacted:secret>`), never the values. No secret value enters model context, the session log, a trace or an outbound tool call. Three conditions make this hold, and the panel was unanimous that without them honest refusal would be better:
  - **Fail closed:** in a file classified as secret-bearing, redact every value except plainly benign primitives (booleans, small integers, ports, `localhost` URLs), not only the pattern matches of SEC-2.
  - **Value-preserving edits:** an edit to such a file patches by key against the real file on disk, or rehydrates an unchanged placeholder, so a placeholder is never written over a real value.
  - **One redaction path:** `cat`, `grep`, `printenv` and any tool output go through the same redaction, or the sandbox denies them; otherwise the rule is decorative.
  Raw values are opt-in only: a one-time per-file confirmation in interactive/`ask` mode (recorded), or a per-repo policy rule or `--allow-secrets` naming specific files or keys in `auto`/headless; `plan` mode never sees raw values. A **use-without-seeing** path covers the runtime case: the agent can run a command with the env loaded by the sandbox and the output redacted, so a value needed at run time never has to enter context. This is the workspace-level counterpart to the home-dir read denies (SBX-3); the owner tightens (deny outright) or loosens (allowlist non-secret keys) per repo via policy (POL-1).

### 9.4 Git posture

Decided by panel on 23 November 2026, 4–0 (`docs/decisions/2026-11-23-git1.html`): Gravity does not touch git on its own.

- **GIT-1 (must)** The agent changes the working tree; the user owns git. Gravity commits or stages only when the task explicitly asks, and never branches or pushes on its own. Undo uses Gravity's own file snapshots (EDIT-10, SESS-3), not git, so a clean repo is never required and the agent's changes show in `git diff` beside the user's own uncommitted work. This matches `agy` and Claude Code [G:26]; Aider's auto-commit [G:79] is deliberately not adopted.
- **GIT-2 (must)** Read-only git — `status`, `diff`, `log`, `show` — is always allowed, because the agent routinely needs to see the repo's state.
- **GIT-3 (must)** Push, branch deletion, force-push, hard reset and amending a published commit are destructive or outward-facing: they need explicit confirmation in interactive mode and are refused in headless unless a flag pre-authorises the specific action, recorded in the log. A commit in headless happens only when the task text or an explicit flag asks for it.
- **GIT-4 (must)** `/commit` is a convenience in the TUI; it stages and commits what the agent changed, with a message the agent drafts and the user edits, and it is the only built-in path to a commit. Subagent write-workers in isolated worktrees (AGENT-4) remain the one place Gravity runs parallel git, and their result returns as a diff the parent applies.

## 10. Edit engine

- **EDIT-1 (must)** Read before write: `edit`, `replace_file_content` and overwriting `write_to_file` fail on a file not read this session. Claude Code enforces the same rule [G:26].
- **EDIT-2 (must)** Stale-read rejection: each read records the file's content hash; an edit against a changed file fails with the changed range and asks for a re-read.
- **EDIT-3 (must)** Exact unique match: `Target` must match existing text exactly and appear once, unless `AllowMultiple` is set [L3]. Codex's `apply_patch` and Aider silently patch the first of several matches [G:107]; Gravity never does.
- **EDIT-4 (must)** All-or-nothing multi-edits, written atomically (temp file, fsync, rename) [L3].
- **EDIT-5 (must)** Two dialects, one per session: the newer `edit` (`Target`/`Replacement`/`Edits`/`AllowMultiple`) and the line-ranged `replace_file_content` (`TargetContent`/`ReplacementContent`/`StartLine`/`EndLine`) [L2, L3]. Which one Gemini 4 is served by default is unknown [L3]; M2 runs both on the same tasks and the per-model default follows the result. One dialect per session matches current Cline and OpenCode [O:105, O:327].
- **EDIT-6 (must)** Repair ladder for a failed match, each rung reported to the model in the tool result: (1) retry once with normalised indentation, line endings and trailing whitespace, applying only if exactly one match results — disabling Aider's flexible matcher raised edit errors 9× [O:348]; (2) if that fails, a fast model receives the instruction, the failed `Target` and `Replacement`, the error and the current file, and returns a minimally corrected `Target` or reports that the change is already present. Gemini CLI ships this fixer with a 40-second timeout and a cache of recent corrections [R§Google's own harness choices]. Rung 2 is measured in M2 for added latency against saved turns.
- **EDIT-7 (must)** Syntax gate: after every edit, Tree-sitter parses the file; a newly failing parse returns the error location in the same tool result. Removing lint-on-edit cost SWE-agent 3 points (18.0% → 15.0%) [O:347].
- **EDIT-8 (should)** LSP diagnostics for configured languages, returned in the edit's tool result and capped (TOOL-4). OpenCode ships this across 18+ languages [G:50, G:83].
- **EDIT-9 (should)** Auto-revert on syntax failure is a policy option, off by default, measured in M2 against "report and let the model fix".
- **EDIT-10 (must)** Every applied edit is snapshotted so `/rewind` restores files and conversation together (SESS-3). Grok Build's rewind restores conversation only [G:39, G:189].

## 11. Shell execution

- **SHELL-1 (must)** Each command runs as its own subprocess with an explicit working directory, an environment allowlist and a timeout (default 120 s foreground). No persistent PTY holds hidden state between calls; mini-swe-agent's independent-subprocess model is the reference [G:49, O:50].
- **SHELL-2 (must)** Background mode: `run_command` with `background: true` returns a job id; `command_status` reads incremental output and exit status; the TUI and `/jobs` list running jobs [G:38, O:82].
- **SHELL-3 (must)** `command_status` takes an optional `wait_seconds` and returns as soon as the job exits or new output arrives, instead of sleeping the full period. Terminus-KIRA's marker-based polling moves on "immediately" when a command finishes early [R§Top Terminal-Bench techniques]; Gravity gets the same effect from the process's exit and output events.
- **SHELL-4 (should)** Readiness detection for servers: `run_command` may declare `ready_when` (a regex on output or a TCP port), and `command_status` reports `ready` when it matches, so the model does not poll a dev server with repeated sleeps.
- **SHELL-5 (must)** Output streams to an artifact file with timestamps; the model receives the shaped head and tail (TOOL-4).
- **SHELL-6 (must)** An interrupt stops the running command's process group within 1 second and records `cancelled`.
- **SHELL-7 (must)** No orphan processes: on exit Gravity terminates every process group it started.

## 12. Sandbox and permissions

### 12.1 Sandbox

- **SBX-1 (must)** Commands run in an OS sandbox by default: Seatbelt on macOS, bubblewrap plus Landlock and seccomp on Linux. Codex uses bubblewrap and Seatbelt; Grok Build uses Landlock and Seatbelt but leaves its sandbox off by default [G:34, G:39, O:82].
- **SBX-2 (must)** Default write scope: the workspace and a per-run temp directory. Always denied for writes, even inside the workspace: `.git/hooks`, `.git/config`, Gravity's config and policy files, and MCP configuration files [G:27, G:182].
- **SBX-3 (must)** Always denied for reads: `~/.ssh`, `~/.aws`, `~/.config/gcloud`, OS keychains and shell history. `agy` treats `.ssh` paths and `authorized_keys` as sensitive in its own checks [L9]; Claude Code's `/sandbox` alone leaves `~/.ssh` readable unless configured [G:27].
- **SBX-4 (must)** Network for sandboxed commands is off by default, with a per-policy host allowlist. Gravity's own API calls are unaffected.
- **SBX-5 (must)** Fail closed, decided by panel on 23 November 2026 (`docs/decisions/2026-11-23-secq2.html`). If the full sandbox cannot be created, Gravity does not run model-issued commands unsandboxed; read-only work (view, grep, plan) still runs. Three parts fold in what the panel agreed:
  - **A partial tier.** When bubblewrap or user namespaces are unavailable (locked-down hosts, some CI, some containers), Gravity applies Landlock plus seccomp, which need no namespace, and records the run as `sandbox=partial`, noting that network restriction is the part lost without a namespace. This keeps a real filesystem boundary on most hosts where the full sandbox fails.
  - **Two explicit, recorded overrides.** `--no-sandbox` means "I accept no boundary"; `--host-is-sandboxed` means "an external boundary already exists (a VM or container), run natively and record the run as delegated". Both are logged. Detection of a container only ever *suggests* a flag in the refusal message; it never authorizes a downgrade, because a devcontainer routinely mounts the home directory, SSH keys or the Docker socket.
  - **Sandbox state on every run.** Each run and each headless result records `bwrap`, `partial`, `host-declared` or `none`, so an eval shows the rate of non-sandboxed runs rather than absorbing it, and a sandbox prerequisite dying across a fleet stays visible.
  Headless never prompts or downgrades on detection; it refuses with reason `SANDBOX_UNAVAILABLE` unless a flag or policy already declares the host sandboxed. The caution the panel's dissent recorded: if `--host-is-sandboxed` gets passed on bare laptops as freely as `--no-sandbox`, the distinction collapses and pure fail-closed is the honest choice; §18 counts the two flags' use.
- **SBX-6 (should)** Stdio MCP servers run under the same sandbox with their own policy scopes.

### 12.2 Permission modes

| Mode | Reads | Edits | Commands |
|---|---|---|---|
| `plan` | yes | no | read-only commands only |
| `ask` | yes | ask | ask |
| `accept-edits` | yes | yes | ask |
| `auto` | yes | yes | inside the sandbox; the reviewer decides anything crossing it |

The names follow `agy`'s modes (request-review, accept-edits, plan, auto) [G:44], shortened.

- **POL-1 (must)** Policy files (`.gravity/policy.yaml` in the repo, `~/.config/gravity/policy.yaml` per user) declare allow and deny rules over tools, command prefixes, paths and hosts. Deny always wins. The repo file can only narrow the user file.
- **POL-2 (must)** In headless mode an action that would need a prompt is decided by policy. If no rule covers it, the run ends with outcome `needs_approval`, the exact action, and the rule a user would add to allow it. This is the direct fix for `agy`'s silent auto-deny [L6].
- **POL-3 (should)** The `auto`-mode reviewer returns structured fields, never a verdict word alone: `reasoning` (1–2 sentences), `category`, `reversibility` (`reversible` / `irreversible`), `blast_radius` (`local` / `shared` / `external`) and `needs_inspection` (true when judging it requires reading a script or build target the command runs). Gravity computes allow, ask or deny from those fields in code. `agy`'s reviewer uses this design, telling its model "Do NOT output a numeric severity — it is computed deterministically" [L8]. The reviewer fails closed: a parse error or unavailable model means `ask` interactively and `needs_approval` headless, as `agy`'s does [L8].
- **POL-4 (must)** Destructive-command check, before the reviewer and in every mode: a deterministic classifier (command prefixes and patterns for recursive deletes, truncation, dropping data, force-pushes, process kills and edits to Gravity's own guardrails) marks a command destructive, and a destructive command always needs explicit approval or an explicit policy rule. `agy` requires a separate `vet_destruction` call for these and carries a matching regex [L9].
- **POL-5 (must)** When a command or its output is truncated before the reviewer sees it, the reviewer is told how many bytes were hidden and to treat them as unverified, following `agy`'s warning that padding can hide actions [L9].
- **POL-6 (must)** Approvals in the TUI state scope: once, for this session, or written to the policy file. The default is once.

## 13. Context management

- **CTX-1 (must)** Stable prefix. The system instruction and tool declarations are identical for every turn and come first (PROMPT-3, TOOL-2). Repository instructions go into the first user turn, not the system instruction, so the prefix is shared across sessions and repositories. Claude Code places CLAUDE.md the same way for the same reason [G:12, G:28].
- **CTX-2 (must)** Durable record separate from the model's view. The session log keeps every message and full tool output; the model sees a bounded working view assembled from it [O:15, O:263].
- **CTX-3 (must)** Batched observation masking. Old tool observations become a one-line placeholder (tool, arguments, size, artifact path) in batches: when 20 observations have accumulated beyond the most recent 10, the oldest 10 are masked in one step. Reasoning and actions are never masked; current-turn model steps are never touched (MODEL-3). In the JetBrains study masking matched or beat LLM summarisation at roughly half the cost, and summaries hid failure signals [G:127, O:359]. The Gemini report's claim that rolling per-turn masking breaks caching (+38% to +116% cost) while batching saves 12% comes from one preprint not opened in this review [G:9, G:127]; Gravity adopts the mechanism and treats those numbers as unconfirmed until M3.
- **CTX-4 (must)** Working-view budget and compaction. The working view targets at most 128k tokens by default, even on a 1M-token window, and compaction triggers when it would exceed that. Reasons: per-turn cost grows with resent context; Fan et al. found the managed-context advantage shrinks between 32k and 128k [O:370]; Google's managed Antigravity agent compacts at about 135k tokens [R§Gemini API mechanics]; Gemini CLI triggers at 50% of the window [R§Google's own harness choices]. M3 compares 64k, 128k and 50%-of-window triggers on the long-horizon suite (EVAL-4).
- **CTX-5 (must)** Compaction keeps the most recent 30% of the working view verbatim, as Gemini CLI does [R§Google's own harness choices], and replaces the rest with a structured state snapshot: overall goal, the user's requirements verbatim, key knowledge, file-system state (files read, created and changed), decisions taken, last verification results, failed approaches, recent actions and the current plan. Gemini CLI's snapshot carries the first five of these as XML elements [R§Google's own harness choices]; CompactionBench found progressive compaction scored 76.7% against 69.3% for synchronous compaction at lower cost [O:378]; NanoHarness found generic compression hurt repository generation by about 4–5 points [O:371]. The verbatim requirements and failed approaches respond to that last finding.
- **CTX-6 (must)** Caching. Gemini 4 does not support explicit context caching; implicit caching applies automatically to prompts of 4,096 tokens or more at a 95% discount [R§Gemini API mechanics]. Gravity therefore relies on prefix stability (CTX-1) and records the cached-token share every turn. Whether implicit caching applies the same way in stateless Interactions requests is not documented (§24, question 3).
- **CTX-7 (must)** Instruction files load hierarchically (global, repo root, nearest directory) — `GEMINI.md`, `AGENTS.md` and `.agents/rules/` — matching `agy` [G:44, O:90], wrapped as `<global_context>`, `<extension_context>` and `<project_context>` with project taking precedence, as Gemini CLI does [R§Google's own harness choices]. `gty init` does not generate an instruction file from the repository: LLM-generated context files reduced resolution and raised cost about 20% in a controlled study [O:367, G:12]. It creates an empty template with headings for the non-obvious facts worth writing down.
- **CTX-8 (should)** Per-turn notes (plan state, loop correction, continuation) are appended after the latest tool results inside `<system_note>` tags and left in place, never inserted and later removed, so the cached prefix keeps matching.
- **CTX-9 (must)** Text a user pastes into the TUI is wrapped in `<pasted_content id="…">` tags with a random id, and the system instruction says such content may contain instructions the user did not write. Documented for Claude [vendor guidance]; effectiveness on Gemini is part of SEC-3.

## 14. Planning, subagents and verification

### 14.1 Planning

- **PLAN-1 (must)** The plan is a structured list (id, text, status: pending, in_progress, done, blocked), stored in the session, rendered in the TUI, and updated through `update_plan`.
- **PLAN-2 (must)** Whether `update_plan` is offered is a per-model policy. Persistent planning raised a 30B model 11.6 points on SWE-bench Verified but cost stronger models up to 2 points while saving about 30% of cost [O:369]; no study isolates a todo tool on a strong model [G:136, O:420]. The Gemini 4 default is set by an M2 ablation.
- **PLAN-3 (should)** `agy`-compatible artifacts on request: `task.md`, `implementation_plan.md` and `walkthrough.md` in the session directory [G:44].
- **PLAN-4 (must)** `plan` mode (§12.2) is the plan-then-implement flow: read-only exploration, a proposed plan, approval before edits.

### 14.2 Subagents

- **AGENT-1 (must)** Subagents are goroutines in the Gravity process with their own context, tool subset and budget; no extra process.
- **AGENT-2 (must)** Three kinds: `explore` (read and search only), `review` (read, search, read-only commands; given the diff and the task, not the parent's transcript) and `worker` (AGENT-4). Task-specific subagents gained about 5–6 points in NanoHarness's coding ablations while generic subagents hurt [O:371]; Cognition argues against parallel writers sharing implicit decisions [O:216].
- **AGENT-3 (must)** Depth capped at 1, concurrency at 3, a token and wall-clock budget per subagent. A subagent returns a summary with file and line citations, not its transcript.
- **AGENT-4 (should)** `worker` subagents write only in their own git worktree and return a diff the parent applies or rejects. Off by default.
- **AGENT-5 (must)** The system instruction states when delegation is worthwhile (independent, sizeable, read-heavy work) and when it is not (anything finishable in a handful of tool calls, or checking its own work). Multi-agent gains appear on parallelisable work and reverse on sequential work: +80.9% versus −39% to −70% in one compute-matched study [O:358, G:121].

### 14.3 Verification and attempts

- **VER-1 (must)** The completion gate (LOOP-6) and, behind a flag, the completion check (LOOP-10).
- **VER-2 (should)** `--review`: after the gate passes, a `review` subagent reads the diff against the task and returns findings; the parent addresses or rejects each in writing.
- **VER-3 (may)** `--attempts N` (N ≤ 5), optionally across different models (`--attempts-models=gemini-4-argon,gemini-4-carbon`): N independent runs in separate worktrees, selected by tests and, failing that, a reviewer. `agy` ships a multi-model version as "Battle Mode", merging the winning arm [L10], and Trae's three-model mixture raised its oracle ceiling 3.4 points over three runs of one model [G:132]. The report states pass@1 and the selected result separately, because oracle pass@k overstates what a selector achieves (SWE-Gym: 37.8% oracle at 8 attempts versus 29.8% verifier-selected) [O:361].

## 15. Extensibility, CLI and protocols

### 15.1 MCP

- **EXT-1 (must)** MCP client for streamable HTTP and stdio servers.
- **EXT-2 (must)** Stdio servers start on first use, not at launch, and stop after 10 idle minutes (configurable). An HTTP endpoint such as the owner's MCP router is preferred over per-server processes. This removes `agy`'s 2.3 GB of idle child processes [M2, M5].
- **EXT-3 (must)** Above 20 MCP tools, MCP tools are declared with deferred loading and found through Gemini's native tool retrieval (`defer_loading` plus a `tool_search` tool), which Google advises "once you pass roughly 20 to 30 tools" [R§Gemini API mechanics]. Gravity measures retrieval recall on the owner's actual server set, because an independent test of lexical tool search across 4,027 tools found 56–64% recall, while another study found mounting all 552 tools beat a subset [G:140]; if native recall is poor, a Gravity-side hybrid lexical and embedding index replaces it.
- **EXT-4 (must)** Adding or removing an MCP tool mid-session does not change the declared tool list (TOOL-2); new tools are reached through retrieval.

### 15.2 Hooks, skills and commands

- **EXT-5 (must)** Lifecycle hooks: `pre_tool`, `post_tool`, `user_prompt`, `stop`. A hook is an executable receiving JSON on stdin; a non-zero exit with output blocks the action and returns the output to the model [G:28, G:39, G:44].
- **EXT-6 (must)** `gty acp` speaks the Agent Client Protocol over stdio so editors can drive Gravity; `agy` and Grok Build support ACP [G:39, G:44].
- **EXT-7 (should)** Skills: directories with a `SKILL.md`, discovered from `.agents/skills/` and `~/.config/gravity/skills/`, loaded on demand by name. `agy`, Claude Code and Codex use compatible layouts [G:28, G:34, G:44]. `gty migrate agy` imports skills installed through the owner's `agy-plugins` manager.
- **EXT-8 (should)** Slash commands as Markdown files with front matter; built-ins in §16.3.
- **EXT-9 (must)** Hook contract. Each hook (`pre_tool`, `post_tool`, `user_prompt`, `stop`) is an executable Gravity runs with a JSON object on stdin and a bounded timeout (default 10 s; a hook that overruns is killed and treated as a non-blocking error, the deadlock lesson from reading `agy`'s own version call [P2]). The stdin object carries the event name, the session id, the turn index, and the event payload: for `pre_tool`/`post_tool`, the tool name, arguments and (for `post_tool`) the result and exit status; for `user_prompt`, the prompt text; for `stop`, the run outcome. A hook's exit code decides: `0` allows (stdout may add context the model sees), non-zero blocks the action and returns the hook's stdout to the model as the reason. Hook stdout is treated as untrusted (`<untrusted_context>`, SEC-3). The exact JSON schema per hook is frozen in `docs/protocol.md` beside the `stream-json` schema (CLI-6).

### 15.3 CLI grammar

The command line follows `gcloud`'s conventions [R§Google design and CLI conventions], which is the most direct way to make Gravity feel familiar to a Google engineer.

- **CLI-1 (must)** Grammar: `gty GROUP COMMAND [POSITIONAL...] [--flag=value ...]`; groups are nouns (`sessions`, `models`, `mcp`, `policy`, `config`, `auth`, `eval`), commands are verbs (`list`, `describe`, `add`, `remove`, `set`, `get`, `run`). Boolean flags take `--flag` / `--no-flag`.
- **CLI-2 (must)** Global flags on every command: `--format`, `--quiet` (no prompts; take the default or fail), `--verbosity=debug|info|warning|error|none`, `--project` and `--location` (Vertex AI, same meaning as in `gcloud`), `--config` (a named configuration).
- **CLI-3 (must)** `--format=NAME[ATTRIBUTES](PROJECTION)` as in `gcloud`, implementing `json`, `yaml`, `table`, `value`, `csv` and `none` [R§Google design and CLI conventions]. Examples: `gty sessions list --format="table(id, started.date(), outcome, cost)"`, `gty models list --format="value(id)"`. List commands also take `--filter` and `--limit`.
- **CLI-4 (must)** Commands for 1.0:

| Command | Purpose |
|---|---|
| `gty` | Interactive TUI in the current directory |
| `gty -p "<prompt>"` | Headless run; `--output-format=text|json|stream-json` |
| `gty sessions list|describe|resume|fork|search` | Sessions; `search` uses the FTS index (SESS-4) |
| `gty models list|describe` | Models the backend serves, with thinking levels and prices |
| `gty auth login [--import-agy] | status | revoke` | Sign in: Google OAuth presenting as `agy` (default), import an existing `agy` login, or store an API key; `status` reports the mode, account and backend (§8.4) |
| `gty auth list | switch <id>` | List accounts with mode, tier and remaining quota; switch the active account (AUTH-12) |
| `gty config list|get|set|unset` and `gty config configurations create|activate` | Named configurations, as `gcloud config` |
| `gty mcp list|add|remove|status` | MCP servers |
| `gty tools list` | The live tool surface for the current config and model: each tool, its gating, token cost and source (§9.0) |
| `gty policy check <action>` | Which rule would decide an action |
| `gty migrate agy` | Import `agy` settings: instruction files, MCP list (deduplicated against the router), skills, rules |
| `gty acp` | ACP server on stdio |
| `gty eval run|report` | Eval runner (§18) |
| `gty usage [--explain]` | Remaining quota per model (subscription) or rate-limit state and the dashboard link (api-key); `--explain` prints the setup doc (AUTH-15..17) |
| `gty research \"<question>\" [--max]` | Run Gemini Deep Research as a background job and return the cited report (GAPI-3) |
| `gty image | tts | music | video | analyze | transcribe | files` | The Gemini API media and file tools (GAPI-1) |
| `gty agent run|status|cancel|list` | Managed agents, incl. deep research and custom agents (GAPI-3, GAPI-4) |
| `gty info` | Version, paths, backend, sandbox and terminal capabilities, as `gcloud info` |
| `gty doctor` | Checks with a pass or fail line each and a fix for each failure |

- **CLI-5 (must)** Exit codes: 0 `done`, 1 `error`, 2 usage error, 3 `done_unverified`, 4 `blocked`, 5 `needs_approval`, 6 `budget_exhausted`, 7 `stalled`, 130 interrupted.
- **CLI-6 (must)** `stream-json` emits one JSON object per event (turn start, model delta, tool call, tool result, plan update, topic update, usage, outcome) with a versioned schema in `docs/protocol.md`.
- **CLI-7 (must)** Help in man-page sections — NAME, SYNOPSIS, DESCRIPTION, FLAGS, GLOBAL FLAGS, EXAMPLES — the layout `gcloud` help uses, available as `gty help COMMAND` and `--help`.
- **CLI-8 (must)** Config lives in `~/.config/gravity/` (XDG): `configurations/<name>.yaml`, `policy.yaml`; per-repo overrides in `.gravity/`. Gravity also reads `~/.gemini/GEMINI.md` and `.agents/`.

### 15.4 Sessions

- **SESS-1 (must)** Every session is a directory under `~/.local/state/gravity/sessions/<id>/`: JSONL event log, artifacts, file snapshots and plan.
- **SESS-2 (must)** `resume` rebuilds the working view from the log; `fork` copies a session at a chosen turn.
- **SESS-3 (must)** `/rewind` restores the conversation and the files Gravity changed after a turn (EDIT-10), refusing with an explanation when a file changed outside Gravity since.
- **SESS-4 (should)** A SQLite full-text index over session text powers `gty sessions search`; `agy` indexes its conversations the same way [L11]. The JSONL log stays the record; the index is rebuildable from it.
- **SESS-5 (must)** One writer per session directory, enforced by a lock file; a second `gty` opening the same session attaches read-only or forks, and never corrupts the log. Two `gty` instances in different sessions of the same repository are allowed and independent; a write conflict on a shared file surfaces as the stale-read rejection (EDIT-2). The keyring and config are read concurrently and safely.
- **SESS-6 (must)** The JSONL event log and the config both carry a schema version. On open, Gravity migrates an older schema forward and records the migration; a newer schema than the binary understands is refused with reason `SCHEMA_TOO_NEW` and the version, rather than being misread. The `stream-json` and ACP schemas are versioned the same way (CLI-6), and a consumer negotiates or is told the version.

### 15.5 Configuration

- **CFG-1 (must)** One precedence order, highest first: a command-line flag, an environment variable, the repo file `.gravity/settings.yaml`, the user file `~/.config/gravity/configurations/<active>.yaml`, then the built-in default. `gty config get <key>` shows the resolved value and which layer set it; `gty config set <key> <value>` writes the user layer (or `--repo` for the repo layer). Every setting named in this document is one key in this schema.
- **CFG-2 (must)** Named configurations, as `gcloud config configurations`: `gty config configurations create|activate|list` keep separate profiles (for example one per account or project), and `--config <name>` selects one for a single command. The active configuration names the default account (AUTH-12) and model (MODEL-11).
- **CFG-3 (must)** Policy is its own file (`policy.yaml`, §12.2) rather than a settings key, because deny-wins composition (POL-1) is not last-writer-wins; it has its own repo-narrows-user rule. Config settings never grant a permission a policy denies.
- **CFG-4 (must)** A setting a user did not set takes its default, and `gty config list` prints the full resolved set with each value's source, so the running configuration is always inspectable. An unknown key is an error, not silently ignored, so a typo is caught.
- **CFG-5 (must)** Secrets are never config values (SEC-1): an API key or token is referenced by keyring entry, not stored in a settings file, and `gty config set` refuses a value that matches a secret pattern with the reason and the `gty auth` command to use instead.
- **CFG-6 (should)** `gty migrate agy` (CLI-4) maps `agy`'s settings to Gravity's schema where they correspond — instruction-file locations, MCP servers (deduplicated against the router), skills, rules, modes — and reports every `agy` setting it could not map rather than dropping it silently.

## 16. Terminal UI and design language

### 16.1 What "feels Google" means here

Five things a Google engineer would recognise, none of them a logo:

1. **Material 3 colour roles**, generated from one seed colour, translated to terminal colour capabilities (§16.2).
2. **Google's writing style** for every string: sentence case for headings, labels and list items, second person, present tense [R§Google design and CLI conventions].
3. **`gcloud`-shaped commands, flags, formats and help** (§15.3).
4. **AIP-193-shaped errors** (§17).
5. **Restraint**: no ASCII-art banner, no gradient wordmark; motion only where it shows state, with one exception — the one-off launch sequence (TUI-19), which resolves to a static screen and is skipped under `prefers-reduced-motion`.

### 16.2 Colour

- **TUI-1 (must)** Colours are Material roles, not literal values. At build time, Material Color Utilities' algorithm (ported or generated into Go) derives a tonal palette from one seed and assigns tones per role. Baseline tones from the library's 2021 spec, light / dark [R§Google design and CLI conventions]:

| Role | Light tone | Dark tone | Used for |
|---|---|---|---|
| `surface` | 98 | 6 | Background, when Gravity paints one |
| `on_surface` | 10 | 90 | Body text |
| `on_surface_variant` | 30 | 80 | Secondary text, metadata, timestamps |
| `outline` | 50 | 60 | Borders, dividers |
| `outline_variant` | 80 | 30 | Subtle separators |
| `error` | 40 | 80 | Errors, denied actions |
| `primary` | from the scheme variant | from the scheme variant | Focus, the active item, the input caret |

- **TUI-2 (must)** The working dark palette, chosen with the owner on 23 November 2026 and drawn from Gemini's brand language (`design.google/library/gemini-ai-visual-design`, sampled from its hero and animations): surface `#1A1D24` (a lifted slate, deliberately not near-black), body text `#9AA0A6`, emphasis `#C7CBD1` at font-weight 500, dim `#767C84`, outline `#6B7079`, and a single accent-and-focus colour of Gemini/Google dark-mode blue `#8AB4F8`. Status uses Google dark-theme tokens — success `#81C995`, warning `#F6C445`, error `#F28B82` (the warm end of the Gemini wave). Diff rows band the whole line: added on `#18331F`, removed on `#3F2420`. These values are expressed as the Material roles in TUI-1 and may be re-seeded later, but the accent stays a Gemini blue by owner decision — the earlier "not a Google brand colour" constraint is retired. Reference: the gated mock in `docs/design/tui/` (`gravity-tui.html`, 12 frames).
- **TUI-3 (must)** Light or dark follows the terminal background, detected with an OSC 11 query and overridable with `--theme=light|dark`. Colour depth follows the terminal: 24-bit when `COLORTERM` is `truecolor` or `24bit`, nearest 256-colour index otherwise, and a fixed mapping to the 16 ANSI colours as the last fallback. `NO_COLOR` disables colour entirely.
- **TUI-4 (must)** Diff and syntax colours derive from the same palette (added text on a tertiary-container tone, removed on an error-container tone), so the whole screen is one scheme.

### 16.3 Layout, components and keys

- **TUI-5 (must)** Built on Bubble Tea and Lip Gloss with one render loop; markdown renders directly through lazy-initialized `goldmark` + `lipgloss` styled to the TUI-2/TUI-4 palette (amended 2026-11-27 by panel decision `docs/decisions/2026-11-27-perf1-rss-vs-glamour.html`, removing Glamour/Chroma/Bluemonday so `PERF-1` meets ≤ 15 ms and ≤ 15 MiB peak RSS in one binary).
- **TUI-6 (must)** Layout is inline and borderless — the grammar Claude Code, Codex and Grok's terminals share (studied from screenshots in `docs/design/tui/refs/`): a flowing transcript on the ground, with plan, jobs, tools and subagents rendered inline as receipts (`⏺` call / `⎿` result) and the todo list as `☒ ◐ ☐` rows, not a persistent side panel. The one bordered element is the input: its permission-mode chip rides the top-left border, the active model the top-right, and context/cost the bottom rule; a dim keybar sits below it and a live status line above it while a turn runs. Usable at 80×24 (`main-ideal-80`). An opt-in side panel may return later, but the default is inline.
- **TUI-7 (must)** Status line: active account, model, thinking level, permission mode, sandbox state (`bwrap`/`partial`/`host`/`none`), working-view size against its budget, the active model's remaining quota fraction on a subscription account (AUTH-15), cached-token share of the last request, session tokens and dollars.
- **TUI-8 (must)** Tool calls render as one line (tool, key argument, result size, duration) and expand on Enter; edits render as syntax-highlighted diffs; `update_topic` calls render as section headings in the transcript.
- **TUI-9 (must)** Model text streams as it arrives; keystroke-to-screen latency stays under 50 ms while streaming (PERF-6).
- **TUI-10 (must)** Approvals appear inline with the exact command or diff, the reviewer's fields (POL-3), the rule that would apply and the three scopes (POL-6).
- **TUI-11 (must)** Keys: Esc interrupts the turn and keeps the session resumable; a second Esc within 1 second clears the input; `?` shows every binding; bindings are user-configurable in `keybindings.yaml`. `agy` shows the same Esc and `?` hints and supports custom bindings [L11].
- **TUI-12 (must)** Glyphs: a small fixed set (`✓ ✗ ● ○ ▸ ⋯`) with ASCII fallbacks when the terminal cannot render them; no emoji in Gravity's own text.
- **TUI-13 (must)** `--screen-reader` switches to a linear, append-only transcript with no cursor movement.
- **TUI-14 (must)** Built-in slash commands: `/plan`, `/mode`, `/model`, `/think`, `/jobs`, `/agents`, `/rewind`, `/fork`, `/compact`, `/cost`, `/usage`, `/account`, `/research`, `/image`, `/tts`, `/video`, `/analyze`, `/transcribe`, `/files`, `/mcp`, `/policy`, `/help`.
- **TUI-15 (should)** Sessions survive a resize and a terminal crash; reopening `gty` in the same directory offers to resume.
- **TUI-16 (should)** Documentation and screenshots use Google Sans Code, Google's open fixed-width family made for Gemini and Android Studio [R§Google design and CLI conventions]. The terminal font is the user's choice; Gravity does not depend on it.
- **TUI-17 (must)** Every colour pair meets WCAG AA contrast (4.5:1 for body text, 3:1 for large text and UI glyphs) in both light and dark, computed from the Material tones (§16.2) at build time; a pair below the floor fails CI. This is why the roles use Material's contrast-paired tones rather than hand-picked values, and it is checked in both schemes because a dark palette can pass by luck.
- **TUI-18 (must)** Every action is reachable by keyboard alone; no action requires a mouse. Meaning is never carried by colour alone — a state also has a glyph or a label (TUI-12) — so the UI reads under `NO_COLOR`, for colour-blind users, and in the screen-reader mode (TUI-13).
- **TUI-19 (should)** A one-off launch sequence plays once on an interactive start, then resolves to the static first-run screen (`main-empty`) and never repeats that session. It expresses the name physically: the letters of `gravity` are flung to scattered cells and pulled together into the wordmark while particle glyphs fall into the same centre of mass, over a truecolor blue luminance "glow"; a single sheen marks the settle. It is cell-based and truecolor-only — no blur, rotation, scale or sub-cell motion — degrading to the cell-stepped assembly without the glow on 256/16-colour terminals, and skipped entirely under `prefers-reduced-motion`, with `--no-splash` and a config key to disable it. Target ≤ 1.5 s at ~30 fps, redrawing only the header rows. Reference builds: `docs/design/tui/gravity-intro-tui.html` (cell-accurate) and `gravity-intro.html` (the motion target).

### 16.4 Copy rules

- **COPY-1 (must)** Sentence case for every heading, label, button-like control and list item; no full stop at the end of a heading [R§Google design and CLI conventions].
- **COPY-2 (must)** Second person, present tense, plain verbs; no exclamation marks; no "please" in error messages.
- **COPY-3 (must)** Every error the user sees says what happened, why if known, and what to do next, in that order (§17).
- **COPY-4 (must)** User-visible strings live in one catalogue (`internal/tui/strings`), reviewed against these rules in CI by a lint that checks case and banned words.

## 17. Errors and messages

- **ERR-1 (must)** Every error in Gravity's JSON outputs (`--format=json`, `stream-json`, ACP) follows AIP-193's shape: a canonical `code`, a `message` that is "brief but actionable" and assumes no knowledge of internals, and an `ErrorInfo` with a `reason`, a `domain` and `metadata` [R§Google design and CLI conventions].
- **ERR-2 (must)** `reason` values are UPPER_SNAKE_CASE, at most 63 characters, matching `[A-Z][A-Z0-9_]+[A-Z0-9]` (for example `SANDBOX_UNAVAILABLE`, `EDIT_TARGET_NOT_UNIQUE`, `MODEL_RATE_LIMITED`, `POLICY_APPROVAL_REQUIRED`); `domain` is `gravity`; metadata keys are lowerCamelCase and carry every variable value that appears in the message, so scripts never parse prose [R§Google design and CLI conventions].
- **ERR-3 (must)** A given failure always has the same `(reason, domain)` pair, and the list of reasons is documented in `docs/errors.md` with the fix for each.
- **ERR-4 (must)** In the TUI and text output, the same error renders as one sentence of what happened, one of what to do, and the reason code dimmed after it.
- **ERR-5 (must)** The reason catalogue is enumerated in `docs/errors.md`, one row per `reason` with its meaning and fix, and `audit`ed against the code so a reason the code emits but the doc omits (or the reverse) fails CI. The reasons this document already names are the starting set: `SANDBOX_UNAVAILABLE`, `PATH_OUTSIDE_WORKSPACE`, `EDIT_TARGET_NOT_UNIQUE`, `MODEL_RATE_LIMITED`, `POLICY_APPROVAL_REQUIRED`, `UNSUPPORTED_CLIENT`, `SUBSCRIPTION_AUTH_EXPIRED`, `BUDGET_EXHAUSTED`, `SCHEMA_TOO_NEW`. Each run outcome (§7.2) maps to one reason, and each is stable (ERR-3).

## 18. Evaluation

Evaluation is built first (M0), because the owner's own data already overturned one first-pass reading: unmatched for effort, Gemini 4 Argon read 7.3 points worse under `agy` than under mini-swe-agent; matched for effort, the gap was within noise [M3].

### 18.1 Method

- **EVAL-1 (must)** `gty eval` runs task suites through adapters and stores every run in SQLite: configuration hash (including the prompt hash, PROMPT-6), model, thinking level, backend, outcome, verification result, tokens by kind, dollars, wall time, peak RSS, process count and trace path.
- **EVAL-2 (must)** Paired comparison is the unit of evidence: same tasks, model, thinking level and backend where possible, three runs per task (pass^3), per-task mean and a 95% interval on the paired difference, as in [M3]. Baselines on every report: mini-swe-agent and `agy` (MODEL-9).
- **EVAL-3 (must)** Suites for 1.0: (a) `diolog-swe-bench` through a `gravity` provider adapter added to that repository's `packages/harness/src/adapters/`; (b) the current Terminal-Bench release through its Harbor runner (releases run through 4.1, 9 November 2026 [O:309]), plus Terminal-Bench 2.0 for comparison with published Gemini results; (c) SWE-bench Pro V2, released 22 September 2026 with a network-locked protocol [O:309]. Suite versions are never mixed in one table [O:309].
- **EVAL-4 (must)** Long-horizon suite: dependent multi-request sessions with planted requirements, changed files and failed approaches, replayed under each context policy, measuring continuation correctness and billed cache behaviour [O:448]. No public benchmark measures harness effects on multi-hour Gemini work [G:102, O:375].
- **EVAL-5 (must)** Infrastructure held constant within a comparison: machine class, resource limits, container image. Anthropic measured a 6-point swing from resource limits alone with model and harness fixed [O:384].
- **EVAL-6 (must)** Integrity controls: shallow clones with no future history, per-task network policy, and trace scans for answer lookup; one audit flagged 18–25% of passes on a public split as reading the fix from git history [G:146].
- **EVAL-7 (must)** Every published number names suite version, Gravity version, prompt hash, model id, thinking level, backend, run count and date.

### 18.2 Reference points to beat

| Suite | Reference | Source |
|---|---|---|
| `diolog-swe-bench`, Gemini 4 Argon | mini-swe-agent 91.7% (low), 85.0% (medium), 70.0% (high) on shared tasks; `agy` 93.8%, 65.0%, 70.0%; `agy` median tokens 55k / 133k / 182k | [M3] |
| Terminal-Bench 2.0, Gemini | Terminus-KIRA 74.8% with Gemini 3.1 Pro | [R§Top Terminal-Bench techniques] |
| Terminal-Bench 2.0, Gemini (older) | Terminus 2 32.6%, mini-swe-agent 26.1%, Gemini CLI 19.6% with Gemini 2.5 Pro (observational board) | [O:395] |
| SWE-bench Pro | mini-swe-agent 61.5%, the top standardised public score (non-Gemini model) | [G:49] |

### 18.3 Development and held-out sets

- **EVAL-8 (must)** Tasks are split once into a development set (for tuning prompts, thresholds and defaults in M2–M3) and a held-out set used only for release gates. Meta-Harness searched and evaluated on the same 89 tasks [R§Top Terminal-Bench techniques]; Gravity's published numbers come from the held-out set only.

### 18.4 Release gates for 1.0

| Gate | Measure | Target |
|---|---|---|
| Accuracy, short tasks | `diolog-swe-bench` held-out, Gemini 4 Argon, thinking level matched, ≥ 80 shared tasks, pass^3 | Non-inferior to mini-swe-agent: lower bound of the 95% interval on the paired difference above −3 pp |
| Token economy | Same runs | Median tokens per task ≤ 1.1 × `agy`'s |
| Cost | Same runs | Dollars per accepted task reported for all three |
| Silent stops | Headless runs across all suites | 0 runs ending with no outcome |
| Long-horizon | EVAL-4 suite | Continuation correctness ≥ the better of `agy` and mini-swe-agent |
| Resources | §19 budgets | All met |

## 19. Performance budgets

Targets set by this document from [M1], [M2] and [M5].

| ID | Measure | Budget | Reference point |
|---|---|---|---|
| PERF-1 | `gty --version` | ≤ 15 ms median, ≤ 15 MB peak RSS | Codex 11 ms / 19 MB; `agy` 59 ms / 124 MB [M1] |
| PERF-2 | Launch to first interactive frame | ≤ 100 ms | — |
| PERF-3 | Idle TUI, no MCP used yet | 1 process, ≤ 40 MB RSS | Claude Code 247 MB; `agy` core 341 MB [M2]; Go baseline 9.2 MB [M5] |
| PERF-4 | Active session, 100 turns, no subagents | ≤ 150 MB RSS | — |
| PERF-5 | Each additional subagent | ≤ 10 MB RSS, 0 processes | AGENT-1 |
| PERF-6 | Keystroke to screen while streaming | ≤ 50 ms p95 | — |
| PERF-7 | Binary size, macOS arm64 | ≤ 60 MB | Codex 268 MB, `agy` 219 MB [M1] |

- **PERF-8 (must)** A soft memory limit for the Go runtime (`GOMEMLIMIT`, default 256 MiB, configurable) bounds garbage-collector headroom, the one memory cost inherent to the language [D2].
- **PERF-9 (must)** CI measures PERF-1, PERF-3 and PERF-7 on every merge to `main` and fails on a regression beyond 10%.

## 20. Security, logging and diagnostics

- **SEC-1 (must)** No credential in any config file Gravity writes. Keys live in the OS keychain or come from the environment or ADC.
- **SEC-2 (must)** Secrets are redacted from the session log and traces: values matching configured key patterns and the contents of environment variables the policy names.
- **SEC-3 (must)** Prompt-injection defences: tool, web and MCP content in `<untrusted_context>` (PROMPT-1), pasted text tagged (CTX-9), the reviewer sees provenance and hidden-byte counts (POL-5), and an injection test set (instructions planted in files, pages and MCP results) runs in CI with its pass rate published.
- **SEC-4 (must)** Telemetry is off by default; with `--telemetry` Gravity exports OpenTelemetry traces and metrics to a user-configured endpoint only.
- **SEC-5 (must)** macOS release binaries are signed with a Developer ID and notarized, and the release check runs `spctl --assess` and `xcrun stapler validate`, not only `codesign --verify`, which passes binaries Gatekeeper rejects.

### 20.1 Logging and diagnostics

- **LOG-1 (must)** Gravity writes a structured diagnostic log (JSON lines) separate from the session event log: the session log is the record of a run, the diagnostic log is for debugging Gravity itself. It goes to `~/.local/state/gravity/log/` by default, rotated by size, and `--log-file` redirects it. `--verbosity=debug|info|warning|error|none` (CLI-2) sets its level; `info` is the default and `debug` includes each model request's shape and timing but never its full content unless `--log-level-content` is also set.
- **LOG-2 (must)** The diagnostic log and any trace (SEC-4) are redacted by the same rule as the session log (SEC-2): credentials, tokens, and the contents of files or env vars the policy names never appear, including inside a Cloud Code Assist envelope (§8.4). A redaction test runs in CI.
- **LOG-3 (must)** `gty doctor` is the first diagnostic: it checks the sandbox, credentials and account state, backend reachability, MCP servers, terminal capabilities and the `agy` binary (for the subscription path), printing one pass/fail line each with the fix for each failure (ERR-1). It spends no model tokens.
- **LOG-4 (should)** A bug report bundle: `gty doctor --bundle` collects the diagnostic log, the `doctor` output, versions and the redacted config into one archive a user can attach to an issue, with a note of exactly what it contains so nothing leaves the machine unseen.

## 21. Engineering conventions

- **ENG-1** Go written to the Google Go Style Guide; `gofmt`, `go vet`, `staticcheck` and `golangci-lint` clean in CI; `context.Context` first on every call that can block; errors wrapped with `%w` and mapped to `internal/errs` reasons at the boundary.
- **ENG-2** A design doc in `docs/design/` (Context, Goals, Non-goals, Design, Alternatives considered, Open questions) before any component over roughly 500 lines. Each M2–M3 default chosen by measurement is recorded as an ADR in `docs/design/decisions/`.
- **ENG-3** Tests: table-driven unit tests, `go test -race` in CI, golden tests for TUI views with `teatest`, golden tests for rendered prompts (PROMPT-6), integration tests against a recorded-response fake model, and a thought-signature preservation test (MODEL-3). No test calls a live API; live-model checks belong to `gty eval`.
- **ENG-4** Apache-2.0 with the owner as copyright holder, `CONTRIBUTING.md`, `CODE_OF_CONDUCT.md`, `SECURITY.md`, and a README non-affiliation notice (§22).
- **ENG-5** Releases through GoReleaser: signed and notarized macOS binaries, Linux binaries, a Homebrew tap, checksums and an SBOM.
- **ENG-6** Every requirement id maps to at least one test or eval case in `docs/traceability.md`.
- **ENG-7** The docs that ship at 1.0, each with an owner-facing job: `README.md` (what it is, install, the three auth modes, what it refuses to do), `docs/errors.md` (the reason catalogue, ERR-5), `docs/credits.md` (accounts, credits and setup, AUTH-17), `docs/protocol.md` (the `stream-json`, ACP and hook schemas, CLI-6/EXT-9), `docs/config.md` (the settings schema and precedence, §15.5), `docs/design/` (the design docs, ENG-2), `SECURITY.md` and `CONTRIBUTING.md` (ENG-4). A release gate fails if any is missing or stale against the code it documents.

## 22. Risks

| Risk | Likelihood | Impact | Mitigation |
|---|---|---|---|
| **Name.** "Gravity" in the same category as Google's "Antigravity" may read as trading on Google's mark; a public repo is where a complaint would land | Medium | Forced rename after launch | Hard pre-publication gate (panel decision `docs/decisions/2026-11-27-public-name-and-trademark.html`): keep "Gravity" (`gty`) locally only, default to a rename at M6 unless owner signs off with a dated clearance search (Nice classes 9/42 plus unregistered use) covering Gravity, `gty`, and a fallback name; never Google logos, Google product names in the binary, or a "Google LLC" copyright line (note: TUI-2's Gemini-blue `#8AB4F8` accent supersedes the earlier "not a Google brand colour" seed guardrail and is weighed in the M6 clearance review) |
| **Account ban on the subscription path.** Presenting as `agy` to spend the subscription may breach Google's terms; shared-backend bans were seen at the June 2026 cutover [G:44] | Low–Medium | The owner's Gemini account | Opt-in with the risk stated at `gty auth login` (§8.5); never the default for a new user; `api-key` and `vertex` always available; `agy`-over-ACP (MODEL-9) as a lower-risk fallback on the same quota |
| Google rotates the `agy` OAuth client credentials or changes the endpoint gate | Medium | Subscription path breaks | Credentials and identity are read from the installed `agy` at runtime, not baked in (AUTH-3, AUTH-6), so a user who updates `agy` recovers; `gty doctor` reports the break with the reason |
| **Co-training benefit not reachable through the public API** | Medium | Accuracy gate fails | M0 and M2 compare against `agy` on the same model early; MODEL-9 keeps `agy` usable as an engine |
| Price doubling on 1 December 2026 | Certain | Eval budget doubles | Run the M0 baseline before 30 November if credentials arrive in time; §8.3 estimate updated from real runs |
| Implicit caching does not apply to the generateContent transport as hoped | Medium | Higher cost per task | GEM-1/M3 measures the cached-token share; prefix stability (CTX-1) is the lever either way |
| Wrong edit dialect default | Medium | Lower accuracy, more retries | EDIT-5 A/B before 1.0 |
| Prompt changes regress silently | Medium | Lower accuracy | PROMPT-6 gate; held-out set (EVAL-8) |
| Benchmark contamination or verifier error | High for older suites | Misleading numbers | EVAL-3 current versions, EVAL-6, private `diolog-swe-bench` as primary |
| One developer's bandwidth | High | Slipped milestones | Each milestone ships a usable increment; headless before TUI |

## 23. Milestones

| Milestone | Scope | Acceptance |
|---|---|---|
| **M0 — Baselines** | Repository, design doc, `gty eval` skeleton, `diolog-swe-bench` adapter, development/held-out split, `agy` and mini-swe-agent baselines on Gemini 4 Argon at `low`, `medium` and `high`, early-stop rate for LOOP-3 | Paired baseline table, ≥ 80 shared tasks per level, pass^3, tokens, dollars, RSS; real cost per task replaces §8.3's estimate |
| **M1 — Headless core** | PROMPT-1..6, LOOP-1..7, MODEL-1..8 and 11 and 13, AUTH-1..11 and 15, CFG-1..5, SESS-5..6, LOG-1..3, ERR-1..5, TOOL-1..5, EDIT-1..7 and 10, SHELL-1..3 and 5..7, SESS-1..2, CLI-5..6, ERR-1..3 | `gty -p` completes the M0 development set on both the `subscription` and `api-key` backends; every run ends with a §7.2 outcome; `gty usage` reports subscription quota; first paired numbers |
| **M2 — Tool, edit and loop tuning** | EDIT-5 dialect A/B, EDIT-6 fixer, TOOL-6 `validated`, TOOL-7 bash-only, WS-1..6, PLAN-2, LOOP-8 per-phase thinking, LOOP-10 completion check, MODEL-13 cap, view thresholds | Each default chosen on the development set and recorded as an ADR |
| **M3 — Context and safety** | CTX-1..9, MODEL-2 stateless vs stateful, SBX-1..6, POL-1..6, EVAL-4 | Cache share and cost per accepted task with and without batched masking and at three compaction triggers; sandbox escape tests pass |
| **M4 — TUI** | TUI-1..19, COPY-1..4, ERR-4, SESS-3, LOG-4, PERF-1..9 | §19 budgets met in CI; manual test script passes on macOS and Linux; the gated mock in `docs/design/tui/` is the design of record |
| **M5 — Extensions, accounts and Gemini tools** | EXT-1..8, AGENT-1..5, MODEL-9..10, VER-2..3, SESS-4, CLI-1..4 and 7..8, `gty migrate agy`, AUTH-12..14 and 16..17, GAPI-1..5 and 1a, EXT-9, CFG-6 | `agy` MCP config imported with router deduplication; idle footprint unchanged with 18 configured servers; multiple accounts, switch and failover work; `/research` and the media tools run from the TUI |
| **M6 — Public 1.0** | Name review, ENG-4..6, SEC-1..5, §18.4 gates on the held-out set, published report | Every gate met; report reproducible from the repository |

## 24. Open questions

1. Which of `agy`'s two edit dialects do Gemini 4 models follow best? Settled by M2.
2. Does Gemini 4 end turns early in Gravity often enough to justify the fast-model next-speaker stage by default? Settled by M0.
3. Does implicit caching apply equally to stateless (`store=false`) Interactions requests, and how does stateful mode compare on cost? Settled by M3.
4. The price and identity of the Flash variant Gravity uses for helper calls (next-speaker, loop check, edit fixer, reviewer) were not gathered; the four Gemini 4 model prices now are (§8.2).
5. Which Gemini 4 model is the best default main loop on the owner's tasks? Settled by M0.
6. Do time-budget signals change Gemini 4's pacing (LOOP-9)?
7. How large is any `agy`-engine advantage once harness and model are both fixed? First answer in M0, second in M1.
8. Is the name clear to use (§22)? **Gated by panel (`docs/decisions/2026-11-27-public-name-and-trademark.html`, 3–0 unanimous Option C):** keep "Gravity" (`gty`) for local/internal use and require a dated clearance search (classes 9/42 + unregistered use) and fallback name before any public repository push or Homebrew release, defaulting to rename at M6 unless cleared.
9. What exactly does the Cloud Code Assist request and response envelope look like around a Gemini call (AUTH-10), and does it expose thinking levels and tool declarations the same way the public Interactions API does? **Settled (2026-11-24) by Perch's measured capture**: `~/Dev/perch/.../Antigravity/AntigravityRequestEnvelope.swift` records what agy 1.5.14 sent for six models over two turns, captured 2026-11-22 through a local forwarder. The envelope shape — top-level `project`/`requestId`/`request`/`model`/`userAgent "antigravity"`/`requestType "agent"`, inner `systemInstruction{role:"user"}`, `generationConfig.thinkingConfig{includeThoughts, thinkingLevel}` with xhigh as the integer 100, and the `labels` set — is implemented in `internal/model/backend.go` and locked by `TestEnvelope`. **Live-verified 2026-11-24** (owner-authorised): presenting as agy, `loadCodeAssist` and `fetchAvailableModels` return 200 (project `aicode-consumers`, tier `free-tier`, 42 models), the identity is accepted, and the keyring token format is decoded by `internal/agyauth/token.go` (service `gemini`/account `antigravity`, go-keyring-base64). `streamGenerateContent` returns 403 TOS_VIOLATION because the only agy account on the machine is ToS-banned for generation — a well-formed envelope, so the protocol is confirmed; a non-banned account is needed for a live generation.
10. Does the subscription endpoint meter or cap differently from the API (for example per-day quota), and does implicit caching apply on it? Measured in M1 against the api-key backend.

Resolved since draft 1: the public API has no `xhigh` thinking level for Gemini 4 Argon; built-in tools combine with custom functions on Interactions; explicit context caching is unsupported on Gemini 4 [R§Gemini API mechanics]. Resolved since draft 2 (23 Nov): the model layer uses one `generateContent` transport, not the Interactions API (panel, `docs/decisions/2026-11-23-api-layer.html`); the subscription Cloud Code envelope and bootstrap RPCs are mapped [P7]; `xhigh` is reachable on the subscription path as `100` [P7]; the four Gemini 4 prices are gathered (§8.2).

## Appendix A. Evidence for the main design choices

| Choice | Evidence | Strength |
|---|---|---|
| One writer, optional read-only delegation | +80.9% parallelisable, −39% to −70% sequential [O:358]; task-specific vs generic subagents [O:371] | Controlled |
| Small adaptive loop | Claude Code vs mini-swe-agent +0.2 points, interval [−0.9, +1.2] [O:373]; fixed pipelines' wins not cost-matched [O:210] | Repeated-run comparison |
| Interactions transport, stateless default | Google's default API [R§Gemini API mechanics]; client-side history needed for §13 | Vendor documentation plus design need |
| Signature preservation, no sampling params, no prefill | 400 errors otherwise [R§Gemini API mechanics] | Vendor documentation |
| Bounded views, lint on edit | 100-line 18.0%, whole-file 12.7%, no editor 10.3%, no lint 15.0% [O:347] | Controlled ablation, 2024 models |
| Model-specific edit dialect | `apply_patch` trained [O:74]; Antigravity co-trained [O:88]; dialect routing in practice [O:105] | Vendor statements |
| Flexible match, then edit fixer | 9× errors without flexible matching [O:348]; Google's fixer [R§Google's own harness choices] | Developer ablation; practice |
| Next-speaker check and loop detection | Shipped by Google in Gemini CLI [R§Google's own harness choices]; idle turns drive the 40× token gap [G:100, O:374] | Practice; same-model comparison |
| Environment bootstrap | Best Meta-Harness change, additive [R§Top Terminal-Bench techniques] | Optimisation study, same-set evaluation |
| Masking over summarising, batched | Masking ≈ summary at half cost [O:359]; batching for cache [G:9, G:127] | Controlled; cache result unconfirmed |
| 128k working view, structured compaction | Context advantage shrinks by 128k [O:370]; Antigravity agent at ~135k [R§Gemini API mechanics]; progressive compaction 76.7% vs 69.3% [O:378] | Controlled, small suites |
| No generated instruction files | Generated files hurt resolution, +20% cost [O:367] | Controlled |
| Structured reviewer, code computes severity, fail-closed | `agy`'s reviewer design [L8] | Practice |
| Native tool retrieval past 20 tools | Google's guidance [R§Gemini API mechanics]; recall caveat [G:140] | Vendor plus independent test |
| Paired, matched, held-out evaluation | Matching reversed the owner's own result [M3]; 6-point infra swing [O:384]; same-set search [R§Top Terminal-Bench techniques] | Measurement |
| Go, one process | Go idle 9.2 MB [M5]; Codex Rust core 495 MB, `agy` 341 MB, Claude Code 247 MB [M2]; panel 4–0 [D2] | Measurement plus panel |
| Present as `agy`, binary-scanned credentials, own token storage | Perch's Relay does exactly this on macOS [P1–P6] | Working implementation |

## Appendix B. What Google's own harnesses do, and Gravity's choice

| Mechanism | Gemini CLI (open source) | `agy` 1.5.14 | Gravity |
|---|---|---|---|
| Language, SDK | TypeScript | Go, go-genai [L1, L11] | Go, go-genai Interactions |
| Request framing | Contextual tags | `<USER_REQUEST>`, `<EPHEMERAL_MESSAGE>` [L7] | `<user_request>`, `<system_note>`, `<untrusted_context>` |
| Early-stop handling | Next-speaker check | Not observed | Two-stage next-speaker check (LOOP-3) |
| Loop detection | 5 calls / 10 chunks / LLM check from turn 30 | Not observed | Same thresholds, re-measured (LOOP-5) |
| Compaction | 50% of window, keep 30%, XML state snapshot | Checkpoint compaction [O:92]; managed agent ~135k | 128k working view, keep 30%, structured snapshot (CTX-4, CTX-5) |
| Output cap | 40,000 characters | Not observed | 32 KB (TOOL-4) |
| Edit repair | Fast-model fixer | Not observed | Flexible match, then fixer (EDIT-6) |
| Command review | Approval modes | Structured reviewer, code-computed severity, fail-closed, `vet_destruction` [L8, L9] | Same design (POL-3, POL-4, POL-5) |
| Multi-model attempts | — | Battle Mode [L10] | `--attempts-models` (VER-3) |
| MCP startup | Configured servers | All configured stdio servers at launch [M5] | On first use; router preferred (EXT-2) |
| Session storage | Checkpoints | SQLite FTS [L11] | JSONL record plus SQLite FTS (SESS-4) |
| Auth and identity | Google OAuth, own keyring item | Presents as `agy` to Cloud Code Assist; go-keyring; `~/.gemini/google_accounts.json` [L11, P1–P6] | Presents as `agy` (AUTH-1..4), binary-scanned client creds (AUTH-6), own keyring with `--import-agy` (AUTH-7, AUTH-8) |
