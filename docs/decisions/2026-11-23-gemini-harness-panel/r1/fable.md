VERDICT: B
CONFIDENCE: medium

### Ranking
- B — Greenfield Go matches agy's own language and TUI stack (L1), lets the owner own the loop that Google engineers would judge, and keeps the core small enough for one developer.
- C — Lowest cost and the only path that keeps the co-trained loop and subscription quota, but it inherits the engine whose behaviour is the complaint and shows no harness engineering.
- A — Google's own codebase, but both reports warn against it: it is the harness Google says is untuned for Gemini 4, and replacing its tools and loop leaves mostly a large TUI to maintain.
- D — Same work as B, in a language chosen because OpenAI and xAI converged on it, which does nothing for "feels Google".

### Why
- **Small owned core:** both reports favour one for a solo builder, and O says explicitly "Do not fork a full terminal UI merely to obtain an agent loop" (G:178, O:301), which counts against A.
- **A's base is weak and off Google's path:** Gemini CLI is flagged as not tuned for Gemini 4 (G:43, O:90), posted the second-lowest same-model Gemini 2.5 Pro score in an unmatched leaderboard comparison (O:395), and Google moved individual users off it to agy (G:43).
- **C keeps the DX problem:** agy auto-denies shell tools in headless mode (L6) and carried 500+ open beta issues and shared-backend ToS bans (G:44), so a wrapper leaves the owner dependent on a proprietary engine they cannot fix.
- **B can mirror what Google ships:** agy is a Go binary with charmbracelet rendering (L1) and its tool dialect is now readable (L2, L3), while Rust's case rests on other vendors' choices (G:193 as cited in the brief, O:116-117).
- **What the excerpts do not show:** whether the co-training benefit (O:88) can be recovered through the public API by copying the dialect, and which of the two edit dialects Gemini 4 is served by default (L3); both must be measured on Gemini itself (G:100, O:373).

### What would change my mind
- **Co-training not reproducible:** if a same-model eval shows a minimal Go loop using the Antigravity dialect trailing agy by a wide margin on Gemini 4, I would switch to C.
- **Budget:** if the owner's metered budget cannot fund repeated paired eval runs, I would also switch to C, since it keeps subscription quota (L6).

### Risk if this is wrong
- **Wasted build:** months spent on a harness that underperforms agy on Gemini 4 because the co-trained behaviour lives in the proprietary engine, with a metered bill for discovering that.
- **What limits it:** building the eval suite first should surface this in weeks, before the TUI is built.

### Better option (only if one exists)
None as a separate foundation, but one refinement to B is worth taking. Put the engine behind a protocol boundary (G:181) and add agy over ACP as a second backend, so the eval suite can run agy as the same-model baseline on subscription quota and C remains available if the native loop loses.

### What makes it feel like Google built it
- **Engineering conventions:**
  - Go written to Google's Go style guide, with a public design doc before code.
  - Apache-2.0 with CONTRIBUTING and an AUTHORS-style copyright line naming the project's authors.
  - Protobuf-defined event and session schemas, which agy itself links (L1).
  - These are from my own knowledge of Google open-source practice, confidence medium-high.
- **Antigravity-compatible surface:**
  - The `view_file` / `run_command` / `replace_file_content` tool vocabulary and exact-unique-match, all-or-nothing edits (L2, L3).
  - `GEMINI.md`, `AGENTS.md` and `.agents/rules/` loading (G:44, O:90).
  - On-disk `task.md` / `implementation_plan.md` / `walkthrough.md` artifacts (G:44).
  - The same mode names: request-review, accept-edits, plan and auto (G:44).
- **Gemini-native capability and measurement:**
  - The google-genai Go SDK with Vertex AI and application-default credentials.
  - Context caching laid out for prefix reuse (G:180).
  - Effort tiers matching the low-to-xhigh model variants (L6).
  - A published, pinned, repeated-run benchmark against agy on the same Gemini model (O:260, G:14).
