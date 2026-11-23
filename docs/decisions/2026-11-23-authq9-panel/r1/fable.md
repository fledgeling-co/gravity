VERDICT: A
CONFIDENCE: medium

### Ranking
- A — one deterministic behaviour in both modes, every refusal seen by the owner, and the least code for one maintainer.
- C — the right instinct about reasons and modes, but its auto-fallback cases are better fixed by a retry or re-login than by swapping backends, and the reason classifier becomes a permanent maintenance surface.
- B — routes around identity refusals, which is the one signal the owner most needs to see, and hands headless runs to agy's silent auto-deny.

### Why
The refusal causes in E2 are almost all things a fallback cannot or should not fix. UNSUPPORTED_CLIENT and a declined bootstrap are the ToS-shaped signals of E1 and E7. A missing agy binary or unreadable version breaks the ACP path too (E3). A missing project or a gated model is likely account-level and would follow the user to ACP, though the evidence does not say so. That leaves C's two transient cases, where a bounded retry or a re-login prompt repairs the primary path directly. Swapping to agy-over-ACP is not a like-for-like transport change either: it puts agy's own behaviour in charge mid-run, including the auto-deny that returns nothing (E4), so an automatic swap risks the failure E6 forbids. A already satisfies E5 and E6 by construction, and E8 favours the option with no classifier to keep in step with Google's changing error strings.

### Interactive vs headless
The policy should be the same in both (no automatic backend switch); only the delivery differs. An interactive session shows the reason and offers the next backend as a one-key choice so it does not stall (E8), while a headless run ends `error` with the reason and fix and a non-zero exit (E6).

### The ToS-signal concern
Yes: under B, and under C if a refusal is misclassified, a broad identity rejection would look like a slightly slower session with a note, and the owner could keep presenting as agy while the path is dying (E7, E1). A addresses it fully, because every refusal reaches the owner with its named cause before anything else runs.

### What would change my mind
I would move to C if refusal logs showed that transient causes dominate, that retry or refresh does not clear them, and that agy-over-ACP can be driven so the E4 auto-deny always surfaces as a stated outcome. I would also reconsider if the interactive prompt proved to interrupt daily work often enough to hurt.

### Better option (only if one exists)
None as a separate option, but two refinements to A are worth building: a bounded retry or token refresh before declaring a refusal, and an explicit opt-in setting (for example `on_refusal: acp`, interactive only, never applied to identity-shaped refusals) that the owner can turn on later. That gives C's convenience as a recorded user choice rather than a default.
