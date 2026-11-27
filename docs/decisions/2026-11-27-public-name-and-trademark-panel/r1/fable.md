VERDICT: C
CONFIDENCE: medium

### Ranking
- C — The project already commits to this gate in three places, and it costs nothing while the repo is local-only.
- B — Probably where the name ends up, but it cannot be done well today: it needs the owner's choice of name, a search on that name, and a prompt eval that is blocked.
- D — Keeps `gty` and leaves "Gravity" in the splash, config path and error domain, so it carries two names without removing the mark from the product.
- A — Breaks the PRD's own mitigation and the README's stated promise.

### Why
1. The gate is already written down: the §22 mitigation (`docs/prd.md:649`), the README (`README.md:47-48`), the owner-gated list (`docs/wiring-status.md:69`, `:147`) and the M6 "Name review" scope (`docs/prd.md:670`) all say so, which rules out A.
2. B is not a mechanical rename: TUI-19 animates the letters of `gravity` (`docs/prd.md:548`), the system instruction opens "Gravity is a coding agent" (`docs/wiring-status.md:114-115`), and PROMPT-6 requires a paired eval for any prompt change (`docs/prd.md:130`), which needs the billing-enabled key the owner has not supplied (`docs/wiring-status.md:67`).
3. The risk is larger than "ordinary English word" allows: the tool is built to replace `agy` (`docs/prd.md:5`), aims to "feel Google-built" (`docs/prd.md:44`), names Google engineers as readers (`docs/prd.md:66`), and TUI-2 retired the "not a Google brand colour" constraint (`docs/prd.md:528`) that §22 still lists as a name mitigation (`docs/prd.md:649`).
4. From my own knowledge (medium confidence): confusion analysis weighs mark similarity, identical goods and intent together, a non-affiliation notice does not offset them, and "Gravity" is a crowded term in software classes, so a class 9/42 search will not come back empty.
5. The files are silent on any completed search (`docs/prd.md:681` lists it as open), on the fallback name itself, and on the literal `dev.gravity.cli` (AUTH-7 says only "a Gravity-owned service name", `docs/prd.md:217`).

### What would change my mind
I would move to B if the owner already has a fallback name they like and the billing key arrives, so the PROMPT-6 eval can run, or if a public date is set within weeks. I would move to A only on a written counsel opinion that "Gravity" can coexist with "Antigravity" for this product.

### Risk if this is wrong
If renaming now was right, the rename lands at M6 alongside signing, evals and the published report, with more docs and the owner's local config, keychain and session state to migrate; that costs days, not legal exposure. The larger risk is the gate being skipped: the three files show it only as prose, with no mechanical check, and a skipped gate means the forced rename after launch that §22 names (`docs/prd.md:649`).

### Better option (only if one exists)
C with two amendments. First, route every name string, path and the error domain through one constant now, with a test that fails on stray literals; the value stays the same, so the prompt bytes and hash do not change, and the later rename is one commit plus the splash. Second, write the gate's pass rule now as "rename at M6 by default unless the owner signs off on keeping the name with a search result or counsel note in hand", because a class 9/42 search shows whether "Gravity" is taken, not whether Google objects to it beside "Antigravity".
