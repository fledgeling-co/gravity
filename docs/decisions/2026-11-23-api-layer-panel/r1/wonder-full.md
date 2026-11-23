VERDICT: A
CONFIDENCE: high

### Ranking
A — One mandatory transport already covers every backend, so it is the only transport that needs building (E3, E5).
B — Follows Google's stated direction (E1), but adds a second transport for backends that do not require it (E5).

### Why
The subscription path, the owner's default daily auth, speaks only `streamGenerateContent` through Cloud Code Assist, so a generateContent transport must be built and maintained under either option (E3). Because api-key and Vertex can also use generateContent, option B's Interactions transport is purely additional work rather than a replacement (E5). Gravity must keep and resend the full history client-side for its own masking and compaction, so Interactions' stateful, server-held context via `previous_interaction_id` would go unused and it would run in stateless mode anyway (E1, E6). Interactions' automatic thought-signature handling saves no implementation effort, because the subscription path already forces implementing the generateContent signature rules, and signatures must be preserved exactly on both APIs (E1, E2, E7). A single generateContent-family surface also aligns with the generateContent-shaped gateway used by diolog-swe-bench, keeping the benchmark path on the same conceptual mapping (E8).

### The maintenance cost
A is less for one developer: one streaming parser, one tool-call assembly and signature rule, and one error-mapping surface across subscription, api-key, and Vertex (E2, E3, E5). B doubles that surface for secondary backends while retaining all of A's complexity for the primary daily path (E3, E8).

### The risk if Interactions becomes mandatory
If Google deprecates generateContent for api-key/Vertex, B adjusts at near-zero cost on those backends while A must add an Interactions transport there (E1, E5). That migration under A is bounded to one new adapter, because Gravity already owns the full client-side history to translate into stateless Interactions input and the Go SDK already ships both surfaces (E5, E6).

### What would change my mind
A concrete deprecation date for generateContent on api-key/Vertex, an Interactions-only capability Gravity needs, or Cloud Code Assist exposing Interactions so the subscription path could move too (E1, E3, E5).

### Better option (only if one exists)
none
