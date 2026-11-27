VERDICT: B
CONFIDENCE: medium

### Ranking
- B — cuts the DMG and fills the one piece of M0 that does not exist yet, with no write outside Gravity.
- A — safe and correct, but re-proves a signing chain the ledger already records as verified on 2026-11-23 and leaves the adapter unwritten with the 1 December price doubling four days out.
- D — waits on billing, Harbor and the name, none of which gate a local artifact or adapter code.
- C — writes into a tree where the adapter's own neighbours are mid-edit, and spends subscription quota on a batch run the owner has not approved.

### Why
The 24 November deferral was conditional on a real task (`docs/status/2026-11-24-whats-left/questions.json:101-105`), and that condition is now met (`docs/wiring-status.md:16`); the local cut publishes nothing, and its only external call is the Apple notarization upload (`scripts/make-macos-dmg.sh:65`), which already ran once on 2026-11-23 (`docs/goals/requirements.tsv:66`). The adapter is a real gap: I listed `/Volumes/LLMs/Dev/diolog-swe-bench/packages/harness/src/adapters/` and it has no `gravity.ts`, while the ledger marks `EVAL-3` done citing only `internal/eval/suites.go` (`docs/goals/requirements.tsv:76`), against a PRD that places it in that repo (`docs/prd.md:573`), puts it in M0 (`docs/prd.md:664`) and wants the baseline run before prices double (`docs/prd.md:653`). C fails on evidence: `git status` there shows 98 changed paths on `disclosure-desk-judging`, including `packages/harness/src/adapters/antigravity.ts` and `packages/harness/src/config/routes.ts`, the file a `gravity` adapter would be modelled on and the one it registers in, and a pilot from that tree could not name a reproducible suite version (`docs/prd.md:577`). D holds work whose blockers the status file scopes to metered runs and public release, not to a local build (`docs/wiring-status.md:147`). Three things B's executor needs: `make-macos-dmg.sh` signs a staged copy, not the input binary (`scripts/make-macos-dmg.sh:29,52`), so a bare `gty` left in `dist/` fails `scripts/release-check.sh:97-99`; the SBOM needs `syft`, which CI installs with brew (`.github/workflows/release.yml:30-31`); and HEAD is `22c148e`, one status commit past `48dc0b1`, with an uncommitted `.gitignore` edit, so the artifact should record the commit it was built from.

From my own knowledge, high confidence: a notarization submission goes to Apple only and is not public distribution. The files are silent on whether the owner counts it as outward-facing; `asc` being set up and the prior run suggest not.

### What would change my mind
If the `disclosure-desk-judging` work changes the adapter contract itself (`packages/harness/src/adapters/types.ts` or how `index.ts` and `routes.ts` register a provider), a standalone copy written now is written against the wrong interface and A is the better call. `types.ts` was not among the modified paths I saw, but I did not diff the branch.

### Risk if this is wrong
The owner gets an adapter in `contrib/` that has never run inside the harness and needs a port plus a `routes.ts` entry before it produces a number, which is a few hours of rework. The larger risk is bookkeeping: the ledger already counts `EVAL-3` as done without an adapter, and a `contrib/` copy makes that row look more finished than it is.

### Better option (only if one exists)
None. One condition on B: the adapter records the `diolog-swe-bench` commit whose `types.ts` it was written against, and the `EVAL-3` row is reworded to say the adapter is staged in Gravity and has not landed or run in the harness.
