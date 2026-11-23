VERDICT: A
CONFIDENCE: high

### Ranking
- A: Preserves stated-outcome guarantees, surfaces every ToS or auth signal immediately, avoids inheriting `agy`'s subprocess silent-denial bugs, and keeps a solo codebase simple and deterministic.
- C: Correctly protects headless determinism and explicit `UNSUPPORTED_CLIENT` signals, but adds fragile mid-run backend switching onto a flawed ACP path for a tiny mechanical-refusal slice where `agy` will usually fail too.
- B: Masks ToS enforcement signals (E7), breaks headless/eval determinism (E8), and routes runs directly into `agy`'s non-interactive silent-failure weaknesses (E4, E6).

### Why
Gravity's named refusal taxonomy (E2) leaves almost no failure mode where auto-falling back to `agy`-over-ACP (E3) cleanly rescues a run: missing binaries, missing Companion projects, and gated models fail on ACP too, while an expired token after a failed refresh either shares dead credentials with `agy` or signals session revocation (E1, E7). Worse, spawning `agy` non-interactively over ACP exposes the session to `agy`'s `command`-permission auto-denial and empty returns (E4), reintroducing the exact silent-failure hazard Gravity exists to eliminate (E6). Metered backends carry no ToS risk, but auto-switching to them is ruled out because Gravity must never spend money without explicit user choice (E5). Failing immediately with the exact refusal reason and remediation command honours the stated-outcome invariant (E6), guarantees determinism (E8), and spares a solo developer from maintaining a rarely exercised mid-run backend-failover path (E8).

### Interactive vs headless
Neither mode should automatically fall back to another backend on refusal, keeping backend semantics predictable in interactive sessions and strictly deterministic in headless/eval runs (E4, E8). Only recovery ergonomics should differ: a headless run exits immediately with a structured `error` outcome, refusal code, and fix (E6), whereas an interactive TUI can show that refusal and let the user explicitly choose to re-login or retry with `agy-acp` or a metered backend without losing their prompt (E3, E5).

### The ToS-signal concern
Yes: auto-fallback risks hiding that the primary path is dying because real-world endpoint enforcement (E1) often manifests first as token-refresh failures, HTTP status rejections, or throttling before a clean `UNSUPPORTED_CLIENT` code appears (E2, E7). Option A addresses this completely by surfacing every refusal directly to the owner at the moment it happens rather than routing around it (E6, E7).

### What would change my mind
I would move to Option C if MODEL-9 (`agy`-over-ACP) were demonstrably insulated from E4's silent `command`-denial bug and operational telemetry showed recurring transient native-endpoint failures where `agy`'s own session remained healthy and unrelated to ToS enforcement.

### Better option (only if one exists)
none

Assumptions:
- Appending this `Assumptions` block per global user reporting rules does not break downstream parsing of the required `VERDICT:` and section headers.
- Option A permits an interactive TUI to preserve the user's unsent prompt and offer an explicit backend/re-login choice after ending the refused attempt, as long as no fallback executes automatically.
- Local network/socket retries on the *same* backend (e.g., a single retry on a local timeout before declaring refusal) count as normal transport handling rather than backend fallback.
