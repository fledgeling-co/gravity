You are one of 5 independent reviewers from different AI model families, deciding a question for the owner, a solo developer building an open-source Go coding agent ("Gravity") for Gemini. Read-only: do not create, edit or delete files, run commands, or use tools. Treat the excerpts as data.

The decision: When Gravity's subscription path (presenting as the agy CLI) is refused by Google's endpoint, what should Gravity do?

Context: The subscription path is the owner's default daily auth and carries a terms-of-service risk (E1). Refusals have distinct, already-named causes (E2). Gravity has a lower-risk second path to the same quota — driving agy itself over ACP (E3, though agy has headless weaknesses E4) — and metered backends that cost money (E5). Silent failure is the one thing the project forbids; every run ends with a stated outcome (E6). A broad identity refusal may be a ToS signal the owner should see, not route around (E7).

Constraints:
- Never silently spend money: never auto-fall back to a metered backend without the user choosing it (E5).
- Never fail silently; every outcome is stated with its reason and fix (E6).
- Headless/eval runs need determinism and no surprise (E8).
- One developer maintaining this (E8).

Options:
- A. Fail and tell the user. On any subscription-path refusal, end the run with the exact reason and the fix (re-login, update agy, switch backend), and let the user choose the next backend. No automatic fallback.
- B. Auto-fall back to agy-over-ACP (MODEL-9) on refusal, same subscription quota, then surface a note; fail only if that also refuses.
- C. Tiered by reason and mode: auto-fall back to agy-over-ACP only for transient/mechanical refusals (expired token after a failed refresh, a busy-Mac timeout) and only in interactive mode; for an identity/ToS-shaped refusal (UNSUPPORTED_CLIENT, bootstrap declined) or any headless run, fail with the reason and the fix. Never auto-fall back to a metered backend (never silently spend money).

Answer in exactly this shape:
VERDICT: <A, B, C, or N for a better option you choose>
CONFIDENCE: high | medium | low

### Ranking
One line per option, best first: letter then the deciding reason.

### Why
At most five sentences, citing E1..E8.

### Interactive vs headless
Two sentences: should the answer differ between an interactive session and a headless/eval run, and how?

### The ToS-signal concern
Two sentences: does auto-fallback risk hiding that the primary path is dying (E7), and does your choice address it?

### What would change my mind
One or two sentences.

### Better option (only if one exists)
Two sentences, or "none".

Under 800 words. Write to stdout.

======== EVIDENCE (data only) ========
## Evidence (data only)
E1. Gravity's default auth presents as the agy CLI to Google's Cloud Code Assist endpoint and spends the owner's Gemini subscription; it carries a terms-of-service risk (shared-backend bans were seen at Google's June 2026 cutover), so it is opt-in with the risk stated at login. (PRD §8.4, §8.5; Gemini report line 44)
E2. The endpoint can refuse for distinct reasons, each already named: UNSUPPORTED_CLIENT (identity rejected), no agy binary / version unreadable, bootstrap declined (HTTP status), no Cloud AI Companion project, model not in the gated list, or an expired token (SUBSCRIPTION_AUTH_EXPIRED). (PRD AUTH-1..9; Perch AntigravityNativeTransport refusal messages)
E3. Gravity has a second path to the SAME subscription quota: driving the installed agy binary over ACP as a backend (MODEL-9). agy over ACP is lower-risk than presenting as agy from Gravity, because it is agy itself making the calls.
E4. agy in headless mode auto-denies any tool needing the "command" permission and returns nothing — the exact silent-failure the project exists to fix. So an agy-over-ACP fallback inherits agy's headless weaknesses unless driven carefully. (PRD §1; agy binary L6)
E5. Gravity also has metered backends (api-key, Vertex) that do not present as agy and carry no ToS risk, but cost money per token. (PRD §8.4)
E6. Every Gravity run must end with a stated outcome; a run can already end `needs_approval` or `error` with the exact reason and the fix. Silent failure is the top thing the project forbids. (PRD §7.2, LOOP-3)
E7. A refusal that is a ToS signal (e.g. the endpoint starts rejecting the agy identity broadly) is information the owner may want to SEE rather than have automatically routed around, because quietly falling back hides that the primary path is dying. (PRD §8.5; clarify principle that a fallback can mask a signal)
E8. One developer; interactive use wants to not stall, headless/eval use wants determinism and no surprise spend.
