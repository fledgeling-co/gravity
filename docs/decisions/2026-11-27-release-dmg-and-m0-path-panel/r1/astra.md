🫥 VERDICT: N
CONFIDENCE: high

### Ranking

N — Verify the local pre-release package now and implement the adapter in an independent, clean benchmark checkout, preserving the dirty checkout while meeting EVAL-3’s required destination (`docs/prd.md:573`).

A — Best listed option: establishes packaging evidence without confusing it with the held-out evidence required for public 1.0, but leaves adapter development unnecessarily deferred (`scripts/release-check.sh:34-78`; `docs/prd.md:596-600`).

B — Useful preparatory work, but an adapter tested inside Gravity cannot close the requirement to integrate it into the benchmark repository; EVAL-3 must remain open (`docs/prd.md:573`).

D — Needlessly couples local packaging to benchmark prerequisites and public naming: the earlier packaging deferral concerned unproven live operation, now documented as verified (`docs/status/2026-11-24-whats-left/questions.json:94-116`; `docs/wiring-status.md:15-18`).

C — Adds avoidable interference with the dirty checkout described in the brief; a subscription pilot would still fall short of M0’s paired, three-level baseline matrix (`docs/prd.md:664`; engineering judgment, high confidence).

### Why

The original reason to wait was that Gravity had never completed a real task, and the current wiring record documents live MODEL-9 operation across headless, ACP, evaluation and interactive edit/rewind paths, so that particular deferral no longer justifies holding packaging (`docs/status/2026-11-24-whats-left/questions.json:96-105`; `docs/wiring-status.md:16`).
The packaging script signs, submits to Apple, staples and assesses the DMG, while the release gate additionally requires checksums and an SPDX SBOM; produce those from the final artifacts and verify their contents, because the script checks their existence rather than their correctness (`scripts/make-macos-dmg.sh:51-72`; `scripts/release-check.sh:34-42`).
EVAL-3 explicitly requires the adapter inside the benchmark repository, and Harbor belongs to its Terminal-Bench requirement rather than being a stated prerequisite for the `diolog-swe-bench` adapter (`docs/prd.md:573`).
Engineering judgment, high confidence: an independent checkout from a verified committed baseline permits real adapter integration and offline contract tests without modifying the dirty checkout; the five files do not establish which benchmark commit or adapter interface should be used.
Neither that adapter nor a successful local DMG closes M0, all of ENG-5, or public 1.0: those require the baseline matrix, broader release deliverables and held-out gates respectively, and enabling billing alone does not supply that evidence or authorize spending (`docs/prd.md:664`; `docs/prd.md:641`; `docs/prd.md:592-601`; `docs/prd.md:670`; spending authorization is a supplied constraint).

### What would change my mind

If the adapter depends on uncommitted benchmark changes that cannot be reproduced safely in an independent checkout, I would choose A and defer integration. Evidence that the owner explicitly wants only packaging completed now would also favor A.

### Risk if this is wrong

The owner could spend time implementing against a committed benchmark interface that the active branch subsequently changes, requiring rework. The proposed separation limits that cost to the new checkout and local artifacts.

### Better option (only if one exists)

N: Produce a local pre-release from `48dc0b1`, generate a genuine SPDX SBOM and checksums after final signing/stapling, verify their contents, and require successful macOS `scripts/release-check.sh` results; make no public push or publication.
In a separate independent local clone pinned to a verified benchmark commit, implement and register `gravity` in `packages/harness/src/adapters/`, exercise the actual harness contract with offline tests, and prepare the paired M0 configuration and development/held-out split; preserve the original dirty checkout and keep live baseline completion, metered spending and public 1.0 explicitly gated on their respective evidence and owner approvals.