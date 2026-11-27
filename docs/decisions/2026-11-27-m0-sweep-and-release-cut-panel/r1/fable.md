VERDICT: B
CONFIDENCE: medium

### Ranking
- B — three graded corpus tasks are the only step that tests the corpus-to-verifier path and the adapter's cost and token fields before a metered sweep depends on them.
- A — safe and inside every constraint, but it hands over launch commands whose grading path has never run; its status sync must also reconcile `wiring-status.md:41,67,106` with `:16`.
- C — spends metered dollars without the owner's confirmation, from a checkout that cannot name a suite version.

### Why
1. The only live adapter evidence is a one-step `gravityAdapter.run(...)` smoke (`decision.md:10`), not a corpus task graded by the verifier, so A's hand-off rests on an untested grading path.
2. The adapter returns `cost: { usd: null, source: 'unavailable' }` on every path (`gravity.ts:218,272`), records the requested model as `observedModel` (`gravity.ts:275`), and drops usage when `usage.input` is absent (`gravity.ts:258-266`), while M0 and the §18.4 gates need dollars and tokens per task (`prd.md:597-598,664`). The files are silent on whether the harness derives dollars elsewhere.
3. C is ruled out three ways: the prior panel recorded paired M0 baselines as `needs_confirmation: true` (`decision.json:23-24`); the PRD makes crossing to metered spend the user's explicit choice (`prd.md:236`); and that panel found the dirty checkout "cannot name a reproducible suite version" (`decision.json:55`), which EVAL-7 requires of every published number (`prd.md:577`).
4. The pilot can run unmetered: `BENCH_GRAVITY_BACKEND` selects the backend (`gravity.ts:232`), the subscription path was live-verified today (`wiring-status.md:16`), and direct-API Argon is returning 503s (`decision.md:15`). Its three tasks must come from the development split (`prd.md:590`).
5. The price doubling costs A and B equally, since `prd.md:653` says to run the baseline before 30 November. By my arithmetic the sweep is 80 tasks × 3 levels × 3 runs = 720 runs per harness, so the hand-off should be a priced spend question to the owner, not only documented commands.

### What would change my mind
I would move to A if the pilot cannot run without writing into the dirty `disclosure-desk-judging` checkout or the production benchmark DB, or if it can only run on the metered direct API; the files are silent on a scratch-DB switch and on whether tasks need Docker. I would move to C only on the owner's explicit confirmation of a dollar ceiling for the sweep.

### Risk if this is wrong
The pilot costs roughly an hour and some subscription quota, and a 503 or quota refusal could delay the rc1 cut without telling the owner anything A would not have. It also puts three more runs on the subscription account, whose ban risk the PRD rates Low–Medium (`prd.md:650`).

### Better option (only if one exists)
If the temporary clone pinned to `e1f4f4ad` (`decision.json:19`) holds the corpus (files silent), run B's pilot from that clone on three development-split tasks via the subscription backend, and keep the clone as the sweep's launch checkout with the adapter saved as a patch in Gravity's repo. Then close A's steps with one spend question to the owner, priced from the pilot's measured tokens, for the 720-runs-per-harness sweep before 30 November.
