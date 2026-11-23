VERDICT: C
CONFIDENCE: high

### Ranking
C: Preserves single-binary, in-process execution and unified credit accounting on the coding hot path while offloading high-churn media maintenance to Google's CLI.
A: Keeps the single-binary ethos and exact account/credit control everywhere, but burns scarce solo-maintainer capacity chasing low-ROI media API churn.
B: Minimizes Go wrapper code, but breaks out-of-the-box single-binary execution and complicates auth/credit reconciliation on core coding tools the Go SDK already covers.

### Why
Gravity's core identity relies on a self-contained single Go binary (E1) and unified account/credit tracking (§8.6), which Option B undermines on the primary coding workflow by requiring a second binary, child processes, and cross-process auth reconciliation (E7). The `agy` precedent (E4) only reads an installed binary for subscription credentials rather than shelling out for API tool execution, whereas `google.golang.org/genai` already exposes `analyze`, `files`, `image`, and `client.Interactions` for Deep Research directly in-process (E2). Implementing those high-value coding tools natively in Go (E2, E5) keeps zero external runtime dependencies, one process, and exact token/credit accounting (§8.6, E1, E7) for nearly all coding sessions. Conversely, natively maintaining `tts`, `music`, and `video`—with async polling, media framing, and frequent parameter churn—violates the first-order solo-maintenance constraint (E6) for capabilities rarely on the coding hot path (E5). Dynamically delegating those long-tail media tools (and `transcribe`, unless folded into multimodal `analyze`) to Google's stateless `gemini-api` CLI only when installed (E3) bounds Go maintenance to a thin subprocess adapter with zero idle-process overhead (E7).

### Interactive vs headless / default vs opt-in
Enable the native Go coding tools (`analyze`, `deep research`, plus SDK-native `files`/`image`) by default, and gate CLI-backed media tools behind `gemini_cli = "auto" | "on" | "off"` (`auto` default), registering them only when `gemini-api` is on `PATH` and Gravity can inject the active account's reconciled credential per invocation without using ambient CLI auth (§8.6, E7). In interactive mode, display a one-line install hint if a user requests an unavailable media tool and confirm before costly long-running jobs (`video`, `deep research`); in headless mode, omit unavailable CLI tools from the tool schema (or fail fast with a structured missing-dependency error when `gemini_cli = "on"`) under strict non-interactive timeouts.

### What would change my mind
I would switch to A if `google.golang.org/genai` adds turnkey, stable helpers for `tts`, `music`, and `video` (E2, E6), or if `gemini-api` cannot accept per-invocation injected credentials without breaking Gravity's account and credit reconciliation (§8.6, E7). I would switch to B only if the Go SDK's `Interactions` and `analyze` surfaces chronically lag behind `gemini-api` (E2, E3) while `gemini-api` provides stable machine-readable usage telemetry across every Gravity account type (§8.6, E7).

### Better option (only if one exists)
none

Assumptions
- Appended this global-rule `Assumptions` block after the requested template rather than omitting it, as user global rules take precedence.
- Treated `gemini-api` CLI as supporting stateless per-process credential injection (such as an environment variable) so Gravity can reconcile active API-key accounts without relying on ambient CLI login state.
- Treated SDK-native `files` and `image` (listed in E2) as natural companions to native `analyze` under Option C's Go side rather than requiring a separate `N` verdict.
