VERDICT: C
CONFIDENCE: high

### Ranking
C — Keeps the coding hot path native and self-contained while offloading rarely used media maintenance to Google (E2, E5, E6).
A — Preserves single-binary and auth consistency, but makes a solo developer own every long-tail endpoint forever (E1, E6).
B — Minimises code but makes even high-value tools depend on a second binary, process, and auth reconciliation (E7).

### Why
Deep research and analyze are core to a coding agent and are already reachable via the Go SDK and Interactions API, so they justify native code with consistent accounts/credits and one-process behaviour (E1, E2, E5). TTS, music, video, and transcribe are long-tail, so reimplementing them buys little coding value for ongoing tracking of Google's API changes (E5, E6). Shelling out for only that tail, only when `gemini-api` is present, inherits Google's maintenance and degrades gracefully when absent instead of breaking core tools (E3, E7). Reading `agy` for version/credentials (E4) is a weaker precedent than delegating every tool call to a subprocess, so it does not justify option B for the hot path.

### Interactive vs headless / default vs opt-in
Native tools should be default in both modes, while shell-out media tools should be auto-detected in interactive use with a clear notice when `gemini-api` or its auth is missing. In headless/CI use they should require explicit opt-in/config, never prompt for auth or install, and fail closed for media only while native tools run unchanged.

### What would change my mind
If the SDK/Interactions surface materially lagged the CLI for deep research, or Google guaranteed the CLI's presence and shared auth/credit accounting with Gravity, B would become stronger. If media tools became central to coding workflows rather than long-tail, A would deserve reconsideration (E5).

### Better option (only if one exists)
none
