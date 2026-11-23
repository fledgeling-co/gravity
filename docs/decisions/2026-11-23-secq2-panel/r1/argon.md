VERDICT: A
CONFIDENCE: high

### Ranking
- A: Preserves the fail-closed guarantee (E1) with minimal solo-dev maintenance (E8), while still supporting containers and restricted hosts via an explicit, audited `--no-sandbox` flag.
- C: Recognizes that CI and eval containers already provide an outer boundary (E6), but its "or Gravity detects it is in one" clause silently auto-downgrades on container heuristics, violating E1 and assuming every container is safely isolated from host mounts or secrets.
- B: Treats human approval in `ask` mode as a substitute for a kernel boundary despite E4 and E5 explicitly noting it is not, and breaks headless execution which never prompts (E7).

### Why
Running model-issued shell commands without a kernel boundary exposes the host to file deletion, secret exfiltration, and prompt-injection payloads that application-level reviewers and `ask` mode cannot fully contain (E4, E5). Option A upholds the PRD's core security invariant: never downgrade to unsandboxed execution by surprise, requiring an explicit, logged `--no-sandbox` opt-in whenever the OS sandbox cannot be initialized (E1). While Option C attempts to streamline container and benchmark workflows (E6), auto-detecting a container and silently dropping the inner sandbox violates E1 and is unsafe because dev containers frequently mount host home directories, credentials, or sockets. For legitimate isolated environments like `diolog-swe-bench` or locked-down CI runners (E2, E6), passing `--no-sandbox` in the harness configuration is a one-line, explicit declaration that requires no new detection heuristics. Keeping a single fail-closed rule with one explicit override flag also minimizes complexity and security surface for a solo maintainer while keeping read-only tools immediately usable on any Linux machine (E8).

### Interactive vs headless
Both modes should fail closed by default when the OS sandbox is unavailable unless `--no-sandbox` (or an explicit policy flag) was provided at startup (E1, E7). The only difference should be UX: an interactive session can print a clear remediation message explaining why the command was blocked (e.g., missing `bwrap` or restricted user namespaces) and how to enable user namespaces or pass `--no-sandbox`, whereas headless mode should immediately terminate the action with a structured `sandbox_unavailable` policy error without prompting (E7).

### The ToS-signal concern
Yes: silently auto-downgrading whenever bubblewrap or user namespaces fail (or when a container environment is heuristically detected) masks broken host prerequisites, regressions in the sandbox setup, or unexpected privilege drops so the primary sandboxed path can rot unnoticed. Option A prevents this by failing closed loudly whenever the primary sandbox cannot be constructed, ensuring any fallback to `--no-sandbox` is a deliberate, logged choice by the operator (E1).

### What would change my mind
I would switch to a variant of C (without auto-detection) if empirical usage on mainstream Linux distributions showed that even basic Landlock + seccomp sandboxing (when `bwrap`/userns is blocked by distro `apparmor_restrict_unprivileged_userns`) cannot run out of the box, AND users refused to pass an explicit flag in container harnesses. I would also support a tiered kernel fallback if Gravity could drop only the `bwrap` namespace layer while still enforcing Landlock filesystem restrictions and seccomp filters when user namespaces are disabled, provided that degraded kernel state is explicitly opted into.

### Better option (only if one exists)
none

Assumptions:
- "The ToS-signal concern" refers to a degraded-mode / silent-fallback telemetry concern (copied from a shared panel prompt template) asking whether auto-fallback hides failures of the primary sandboxed execution path.
- In Option A, `--no-sandbox` can be passed by automated container harnesses (such as `diolog-swe-bench` in E6) in headless mode, satisfying both E6 and E7 without needing a separate `--host-is-sandboxed` alias.
- On Linux hosts where unprivileged user namespaces are disabled by default (e.g., recent Ubuntu AppArmor policy), Gravity's startup error under Option A can guide the user to either install an AppArmor profile/bwrap setuid binary or pass `--no-sandbox`, keeping ordinary Linux dev machines usable (E8).
