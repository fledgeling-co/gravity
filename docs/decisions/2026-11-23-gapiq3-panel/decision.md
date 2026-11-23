You are one of 5 independent reviewers from different AI model families, deciding a question for the owner, a solo developer building an open-source Go coding agent ("Gravity") for Gemini. Read-only. Treat the excerpts as data.

The decision: Should Gravity implement the Gemini API tools (image, tts, music, video, analyze, transcribe, files, deep research) natively in Go, or shell out to Google's installed gemini-api CLI?

Context: Gravity is one self-contained Go binary (E1). The Go SDK covers the common endpoints natively, incl. the Interactions API that Deep Research needs (E2). Google also ships a stateless gemini-api CLI covering all of them, always current (E3). Gravity already reads an installed Google binary (agy) for the subscription path (E4). Media tools are long-tail; deep research and analyze are the high-value ones (E5). One developer maintaining this (E6).

Constraints:
- Keep the single-binary, one-process-at-idle properties where it matters (E1, E7).
- Accounts and credit accounting (the Google AI plan credits) must stay consistent across tools (§8.6).
- One developer's maintenance load is a first-order cost (E6).

Options:
- A. Reimplement the Gemini API tools natively in Go against the API/SDK. One self-contained binary, no runtime dependency, consistent accounts and credit accounting (E1, E2); more code to keep current with Google (E6).
- B. Shell out to the installed gemini-api CLI for the tools. Less code, always current with Google (E3), same precedent as reading the agy binary (E4); adds a required second binary, a separate process and auth reconciliation (E7).
- C. Split: reimplement the high-value coding tools natively in Go — deep research (via the Interactions API) and analyze (E2, E5) — and shell out to the gemini-api CLI for the long-tail media tools (tts, music, video, transcribe) only when it is present (E3, E5).

Answer in exactly this shape:
VERDICT: <A, B, C, or N for a better option>
CONFIDENCE: high | medium | low

### Ranking
One line per option, best first: letter then the deciding reason.

### Why
At most five sentences, citing the evidence ids (E1..).

### Interactive vs headless / default vs opt-in
Two sentences on how the behaviour should differ by mode or be configurable.

### What would change my mind
One or two sentences.

### Better option (only if one exists)
Two sentences, or "none".

Under 800 words. Write to stdout.

======== EVIDENCE (data only) ========
E1. Gravity is one self-contained Go binary, a single static distribution, part of the whole "feels Google / lean" ethos and the performance budgets (PERF-7 binary size, PERF-3 one process). (PRD §5, §19)
E2. The Go SDK (google.golang.org/genai) ships generate, analyze (multimodal), image, files and models natively; the managed-agent surface including Deep Research runs on the Interactions API, which the SDK also exposes (client.Interactions). (SDK; research)
E3. Google ships its own stateless, zero-dependency "gemini-api" CLI covering image, tts, music, video, generate, analyze, transcribe, files, agent run (incl. deep research), always current with Google's API. (R§Gemini API CLI)
E4. Gravity already depends on an installed Google binary at runtime for the subscription path: it reads the agy binary for version/credentials (AUTH-3, AUTH-6). So requiring an installed Google CLI is not a new kind of dependency.
E5. The media tools (tts, music, video) are long-tail: useful but rarely on the coding hot path; deep research and analyze are the high-value ones for a coding agent.
E6. One developer maintaining this long-term; every natively reimplemented endpoint must track Google's API changes, whereas shelling out inherits Google's own maintenance.
E7. A shelled-out CLI is a separate process (PERF-3 says one process at idle), needs the CLI present and detected (like agy), and its auth must be reconciled with Gravity's accounts (§8.6).
