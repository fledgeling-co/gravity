VERDICT: A
CONFIDENCE: high

### Ranking
- A. Go: nothing in the evidence ties a harness's task success or token cost to its language, and Go keeps the Google fit that the earlier panel chose it for (M4).
- B. Rust: it buys at most a lower startup and memory floor that the excerpts do not isolate to language, and it gives up the Google-house-language argument (M4).

### Why
The Rust binaries start fastest and smallest (11 ms, about 20 MB), but TypeScript claude is within 2 ms and 7 MB of them, so agy's 59 ms and 123.5 MB is an agy build fact rather than a Go ceiling (M1). At idle the ordering reverses: codex's Rust core totals 495 MB across three processes against agy's 341 MB Go core, and 2.3 GB of agy's 2,652 MB tree is 22 eagerly spawned Node MCP servers (M2). Task success and token cost move with harness design: 12–29 pp and 40x in tokens per solve across harnesses, with the 40x traced to no-action turns (G:8, G:100, O:374). A roughly 100-line Python loop matches or beats agy on the owner's benchmark at two of three effort levels (M3) and held the top standardised SWE-bench Pro score (G:49). From my own knowledge (medium confidence), a lean Go CLI can start in under 20 ms with tens of MB RSS; the excerpts contain no such measurement.

### Is Rust more performant here?
Only marginally, and not where it counts. Rust probably gives a somewhat lower memory and startup floor, though M1 and M2 cannot isolate language: TypeScript nearly matches Rust at startup, and a Rust core idles heavier than a Go one. The large costs are design choices: eager per-server MCP processes (M2), wasted turns (G:100), compaction policy (O:378) and tool/edit format (G:102, G:112). No excerpt shows language affecting pass rate.

### The harness to beat
1. Resource utilization: no single harness wins every axis.
   - Startup: codex and grok, at 11 ms and about 20 MB (M1).
   - Idle footprint: claude, at 247 MB in one process through a single MCP router, with grok at 268 MB (M2).
   - Tokens on Gemini: agy, at 55k vs 136k and 133k vs 368k against mini (M3).
   - Tokens elsewhere: Goose leads tokens per solve, but on Qwen and MiniMax from single runs (G:100, O:374).
2. Short-horizon task success: mini-swe-agent on Gemini.
   - It ties agy at low and high effort and leads by 20 pp at medium, though the ±22.9 interval includes zero and the serving route differs (M3).
   - On the observational Terminal-Bench 2.0 board for Gemini 2.5 Pro, Terminus 2 scores 32.6%, mini 26.1% and Gemini CLI 19.6% (O:395).
   - No harness is a statistically clear winner on Gemini.
3. Long-horizon task success: the evidence is too thin to name one.
   - METR holds the scaffold fixed, so multi-hour harness variance is unmeasured (G:102), and its one harness comparison found no significant difference (O:375).
   - Terminal-Bench 4 is cited for one non-Gemini result (G:147).
   - Rankings do not transfer across models (G:100, O:373).
   - Compaction and memory are the measured long-run levers (O:378, O:390).

### What would change my mind
A like-for-like prototype of the same loop in Go and Rust, showing Go's idle RSS or streaming latency costing measurable pass rate or wall-clock on diolog-swe-bench. Evidence that Google's own agent tooling is moving to Rust would also do it.

### Risk if this is wrong
The Go harness carries a few tens of MB more memory and some GC overhead than a Rust one would, and loses a headline benchmark-startup comparison to codex and grok. It is a rewrite-sized cost only if a hard resource target later proves unreachable in Go, which the excerpts do not suggest.

### Better option (only if one exists)
None on language. Within A, set the performance targets as design budgets taken from the measured leaders: lazy MCP through one router process (M2), a turn cap with voluntary stopping (G:84), progressive compaction (O:378), and effort-matched paired runs against mini and agy on diolog-swe-bench as the release gate (M3).
