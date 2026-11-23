VERDICT: C
CONFIDENCE: high

### Ranking
C — Uses the already-named refusal reasons to recover only when recovery is safe, visible, and appropriate to the mode.
A — Always preserves the signal and determinism, but unnecessarily stalls interactive work for transient mechanical failures.
B — Maximises continuity, but masks identity refusals and imports agy's headless silent-failure mode.

### Why
The refusal classes are already distinguished (E2), so tiering adds classification, not a new detection problem. For transient failures in interactive use, agy-over-ACP reaches the same subscription quota through agy itself and is lower-risk than Gravity presenting as agy (E1, E3), while never triggering metered spend (E5). Identity or bootstrap refusals may indicate that the primary path is being rejected broadly, so they should stop with the exact reason and fix rather than be routed around (E6, E7). Headless fallback is especially unsafe because agy can auto-deny command tools and return nothing (E4), violating determinism and the no-silent-failure rule (E6, E8). For a solo maintainer, C keeps the special case narrow and auditable instead of making every refusal an automatic backend switch (E8).

### Interactive vs headless
Yes: interactive runs may fall back to agy-over-ACP for transient or mechanical refusals, provided the switch is announced in the run outcome. Headless and eval runs should never switch backends automatically; they should fail deterministically with the refusal reason and prescribed fix.

### The ToS-signal concern
Yes, unconditional fallback could hide a broad identity rejection until the owner discovers the primary path has been dying for some time (E7). C addresses this by treating UNSUPPORTED_CLIENT and declined bootstrap as stop-and-report events, while requiring even permitted fallbacks to be stated rather than silent.

### What would change my mind
Evidence that the named refusal classes cannot reliably distinguish transient failures from identity rejection would favour A. Evidence that agy-over-ACP becomes fully deterministic and non-silent in headless mode would weaken, but not eliminate, the case against B.

### Better option (only if one exists)
none
