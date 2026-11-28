# Gravity (`gty`) — open questions

Status: draft 1 · 23 November 2026 · owner: Luke Rhodes · companion to `prd.md`

Every question Gravity's design leaves open, plus the ones that development will raise before they can be answered. This supersedes the PRD's §24, which lists only the ten already visible from the spec. Each question carries who or what resolves it and when.

Legend for **Resolves:** — `owner` (a taste, cost, risk or scope call that is Luke's); `measure` (an eval or ablation, with the milestone); `read` (read code or docs already on the machine, no spend); `vendor` (Google documentation or support); `build` (only answerable once that code exists). **Blocks** names what cannot be finished until the question is answered; a question with no blocker is worth settling but not on the critical path.

Status values: `open`, `answered` (with the answer), `deferred` (parked to a named milestone).

## A. Owner's decisions

These sit on Luke's axes — name, cost, risk tolerance, scope. No amount of research settles them.

| id | Question | Blocks | Resolves | When |
|---|---|---|---|---|
| OWN-1 | Is "Gravity" clear to use, given Google's "Antigravity" in the same category? Is there a fallback name? | Public repo, any marketing, the binary name | owner (after a trademark search) | Before M6; the repo can stay private until then |
| OWN-2 | Should the `subscription` (present-as-`agy`) path be Gravity's **default** auth mode, knowing it may breach Google's terms and risk the account (§8.5)? | The default in `gty auth login`; the README's framing | owner | Before M1 ships the auth mode |
| OWN-3 | What metered-Gemini budget is available for M0–M3 evals? The M0 baseline alone is ~$250–670 at introductory prices, doubling on 1 Dec 2026 (§8.3). | Scope and timing of every measured decision below | owner | Before M0 |
| OWN-4 | Is the goal a tool Luke uses, a public project that demonstrates maintainership to Google, or both — and if they conflict (e.g. the auth path helps the first but is a hiring liability for the second), which wins? | Whether the `agy`-identity path ships publicly at all, vs staying a local-only mode | owner | Before M6 |
| OWN-5 | Who is the intended audience for a 1.0 release — just Luke, or other developers? This sets how much of the config, migration and docs surface is load-bearing. | The §16 polish bar, `gty migrate agy`, docs scope | owner | Before M4 |
| OWN-6 | How much is Gravity willing to diverge from `agy`'s behaviour where Gravity thinks it can do better, versus matching `agy` so the migration is seamless? | Edit dialects, tool names, mode names, keybindings | owner (a product-taste call) | Ongoing; first at M2 |
| OWN-7 | Is Vertex AI access (a Google Cloud project) available as a third auth path, or is it API-key and subscription only? | Whether `vertex` mode (AUTH table) is built or dropped | owner | M5 |

## B. Gemini platform facts still to establish

Facts about Google's API that the research did not settle. Most are free to answer by reading or one cheap call.

| id | Question | Blocks | Resolves | When |
|---|---|---|---|---|
| GEM-1 | Does implicit caching apply to **stateless** (`store=false`) Interactions requests the same way it does to stateful ones, and at the same 4,096-token floor? (§24 q3, CTX-6) | The whole stateless-default decision (MODEL-2); cost per task | measure M3; or vendor if documented | M3 |
| GEM-2 | How does stateful mode (`store=true`, `previous_interaction_id`) compare to stateless on cost, cache hit ratio and continuation quality, given it is Google's own recommendation for Argon? | Whether Gravity can own masking/compaction client-side or must concede them to the server | measure M3 | M3 |
| GEM-3 | Prices for Gemini 4 Carbon, Neon and Hydrogen, and for the Flash variant used for helper calls (next-speaker, loop check, edit fixer, reviewer). Only Argon's are known. (§24 q4) | The cost model for every non-Argon role (§8.2); reviewer/fixer economics | read vendor pages (one each) | M0 |
| GEM-4 | Which Flash variant is the right one for helper calls — latency, price and whether its thinking level can be forced low enough? | Latency of the next-speaker/loop/fixer/reviewer paths | measure M2; vendor for the list | M2 |
| GEM-5 | Does the public API expose `xhigh` thinking anywhere for any Gemini 4 model, or is Argon's low/medium/high the ceiling? (agy lists `xhigh` variants [L6]; the Argon page lists only three.) | LOOP-8 per-phase effort range; whether agy's extra variants are reachable | read other models' what's-new pages | M0 |
| GEM-6 | Can `google_search`, `url_context` **and** `code_execution` all be declared alongside custom functions in one request on Gemini 4? Partly answered: built-in tools combine with functions [R§Gemini API mechanics], but `code_execution`'s combination and its overlap with Gravity's own sandboxed shell are unconfirmed, so it is off by default (§9.0). | TOOL-3; `code_execution` default | one test call | M1 |
| GEM-7 | Does the SDK's streaming iterator surface thought signatures on empty text parts reliably, and does appending the full response object preserve them automatically in Go specifically? (Docs say "the official SDKs" without naming Go.) | MODEL-3 correctness; the signature-preservation test | read `go-genai` `models.go`/`types.go`; then a live call | M1 |
| GEM-8 | What is the real per-account rate limit and daily quota on the Gemini 4 API vs the subscription endpoint, and does either throttle the eval matrix? | M0 run scheduling; retry/backoff tuning (MODEL-8) | measure M0; vendor | M0 |
| GEM-9 | Does Gemini 4 return `MISSING_THOUGHT_SIGNATURE` as a `FinishReason` (the SDK enum has it) in practice, and under what conditions, separate from the 400 the docs describe? | Error handling for the signature path | measure M1; read SDK | M1 |
| GEM-10 | Is `media_resolution` or any image-input setting relevant, given Gravity reads terminal screenshots nowhere but may read images a user supplies? | Multimodal input handling (likely out of scope for 1.0) | vendor; probably defer | post-1.0 |

## C. The `agy`-identity and auth path

The highest-uncertainty area, because it depends on an undocumented endpoint and on Google not changing it.

| id | Question | Blocks | Resolves | When |
|---|---|---|---|---|
| AUTH-Q1 | What exactly is the Cloud Code Assist request/response **envelope** around a Gemini call — does it expose thinking levels, tool declarations, streaming and usage the same way the public Interactions API does? (§24 q9, AUTH-10) | The entire `subscription` transport; whether §8's model features work on it unchanged | read Perch's `AntigravityRequestEnvelope.swift` and `AntigravityNativeTransport.swift` in full; then capture a live request | M1 |
| AUTH-Q2 | Does the subscription endpoint meter, cap or throttle differently from the API (per-day quota, concurrency limit), and does implicit caching apply on it? (§24 q10) | Whether the subscription path can carry the owner's daily load and the eval baseline | measure M1 against the api-key backend | M1 |
| AUTH-Q3 | What is the bootstrap/binding handshake the endpoint requires before model calls (Perch has an `AntigravityBootstrap` with a binding step and `?alt=sse`), and is it per-session or per-process? | First successful subscription call | read Perch `AntigravityBootstrap.swift`; then replicate | M1 |
| AUTH-Q4 | Which `auth_method` value (`business`/`paygo`/`standard-tier`/`free-tier`) does Luke's account present, and does Gravity need to detect it or can it be configured? | AUTH-4; whether a wrong value trips `UNSUPPORTED_CLIENT` | read the account's own agy state; test | M1 |
| AUTH-Q5 | Do the OAuth client-id/secret pairs scanned from the `agy` binary actually authorize against the token endpoint today, and how many candidate pairs are there? (Perch tries them in order.) | AUTH-6; login working at all | test against the live token endpoint (one `invalid_client` is harmless) | M1 |
| AUTH-Q6 | On Linux, does reading `agy`'s token from the Secret Service (via `go-keyring` semantics) work without a desktop keyring daemon, e.g. headless or in CI? | AUTH-8 cross-platform; headless subscription use | build + test on a Linux box | M5 |
| AUTH-Q7 | How does `agy` refresh its own token, and will Gravity refreshing the same underlying grant race or invalidate `agy`'s live session if both run? | AUTH-8/AUTH-9 safety when `agy` is also installed and used | read agy behaviour; test | M5 |
| AUTH-Q8 | If Google rotates the `agy` OAuth client or changes the endpoint gate, what is the detection and recovery path, and how quickly does a user's `agy` update propagate the new credentials to Gravity? | Resilience of the subscription path; `gty doctor` output | build (runtime scan already covers rotation, AUTH-3/6) | M1, revisit ongoing |
| AUTH-Q9 | Should `gty` ship a way to fall back from `subscription` to `agy`-over-ACP (MODEL-9) automatically when the endpoint refuses, or is that a manual switch? | Reliability story; whether an auto-fallback hides a ToS signal | owner + build | M5 |
| AUTH-Q10 | Does presenting the agy identity need anything beyond the `User-Agent` — e.g. an API key header, a project id, an `x-goog-*` header — that the endpoint also checks? | AUTH-1/2 completeness | read Perch's full header set + a capture | M1 |

## D. Harness-design calls, settled by measurement

Each is a default the PRD deliberately leaves to an ablation because harness rankings do not transfer across models [G:100, O:373].

| id | Question | Default until measured | Resolves | When |
|---|---|---|---|---|
| DSN-1 | Which edit dialect does Gemini 4 follow best — the newer `edit` (`Target`/`Replacement`) or the line-ranged `replace_file_content`? (EDIT-5) | Run both; per-model default follows the result | measure M2 | M2 |
| DSN-2 | Does a bash-only action surface beat the full tool set on Gemini 4, as it does for some models? (TOOL-7) | Full tool set | measure M2 | M2 |
| DSN-3 | Does offering a `update_plan` todo tool help or cost on Gemini 4? (PLAN-2) | Offered | measure M2 ablation | M2 |
| DSN-4 | Does per-phase effort (a "reasoning sandwich", high for plan/verify, low for act) beat a flat thinking level on Gemini 4? (LOOP-8) | Flat `medium` | measure M2 | M2 |
| DSN-5 | Does the LOOP-10 completion checklist improve results, given Meta-Harness found completion-flow edits high-risk? | Off (behind a flag) | measure M2 | M2 |
| DSN-6 | Does the EDIT-6 rung-2 LLM edit fixer earn its latency, or does rung-1 whitespace normalisation catch enough? | Both on | measure M2 | M2 |
| DSN-7 | Does tool-choice `validated` beat `auto` on Gemini 4 for argument errors and latency? (TOOL-6) | `auto` | measure M2 | M2 |
| DSN-8 | What working-view compaction trigger is best — 64k, 128k, or 50% of window? (CTX-4) | 128k | measure M3 on the long-horizon suite | M3 |
| DSN-9 | What are the right `view_file` thresholds (whole-file ceiling, head size, when to switch to outline)? | 250 / 100 lines | measure M2 | M2 |
| DSN-10 | How often does Gemini 4 actually stop early in Gravity, i.e. is the fast-model next-speaker stage worth its cost by default? (LOOP-3) | Deterministic rules on, fast-model stage measured before defaulting | measure M0 | M0 |
| DSN-11 | Do Gemini CLI's loop-detection thresholds (5 calls, 10×50-char chunks, turn-30 LLM check) transfer to Gemini 4 in Gravity, or do they over/under-fire? (LOOP-5) | Gemini CLI's values | measure M2 | M2 |
| DSN-12 | Does the batched-masking cost claim from the Gemini report reproduce in direction (rolling breaks caching, batching saves)? The source preprint was not opened. (CTX-3) | Adopt the mechanism, treat numbers as unconfirmed | measure M3 | M3 |
| DSN-13 | Which Gemini 4 model is the best default main loop — Argon, Neon, or another? (§8.2) | Argon | measure M0 | M0 |
| DSN-14 | How large is any `agy`-engine advantage once harness and model are both held fixed (the co-training question)? | Assume reachable via the public API | measure M0 (first), M1 (second) | M0–M1 |
| DSN-15 | Do time-budget signals (`elapsed Ns / Ms`) change Gemini 4's pacing? (LOOP-9) | Off | measure (a small ablation) | M2 or later |

## E. Model, edit and tool specifics that development will raise

Predictable once the code exists.

| id | Question | Blocks | Resolves |
|---|---|---|---|
| MDL-1 | How does Gravity keep history byte-identical across masking/compaction when the SDK's response objects are its storage format — does round-tripping through JSON preserve signatures and part order exactly? | MODEL-3; the signature test | build M1 |
| MDL-2 | When parallel tool calls return, how does Gravity order results to satisfy "all calls then all results" while still running independent calls concurrently and attributing each result to its `call_id`? | LOOP-2 correctness | build M1 |
| MDL-3 | Long decode returns 64k continuation hops in background mode — how does Gravity surface a mid-hop interrupt, and does a hop boundary ever split a tool call? | Background/long-output tasks (MODEL-6) | build + test M1 |
| MDL-4 | What does Gravity do when a tool result is itself larger than the model's input budget after the 32 KB cap (e.g. a huge diff) — does the artifact-pointer pattern (TOOL-4) always leave enough signal? | TOOL-4 edge cases | build M1 |
| MDL-5 | How are `code_execution` results (if Gemini runs code server-side) reconciled with Gravity's own sandboxed shell — two execution surfaces, one task? | TOOL/SBX boundary | read GEM-6 first, then build |
| EDT-1 | How does the Tree-sitter syntax gate (EDIT-7) handle a language Gravity has no grammar for — skip, warn, or block? | EDIT-7 coverage | build M2 |
| EDT-2 | For the stale-read check (EDIT-2), what counts as "changed outside Gravity" when a background command the model ran edited the file — is that stale, or expected? | EDIT-2 false positives | build M2 |
| TLS-1 | Does native MCP tool retrieval (`defer_loading` + `tool_search`) actually recall the right tool on the owner's real server set, or is the Gravity-side hybrid index needed? (EXT-3) | Large-MCP configs | measure M5 |

## F. Context, caching and long-horizon

| id | Question | Blocks | Resolves |
|---|---|---|---|
| CTX-Q1 | What must stay verbatim through compaction for the owner's task distribution, beyond the fixed list (requirements, failed approaches)? Over-compacting loses signal; under-compacting loses the cache win. | CTX-5 quality | measure M3 on EVAL-4 |
| CTX-Q2 | Does keeping the most recent 30% verbatim (Gemini CLI's split) suit Gravity's typically longer coding sessions, or should the fraction differ? | CTX-5 | measure M3 |
| CTX-Q3 | How does Gravity's client-side masking interact with the endpoint's own compaction (the managed agent compacts at ~135k) — do both fire and conflict on the subscription path? | CTX-4 on subscription | read AUTH-Q1, then test |
| CTX-Q4 | Is there a measurable degradation point for Gemini 4 well below 1M tokens that should cap the working view regardless of cost (context rot)? | CTX-4 ceiling | measure M3 |

## G. Sandbox, permissions and security

| id | Question | Blocks | Resolves |
|---|---|---|---|
| SEC-Q1 | Can the Seatbelt and bubblewrap profiles be written tightly enough to pass the escape tests without blocking legitimate build tools (compilers writing to caches, package managers)? | SBX-1/2; a usable `auto` mode | build + test M3 |
| SEC-Q2 | What is the Linux story when neither bubblewrap nor user namespaces are available (locked-down hosts, some CI)? Refuse, or a documented degraded mode? | SBX-5 on Linux | build M3 |
| SEC-Q3 | Does the `auto`-mode reviewer (POL-3) add enough latency per command to hurt interactive feel, and is a Flash model fast and accurate enough to judge boundary-crossing commands? | POL-3 as a default | measure M3 |
| SEC-Q4 | How robust is the prompt-injection defence on Gemini 4 specifically — does the `<untrusted_context>` tag plus provenance actually reduce injected-instruction follow-through? | SEC-3 claim | measure M3 (the injection test set) |
| SEC-Q5 | What is the full set of paths and env vars to deny-read by default across macOS and Linux (cloud creds, CI tokens, SSH, keyrings), and does denying them break any normal workflow? | SBX-3 | build + review M3 |
| SEC-Q6 | Does redaction (SEC-2) catch the token in a Cloud Code Assist request/response that flows through the trace, given the envelope is non-standard? | SEC-2 on the subscription path | read AUTH-Q1, then build |

## H. TUI and design

| id | Question | Blocks | Resolves |
|---|---|---|---|
| TUI-Q1 | What seed colour gives a Material-correct palette that reads as Google-adjacent without using a Google brand colour (OWN/§22)? | TUI-2; the whole palette | owner taste + a render check M4 |
| TUI-Q2 | Does deriving 24-bit Material tones down to 256-colour and 16-colour terminals keep the roles distinguishable, or does the scheme collapse? | TUI-3 fallbacks | build + eyeball M4 |
| TUI-Q3 | Can the 50 ms keystroke-to-screen budget (PERF-6) be held while streaming model text and re-rendering a Bubble Tea view at 80×24 and at full-screen? | PERF-6 | build + measure M4 |
| TUI-Q4 | How should the diff/approval view render a multi-file or very large edit without blowing the viewport or the latency budget? | TUI-8/TUI-10 | build M4 |
| TUI-Q5 | Does the screen-reader mode (TUI-13) actually work with VoiceOver and Orca, or is append-only not enough? | Accessibility claim | test M4 |

## I. Evaluation and benchmarking

| id | Question | Blocks | Resolves |
|---|---|---|---|
| EVL-1 | Will the `diolog-swe-bench` harness accept a new `gravity` provider adapter cleanly, and does its host-execution model fit Gravity's own sandbox? | EVAL-3 suite (a); all M0 baselines | read that repo's adapter interface; build M0 |
| EVL-2 | Can `agy` be driven over ACP as a benchmark baseline (MODEL-9) reliably enough for paired runs, given its headless auto-deny problem [L6]? | EVAL-2 baseline; DSN-14 | build + test M0 |
| EVL-3 | Is the task set large enough to split into development and held-out sets (EVAL-8) without starving either, given eval cost? | EVAL-8; release-gate validity | owner + measure M0 |
| EVL-4 | How is the long-horizon suite (EVAL-4) constructed and graded, since no public benchmark covers it — what makes a "continuation correct"? | M3 context decisions | build M3 |
| EVL-5 | Does running the baseline before 30 Nov (introductory prices) actually reduce cost enough to rush M0, or is the subscription path cheap enough to not care? | M0 timing | depends on OWN-3, AUTH-Q2 |
| EVL-6 | How are infra-noise controls (EVAL-5) enforced on the owner's single Mac, where parallel runs contend for memory and CPU (the −23% throughput finding [O:121])? | EVAL-5 validity | build M0 |

## J. Build, release, distribution and legal

| id | Question | Blocks | Resolves |
|---|---|---|---|
| REL-1 | Does shipping Gravity publicly while it reads credentials out of Google's `agy` binary create a legal exposure distinct from the account-ban risk (anti-circumvention, ToS for the binary itself)? | Public release (M6); OWN-4 | owner, ideally with a second opinion; the credentials are never shipped (AUTH-3/6) |
| REL-2 | Is a port of Material Color Utilities' algorithm to Go available under a compatible licence, or does Gravity generate the palette at build time from the published tone values? | TUI-1 implementation | read the library's licence; build M4 |
| REL-3 | Which Go MCP, ACP and Tree-sitter libraries are mature enough to depend on, and what is the fallback if one is not? | EXT-1/6, EDIT-7 | read + prototype M1/M2 |
| REL-4 | What is the notarization and signing path for a solo developer's open-source macOS binary (ENG-5, SEC-5), and does GoReleaser cover it end to end? | M6 release | build + test M6 |
| REL-5 | Should Gravity vendor a known-good `agy` version's credential/endpoint knowledge as a fallback when no `agy` is installed, or strictly require `agy` for the subscription path? | Subscription path without `agy` present | owner (ties to REL-1) |

## K. Questions that will likely arise during development

Not yet formal, but predictable from the shape of the work.

| id | Question | Area |
|---|---|---|
| DEV-1 | Does `GOMEMLIMIT` at 256 MiB (PERF-8) actually hold the idle and active RSS budgets, or does it force GC thrash that hurts latency? | Go runtime, PERF |
| DEV-2 | Can subagents really run as goroutines with isolated context and budgets without a concurrency bug sharing state through the session log? | AGENT-1 |
| DEV-3 | How does Gravity cancel a streaming model call, a running shell command and its subagents atomically on one Esc, without leaking goroutines or child processes? | SHELL-6/7, cancellation |
| DEV-4 | Where is the boundary between the typed event log (the record) and the model's working view, and does every renderer (TUI, headless, ACP) stay consistent when events arrive out of order? | §5.3 event model |
| DEV-5 | What happens to an in-flight session when Gravity crashes mid-turn — is the JSONL log always replayable to a consistent state? | SESS-1/2 durability |
| DEV-6 | How are secrets kept out of the trace and log when they can appear in a tool's output, an env var, or a Cloud Code response, not just in a config field? | SEC-2 completeness |
| DEV-7 | Does the fake-model test harness (ENG-3) reproduce enough of Gemini's behaviour (signatures, streaming, parallel calls) to catch real bugs before a live call? | Testability |
| DEV-8 | What is the right abstraction so the three backends (subscription, api-key, vertex) share the loop but differ only at transport — and does the subscription envelope leak into that interface? | MODEL/AUTH-10 |
| DEV-9 | How does Gravity detect terminal capabilities (truecolor, OSC 11 background, glyph support) reliably across iTerm2, Terminal.app, tmux, VS Code's terminal and SSH? | TUI-3/12 |
| DEV-10 | When a hook or an MCP server hangs, how does Gravity time it out without hanging the turn, mirroring the deadlock lessons from reading `agy`'s own version call [P2]? | EXT-2/5 robustness |
| DEV-11 | How does `gty migrate agy` deduplicate the MCP list against the router without dropping a server the router does not actually front? | `gty migrate agy` |
| DEV-12 | Does the Interactions API's stateless mode make the request grow unboundedly on very long sessions even after masking, and is there a hard turn cap that preserves correctness? | MODEL-2, CTX |
| DEV-13 | How are per-request costs attributed when one logical task spans retries, subagents and helper-model calls — does the cost-per-task number stay honest? | MODEL-7, EVAL |
| DEV-14 | What is the behaviour when the owner is signed into multiple Google accounts (agy's `google_accounts.json` has `active`/`old`) — does Gravity follow `active`, or let the user choose? | AUTH-8 |
| DEV-15 | Does the Go SDK keep pace with Gemini API changes, or will Gravity need to call the raw endpoint for features (like the subscription envelope) the SDK does not model? | SDK dependency |
| DEV-16 | How does Gravity behave when `agy` is upgraded mid-session and its version/changelist/credentials change under a running Gravity process? | AUTH-3/6 caching |
| DEV-17 | What is the minimum viable `gty doctor` check set, and can each failure state a fix the way AIP-193 asks (ERR-1)? | `gty doctor` |
| DEV-18 | Does presenting as `agy` need to match its request cadence or retry behaviour too, or only its identity headers, to avoid looking anomalous to the endpoint? | AUTH, risk |

## How this list is maintained

Each question gets an answer recorded inline (status `answered`) or an ADR under `docs/design/decisions/` when the answer is a design choice, cross-referenced by id. A question that development closes is marked here, not deleted, so the reasoning survives. New questions are added with the next free id in their area.

## Dispositions (23 November 2026)

The 69 questions were triaged to the instrument that can actually answer each. A decision panel decides an open design fork by weighing model families; it cannot decide a fact, an owner's risk or budget call, or a question the PRD's evidence routes to a Gemini measurement (harness rankings do not transfer across models, so those are measured, not voted on). The split:

- **Owner's axis (~8):** OWN-1..7, REL-1, REL-5. A panel can inform these but not decide them; they wait for Luke.
- **Facts resolvable now (~12):** several resolved this session, below.
- **Measurement or build (~43):** all of §D (DSN-1..15), most of §E–§K. Routed to M0–M3 or to the build that reveals them; recorded in the PRD against their milestone.
- **Genuine design fork, panelled (1 so far):** the API-layer decision (API-1 below). Others that qualify — AUTH-Q9 (auto-fallback vs manual) and the Linux no-sandbox posture (SEC-Q2) — can follow.

### Resolved this session by reading (no panel)

| id | Answer |
|---|---|
| AUTH-Q1 | The subscription request is `POST cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse`, the generateContent body wrapped in an Antigravity envelope (`sessionId`, `cascadeId`, `trajectoryId`, `modelInfo{modelEnum,maxOutputTokens}`, `epochMs`, `labels`). Not the Interactions API; not in the Go SDK, so called raw. [P7] |
| AUTH-Q3 | Bootstrap is `v1internal:loadCodeAssist` (returns `cloudaicompanionProject` + tier) then `v1internal:fetchAvailableModels` (gated list). [P7] |
| AUTH-Q10 | Beyond the `User-Agent`, the request carries the Cloud AI Companion project id (from bootstrap), `Authorization: Bearer`, and the envelope labels. No separate API-key header. [P7] |
| GEM-3 | Argon $2/$10/$0.10 (→$4/$20/$0.20 on 1 Dec); Carbon same; Neon $3/$15/$0.15; Hydrogen $1.50/$7.50/$0.075; per 1M input/output/cached. Defaults: Argon/Carbon `medium`, Neon/Hydrogen `high`. |
| GEM-5 | The public API exposes only `low`/`medium`/`high` for Argon; `xhigh` is reachable only on the subscription (Cloud Code) path, as the integer `100`. [P7] |
| DEV-15 | The subscription endpoint is not in the Go SDK; Gravity calls `v1internal:streamGenerateContent` raw and uses the SDK only for api-key/Vertex. This is the question API-1 decides. |

Still-open facts worth a cheap resolution next: GEM-4 (Flash helper price and which variant), GEM-6 (can `code_execution` combine with functions and Gravity's own shell), REL-2 (a Go port/licence of Material Color Utilities), AUTH-Q5 (do the scanned OAuth pairs authorize today — needs one live call).

### Panelled design decisions

| id | Decision | Status |
|---|---|---|
| API-1 | Build the model layer on one `generateContent`/`streamGenerateContent` transport everywhere, or Interactions for metered backends plus the legacy path for subscription | **decided: A** (one transport), 4–0, `docs/decisions/2026-11-23-api-layer.html`. A stateless Interactions adapter stays deferred (PRD MODEL-12) |
| AUTH-Q9 | When the subscription endpoint refuses, auto-fall back to `agy`-over-ACP or fail and tell the user | **decided: A** (fail with reason + fix; interactive one-key choice; agy-over-ACP only as opt-in), 3–1, `docs/decisions/2026-11-23-authq9.html` (PRD AUTH-11) |
| SEC-Q2 | On a Linux host with no sandbox available, refuse or run degraded | **decided: fail closed + Landlock/seccomp partial tier + two explicit flags**, 2–2 tie-broken on evidence, `docs/decisions/2026-11-23-secq2.html` (PRD SBX-5) |


## L. New features requested 23 November 2026 (credits, Gemini API tools, multi-account)

Specced in PRD §8.6 (AUTH-11..14), §8.7 (GAPI-1..5, AUTH-15..17). Open questions they raise:

| id | Question | Blocks | Resolves |
|---|---|---|---|
| CRD-1 | Can the Google AI plan credit dollar balance be read via an API, or only in the AI Studio Billing tab? Google documents balance management as dashboard-only, so likely no API; if so `gty usage` links the billing tab rather than showing a number. | AUTH-16 honesty | **partly answered: dashboard at aistudio.google.com/billing, no documented API** [R§Addendum 3]; confirm with one test |
| CRD-2 | Does the subscription `quotaInfo.remainingFraction` cover all models or only some, and how often can it be polled without cost or rate-limit? | AUTH-15, the status line | read Perch AntigravityUsage fully; test M1 |
| CRD-3 | The exact monthly credit amount on the owner's own plan, and whether claiming is already done. | AUTH-17 accuracy | **answered: yes — AI Pro $10/mo, Ultra $40–$100/mo, live 13 Nov 2026** [R§Addendum 3]; confirm the amount on the owner's plan |
| GAPI-Q1 | What does each Gemini API tool cost (image, tts, music, video, deep research), and does it draw on the same account/quota as the coding loop or a separate pool? | GAPI-2 policy gating; cost accounting | read pricing pages; test |
| GAPI-Q2 | Confirmed by design: Deep Research and the media tools run on an api-key account funded by plan credits (AUTH-16), not the Cloud Code subscription path, because the managed-agent endpoint is /v1beta/interactions not v1internal. Open only: does a subscription account expose ANY path to these tools? | GAPI-3 | test on the owner's account |
| GAPI-Q3 | Native Go vs shell out for the Gemini API tools. | — | **decided: native for high-value tools, shell out for long-tail media when present** (C, 4–0), `docs/decisions/2026-11-23-gapiq3.html` (PRD GAPI-1/1a) |
| ACC-1 | When failover crosses accounts mid-task, how is a half-done turn's history (and its thought signatures, tied to the model/account) carried to the next account without a 400? | AUTH-13 correctness | build + test M5 |
| ACC-2 | Does presenting as `agy` with several subscription accounts risk Google correlating them and flagging the pattern, a ToS exposure beyond a single account? | AUTH-13 risk; owner | owner + observe |

## M. Raised by the comprehensiveness pass (23 November 2026)

Closing the eight mechanical gaps (PRD §9.3, §15.5, §20.1, EXT-9, ERR-5, MODEL-13, SESS-5/6, TUI-17/18, ENG-7) surfaced these. The first three are genuine product/risk decisions the gaps assumed a default for; the rest are measure/build.

### Decisions still owed (owner or panel)

| id | Question | Current PRD default | Resolves |
|---|---|---|---|
| GIT-1 | Gravity's git posture. | — | **decided: never touch git unasked** (A, 4–0), `docs/decisions/2026-11-23-git1.html` (PRD GIT-1..4) |
| MM-1 | Can a user attach an image or file to a coding prompt (multimodal input to the loop), or is multimodal only the `analyze` tool (GAPI-1)? | deferred post-1.0 (GEM-10) | owner (scope) |
| PRIV-1 | Does Gravity ship a data-handling statement — what leaves the machine (to Google via the model and tools, to a telemetry endpoint if enabled), what is stored, how to purge — beyond the scattered SEC-4/LOG-2 rules? | partial | owner (and advisable before public release) |
| WS-Q1 | Reading `.env`/secret files in the workspace. | — | **decided: redact-and-read everywhere** (C, 4–0), `docs/decisions/2026-11-23-wsq1.html` (PRD WS-6, rewritten) |

### Measure or build

| id | Question | When |
|---|---|---|
| CONC-1 | The right default concurrency cap on in-flight model calls (MODEL-13) — 4 is a guess; tune against the account rate limit and the subagent fan-out. | measure M2/M3 |
| A11Y-1 | Can the Material tones (§16.2) always meet WCAG AA (TUI-17) once mapped down to 256- and 16-colour terminals, or does the floor force a different fallback palette? | build + measure M4 |
| SESS-Q1 | The session-log and config schema-migration path (SESS-6) across real version jumps — does forward migration stay lossless, and how is a `SCHEMA_TOO_NEW` recovered? | build M1, test ongoing |
| HOOK-1 | The frozen per-hook JSON schema (EXT-9) — field set and stability guarantees — finalised against real hook use. | build M5 |
| CFG-Q1 | Whether named configurations (CFG-2) should also scope the failover chain and spend ceilings per profile, or keep those global. | build M5 |

## Dispositions update (27 November 2026)

All non-benchmark open questions are now resolved or explicitly deferred by owner decision or `/decision-panel` (benchmark/eval-only ablations in §D and M0/M3 matrices remain parked until the owner wants harness benchmarks):

| id | Disposition | Reference |
|---|---|---|
| OWN-1 | **answered (owner, 2026-11-27):** trademark not a concern for now; keep "Gravity" (`gty`) locally; revisit Class 9/42 clearance only before any public push | `docs/decisions/2026-11-27-public-name-and-trademark.html`, `docs/prd.md` §24 Q8 |
| OWN-2 / OWN-4 / REL-1 | **decided (3–1 Option B, 2026-11-27):** `MODEL-9` (`subscription.drive_agy=true`) is the default live-verified subscription path; `internal/agyident` (embedded proprietary Antigravity prompt + 76 personal paths) and `subscription.present_as_agy` are deleted completely while `internal/agyauth` OAuth/quota/headers stay | `docs/decisions/2026-11-27-agyident-embedded-prompt-and-pii.html` |
| OWN-7 | **deferred post-1.0 (3–1 Option E, 2026-11-27):** Vertex AI auth/transport deferred until a live GCP project and acceptance test exist (protects 15 MiB `PERF-1` RSS ceiling) | `docs/decisions/2026-11-27-v1-remaining-open-questions.html` |
| MM-1 / GEM-10 | **deferred post-1.0 (3–1 Option E, 2026-11-27):** inline multimodal coding-loop attachments deferred; multimodal file analysis is live-verified via `gty analyze` and opt-in `gemini_analyze` | `docs/decisions/2026-11-27-v1-remaining-open-questions.html` |
| PRIV-1 | **answered / shipped (3–1 Option E, 2026-11-27):** consolidated data-handling statement shipped in `docs/privacy.md` and gated by `scripts/docs-check.sh` | `docs/privacy.md`, `docs/decisions/2026-11-27-v1-remaining-open-questions.html` |
| CFG-Q1 | **decided (3–1 Option E, 2026-11-27):** per-account ceilings stay global in `~/.config/gravity/accounts.json` (persistence bug fixed in `internal/account/persist.go`), `failover` config key seeds only an empty store chain, and `budget.dollars` tightens per-profile spend | `docs/decisions/2026-11-27-v1-remaining-open-questions.html` |
| EXT-4 | **decided (3–1 Option E, 2026-11-27):** `stdioClient.rpc` now correlates JSON-RPC IDs and skips unsolicited notifications cleanly (`TestStdioClientSkipsUnsolicitedNotifications`), while declared MCP tool lists remain build-once for prompt-cache stability (`TOOL-2`) | `docs/decisions/2026-11-27-v1-remaining-open-questions.html` |
| TUI-Q2 / TUI-3 / TUI-17 | **answered / shipped (2026-11-27):** `theme=auto\|light\|dark` wired through `tui.WithThemeMode` + zero-latency `COLORFGBG` detection + WCAG-AA verified light palette (`TestLightPaletteContrast`, `TestRoleContrastBothModes`); Glamour replaced by lazy `goldmark` + `lipgloss` renderer meeting all 7 §19 perf budgets | `docs/decisions/2026-11-27-perf1-rss-vs-glamour.html`, `docs/decisions/2026-11-27-v1-remaining-open-questions.html` |
| SEC-Q1 / SBX-1..4 | **verified live (2026-11-27):** macOS Seatbelt OS-level escape tests pass (`TestSeatbeltEnforcesBoundariesLive`: workspace write allowed, `$HOME`/`.git/hooks`/`.gravity` writes denied, `~/.ssh` read denied, outbound network denied) and sandboxed `go test ./...` succeeds on turn 1 via writable temp `GOCACHE` | `internal/sandbox/seatbelt_darwin_test.go`, `internal/runtime/executor.go` |
| OWN-3 / §D / EVL-1..6 | **parked by owner (2026-11-27):** benchmark/eval sweeps deferred ("don't need a benchmark/evals for the harness yet"); `diolog-swe-bench` `gravity` adapter and `eval/harbor/gravity-acp.json` remain merged and ready when wanted | `docs/decisions/2026-11-27-m0-sweep-and-release-cut.html` |
| SEC-Q2 / DEV-5 / Panel #7–#8 | **decided & shipped (2026-11-28):** Panel #7 (3–0 Option A) and Panel #8 (4–0 Option A) closed all 13 security/runtime audit gaps plus CLI flag/validation, TUI cleanup/cancel/rewind/plan-race, stateful ACP/`--screen-reader`, crash-durable atomic sessions & torn-tail repair, SBX-4 proxy reuse/graceful tunnel close, fail-closed `StatePartial` (Linux Landlock syscalls deferred until a live Linux test host exists), HTTP/stdio MCP protocol hardening, and `HiddenCharCount` provenance wiring | `docs/decisions/2026-11-28-codebase-and-test-audit.html`, `docs/decisions/2026-11-28-final-v1-gaps-and-closure.html` |
