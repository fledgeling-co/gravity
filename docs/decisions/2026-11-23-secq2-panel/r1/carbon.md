VERDICT: A
CONFIDENCE: high

### Ranking
A: Preserves the explicit-only downgrade guarantee (E1) and kernel boundary (E4) with minimal maintenance burden for a solo developer (E8), while letting isolated harnesses opt out explicitly via `--no-sandbox` (E6).
C: Fails closed on bare hosts, but auto-disabling the sandbox whenever a container is detected violates explicit-only downgrade (E1) and wrongly assumes every container (such as a devcontainer mounting `$HOME` or cloud credentials) is a safe isolation boundary (E4).
B: Automatically drops the kernel boundary (violating E1), relies on fallible human per-command review against untrusted or prompt-injected commands (E4, E5), and breaks headless runs which never prompt (E7).

### Why
Running model-issued shell commands without a kernel boundary exposes the host to file deletion, credential exfiltration, and prompt injection that command reviewers and human approval prompts cannot reliably stop (E4, E5). Option A upholds the core invariant that unsandboxed execution never happens without an explicit, logged `--no-sandbox` flag, while keeping read-only exploration functional on restricted Linux hosts (E1, E2). Unlike tools that ship OS sandboxing off by default (E3), Gravity's default-safe posture only holds if unavailable `bubblewrap` or user namespaces fail closed with an actionable diagnostic rather than silently degrading. Option C's automatic container detection is a security footgun because devcontainers and CI pods routinely mount host `$HOME`, SSH keys, or production tokens, whereas genuinely isolated harnesses like `diolog-swe-bench` can trivially pass `--no-sandbox` once in their runner configuration (E6). Keeping one fail-closed rule and one explicit override flag also spares a solo maintainer from supporting brittle container heuristics or degraded execution paths (E7, E8).

### Interactive vs headless
Both modes should enforce the exact same fail-closed policy—refusing shell execution unless `--no-sandbox` is explicitly passed—so security guarantees never diverge between interactive sessions and automation (E1, E7). They should differ only in failure ergonomics: an interactive session can continue read-only planning/search while displaying how to enable `bubblewrap`/user namespaces or restart with `--no-sandbox`, whereas a headless run should fail deterministically by policy unless the caller explicitly supplied `--no-sandbox` (E6, E7).

### The ToS-signal concern
Yes: automatic fallback (to `ask` mode in B or via container detection in C) hides broken sandbox prerequisites—such as missing `bubblewrap`, AppArmor user-namespace restrictions, or CI image regressions—masking that the primary kernel-sandboxed path is dying in real deployments and causing unexpected headless `needs_approval` halts (E2, E7). Option A addresses this directly by failing closed whenever sandbox setup fails, ensuring broken environments surface immediately instead of silently eroding the default boundary (E1).

### What would change my mind
I would adopt a narrowed C (explicit `--host-is-sandboxed` config/flag only, with zero auto-detection) if downstream audit logs needed to distinguish "delegated to an external VM/container boundary" from "unsandboxed on a bare host" (E1, E6). I would only support automatic Linux fallback if a userns-free kernel mechanism (e.g., Landlock + seccomp) provided isolation equivalent to `bubblewrap` across filesystem, process, and network boundaries on target kernels (E2, E4).

### Better option (only if one exists)
none

Assumptions:
- Appended this `Assumptions` block to satisfy the global reporting rule while keeping the panel response template intact above it.
- Evaluated Option C as written—including automatic container detection ("or Gravity detects it is in one")—rather than a modified C without auto-detection.
- Assumed `--no-sandbox` in Option A works in headless/eval invocations (E6, E7) as an explicit policy CLI flag recorded in logs.
