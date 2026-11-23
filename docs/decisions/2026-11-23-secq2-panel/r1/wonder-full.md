VERDICT: C
CONFIDENCE: medium

### Ranking
C — preserves fail-closed default while recognizing an outer isolation boundary as legitimate, instead of forcing a generic security-off flag.
A — safe and simple, but conflates “already isolated by the host” with “unsandboxed,” training users to reach for `--no-sandbox`.
B — automatic downgrade substitutes fallible human approval for a kernel boundary and happens by surprise.

### Why
C keeps E1’s rule that Gravity never silently runs model-issued commands unsandboxed, while making the E6 case — CI, evals, and devcontainers already inside a host-provided boundary — a recorded, first-class configuration rather than an override. B is unsafe because E4 states reviewer and approval checks mitigate but do not replace a kernel boundary, and an approver can be misled by the same untrusted content Gravity treats as hostile under E4. A is acceptable, but on the E2 hosts where namespaces are unavailable for structural reasons it pushes every legitimate container user onto `--no-sandbox`, eroding the meaning of that flag. For one developer under E8, C costs little if scoped tightly: an explicit declared flag plus conservative detection signals, not a detection heuristics arms race. Detection alone should be treated as evidence presented to the user, with the explicit declaration being what authorizes the downgrade.

### Interactive vs headless
In interactive use, Gravity may surface its detection evidence and let the user confirm the host-as-sandbox declaration once, recorded in the log. In headless mode, per E7, it must never prompt or auto-downgrade on detection alone: only a pre-declared policy flag permits nested-less execution, otherwise it refuses or ends `needs_approval`.

### The ToS-signal concern
Yes — B-style auto-fallback would mask a dying primary path, because sessions keep succeeding while sandbox creation quietly fails everywhere, consistent with E7’s warning that headless policy must decide rather than improvise. C addresses this by keeping refusal as the loud default and recording host-is-sandboxed runs as a distinct category, so sandbox-creation failures remain countable and distinguishable from legitimately outer-isolated runs.

### What would change my mind
Evidence that conservative container/isolation detection has frequent false positives on ordinary machines, or that users treat `--host-is-sandboxed` as a routine workaround on bare hosts, would push me to pure A.

### Better option (only if one exists)
none
