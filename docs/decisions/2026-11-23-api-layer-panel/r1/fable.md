VERDICT: A
CONFIDENCE: high

### Ranking
- A — the subscription path forces a generateContent implementation anyway (E3), so a second transport adds cost without removing any.
- B — it follows Google's stated direction (E1), but its main benefits are ones Gravity cannot use (E6) or must build regardless (E2, E3).

### Why
The daily-auth path speaks only streamGenerateContent (E3), so the generateContent signature rules must be implemented correctly under either option (E2). That leaves Interactions' automatic signature handling saving nothing (E1). Its other benefit, server-held state, is unusable because Gravity resends the full history for masking and compaction (E6). The benchmark route is also generateContent-shaped (E8), so under A the daily path, the metered backends and the benchmarks all exercise the same request-building and history logic, while B benchmarks code the owner does not run daily. One caveat on A's "one code path": it is really one canonical request with thin per-backend wrappers, namely the Cloud Code envelope (E3, with its xhigh mapping, E4) and the OpenAI-compatible gateway (E8). My inference, not in the evidence, is that Gravity's history rewriting means it must understand signature placement itself rather than rely on appending SDK response objects (E1, E2, E6).

### The maintenance cost
A is less for one developer: one history model, one signature regime and one set of streaming and error semantics, with backends differing only in auth and envelope (E3, E5). B adds a second wire format, a second streaming event model and a second test matrix, and both have to stay behaviourally identical behind the interface (E1, E8).

### The risk if Interactions becomes mandatory
Under A, the cost is one stateless Interactions adapter (store=false, full history resent, E1) for api-key and Vertex, which is the work B pays up front, deferred until it is needed and written against a more settled API. Under B, the cost is nothing new, but generateContent cannot be deleted while the subscription path requires it (E3), so B never gets back to one transport.

### What would change my mind
I would switch to B if a model or capability that measurably improves agent results were available only through Interactions on the metered backends. I would also revisit if Cloud Code Assist started exposing Interactions, since that would remove the constraint in E3.

### Better option (only if one exists)
None. The one refinement to A is to keep Gravity's canonical history in generateContent's content/part shape behind a narrow backend interface, so a stateless Interactions adapter can be added later without touching masking or compaction (E1, E6).
