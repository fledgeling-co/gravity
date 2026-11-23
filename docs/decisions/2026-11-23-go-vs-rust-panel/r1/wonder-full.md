VERDICT: A
CONFIDENCE: medium

### Ranking
A. Go — no demonstrated Rust advantage on task success or whole-system resources, and Go serves the still-binding Google-fit goal (M4).
B. Rust — lower startup floor (M1), but that edge does not survive to idle or task-level measurements (M2, M3).

### Why
On task success the evidence attributes variance to scaffold × model × task × budget, not implementation language: harness swaps move scores 8–29.2 pp and tokens per solve up to 40x (G:8, G:98, G:100), yet rankings fail to transfer across models (Spearman rho = −0.05, G:100; O:186, O:188, O:373), and the excerpts contain no controlled same-scaffold Go-vs-Rust comparison — silent on that point. Locally, the ~100-line Python mini-swe-agent matches Go-based agy on Gemini 4 Argon within the 95% interval at every effort level in diolog-swe-bench, while agy uses far fewer tokens at low/medium effort (55k vs 136k; 133k vs 368k), pointing at tool and context design rather than compiled language (M3). On resources, agy's 2,652 MB idle tree is overwhelmingly eager MCP subprocess spawning from its configuration, and its 341 MB core is below Codex's Rust core total (148+275+72 MB) while TypeScript Claude is lightest at 247 MB in one process (M2). Those millisecond and megabyte gaps sit against median task times of 192–824 seconds and 55k–368k tokens per task (M3), so model latency, subprocesses, and token discipline dominate. With system-level performance effectively tied, the earlier Google-fit rationale (M4) decides for Go; my own knowledge, medium confidence, adds that Go's faster solo-dev iteration compounds into more eval cycles on the scaffold variables the evidence says actually move scores (G:100, G:112).

### Is Rust more performant here?
At the process floor, yes: Rust codex and grok start in 11 ms at ~20 MB peak RSS versus Go agy's 59 ms and 123.5 MB (M1). At the harness level, no: idle core memory does not favour Rust (M2), and token efficiency differences of up to 40x trace to design choices such as no-action turns, not language (G:84, G:100, O:374). Language overhead is real but second-order here; harness design is the measured performance variable.

### The harness to beat
(1) Resource utilization — Goose (Rust/Tokio): 40x lower tokens per solve than OpenCode on Terminal-Bench Pro and Pareto leader in controlled trials (G:50, G:84, G:100); on local startup/RSS the bar is codex/grok (11 ms, ~20 MB, M1), and the excerpts give no local Goose memory measurement.
(2) Short-horizon task success — mini-swe-agent: tied with agy on the owner's Gemini benchmark at all efforts (M3), within ±2 pp of Claude Code in repeated runs (O:11, O:373), and holder of the top standardized SWE-bench Pro score (61.5%, Claude models, so transfer to Gemini is unproven, G:49, G:100).
(3) Long-horizon task success — too thin to name one: METR holds its scaffold fixed and cross-harness long-horizon ablations are missing (G:102), and the available scaffold comparisons on time horizons are non-significant (O:375).

### What would change my mind
A controlled prototype of the identical scaffold in both languages on diolog-swe-bench (Gemini, effort-matched) showing Rust materially lower idle/peak memory or wall-clock at equal pass rate and tokens. Dropping the "feels Google-built / get hired" goal would also reopen it.

### Risk if this is wrong
If Rust's floor advantage compounds at scale (many parallel subagents, long-lived daemons), a Go core could carry a persistent memory penalty and force a costly rewrite for a solo developer. Choosing Rust wrongly carries the symmetric risk: slower iteration on scaffold design — the variable the evidence actually rewards — plus loss of the Google-fit signal (M4).

### Better option (only if one exists)
none
