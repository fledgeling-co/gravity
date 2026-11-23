VERDICT: C
CONFIDENCE: medium

### Ranking
- C: keeps fail-closed as the default and gives the legitimate case (the host is already the boundary) a recorded, named path — provided the declaration grants the downgrade and detection never does.
- A: correct and cheapest to maintain, but pushes every container and CI user onto `--no-sandbox`, which then stops meaning anything.
- B: breaks E1 as written, because an automatic downgrade is a surprise downgrade, and it cannot work headless at all.

### Why
E1 says any downgrade is explicit and recorded, and B's automatic fallback is neither chosen nor explicit, so it is out on the PRD's own terms. Human approval is also not a substitute for a kernel boundary (E4, E5): a person approving the fortieth command in a session will not catch an injected one, and the reviewer is explicitly not a boundary. A alone is safe but treats a throwaway eval container and a developer's laptop the same way (E2, E6), which teaches users to pass `--no-sandbox` by reflex. C separates "I have a boundary elsewhere" from "I accept no boundary", which makes the log meaningful and costs one developer little: one flag, one refusal path, one log field (E8). The condition is that detection only suggests the flag in the refusal message, because "in a container" does not mean "isolated" when the home directory, credentials or the Docker socket are mounted.

### Interactive vs headless
Yes: an interactive session may respond to sandbox failure with a one-time, per-session prompt that names the cause and offers ask mode without a sandbox, recording the answer, since that is an explicit choice rather than a surprise. Headless never prompts (E7), so it ends with a distinct `sandbox_unavailable` status unless the policy file or flag already declares the host sandboxed.

### The ToS-signal concern
Yes, automatic fallback is exactly how a dying primary path goes unnoticed: runs keep succeeding in degraded mode and nobody learns that bubblewrap stopped working on, say, a new distro default. C addresses it only if every run records its sandbox state (`bwrap`, `host-declared`, `none`) in the log and the headless result, so an eval shows the rate of non-sandboxed runs instead of absorbing it.

### What would change my mind
Evidence that sandbox creation fails on a large share of ordinary desktop installs (for example distros that restrict unprivileged user namespaces by default) would move me toward the interactive prompt as the main path, not an edge case. Evidence that users pass `--host-is-sandboxed` on bare laptops as freely as `--no-sandbox` would collapse C back into A.

### Better option (only if one exists)
Add a middle tier to C: when bubblewrap or user namespaces are missing, still apply Landlock and seccomp, which need neither, and record the run as `partial`. That keeps a real kernel filesystem boundary on most hosts where the full sandbox fails, so the refuse-or-declare path becomes rare; I have not checked what network restriction that tier would lose without a namespace.
