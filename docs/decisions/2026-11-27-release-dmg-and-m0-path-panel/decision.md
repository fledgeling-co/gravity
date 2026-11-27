# Decision: Local release DMG (`SEC-5`/`ENG-5`) and M0 baseline path (`EVAL-3`)

**Question:** Now that Gravity is live-verified end-to-end on `agy` 1.5.18 (`MODEL-9`) across headless, ACP, eval, and interactive PTY TUI — with Developer ID signing + `asc` notarization ready locally, while the stored Gemini API key lacks billing and `/Volumes/LLMs/Dev/diolog-swe-bench` is on an active dirty branch (`disclosure-desk-judging`) — how should Gravity close the remaining local release packaging and M0 baseline work right now?

## Context
In `docs/status/2026-11-24-whats-left/questions.json`, cutting a signed `.dmg` was deferred only because Gravity had never finished a real coding task. Since then (`3efe616`..`48dc0b1`), Gravity is live-verified on `agy` 1.5.18 (`MODEL-9`) across `gty -p` (`text`, `json`, `stream-json`), `--review`, `--screen-reader`, `gty acp`, `gty eval`, and interactive PTY TUI (live Unix-socket approvals, live edit + `ctrl+o` + `/rewind` restoring disk state, zero orphans). Locally, `Developer ID Application: Luke Rhodes (H4HGFL52W7)` and `asc` profile `luke-rhodes` are installed and healthy (`asc auth doctor` OK), `syft` is not installed (`brew` is), and the stored Gemini API key has no billing enabled (blocking metered Deep Research/media/API-key evals). `/Volumes/LLMs/Dev/diolog-swe-bench` is a separate repo currently on dirty branch `disclosure-desk-judging` with 20+ modified files.

## Constraints
- Never push publicly or spend metered money without owner confirmation (decision-panel policy; owner, in conversation).
- `SEC-5` requires `spctl --assess` + `xcrun stapler validate` on a signed/notarized `.dmg`, plus `checksums.txt` and `*.sbom.spdx.json` for `scripts/release-check.sh` (`/Users/lukerhodes/Dev/gravity/scripts/release-check.sh:34-78`, `/Users/lukerhodes/Dev/gravity/scripts/make-macos-dmg.sh:51-73`).
- `EVAL-3` names a `gravity` provider adapter in `diolog-swe-bench` `packages/harness/src/adapters/` (`/Users/lukerhodes/Dev/gravity/docs/prd.md:573`), but `/Volumes/LLMs/Dev/diolog-swe-bench` is a separate repo currently dirty on branch `disclosure-desk-judging`.
- PRD §18.4 gates public 1.0 on held-out paired `diolog-swe-bench` runs (≥80 tasks, pass^3) (`/Users/lukerhodes/Dev/gravity/docs/prd.md:592-601`).
- The owner said: "continue and keep going until everything is complete. use /decision-panel for any open questions" (owner, in conversation).

## Options
- **A. Cut and Gatekeeper-verify a local signed/notarized/stapled pre-release `.dmg` (`dist/` with `checksums.txt` + SPDX SBOM passing `scripts/release-check.sh`) now, do NOT touch dirty `diolog-swe-bench`, and keep public 1.0 + metered M0 baselines gated on owner billing:** Exercises `ENG-5`/`SEC-5` locally against the live-verified `48dc0b1` binary with zero public push, zero metered spend, and zero cross-repo risk to dirty `diolog-swe-bench`.
- **B. Cut the local signed/notarized `.dmg` AND write a standalone `gravity` `diolog-swe-bench` adapter + test artifact inside Gravity (e.g. `docs/adapters/diolog-swe-bench/` or `contrib/diolog-swe-bench/`) ready to drop into `diolog-swe-bench` once its branch is clean:** Closes `SEC-5` locally AND delivers the `EVAL-3` adapter code without touching dirty `diolog-swe-bench`.
- **C. Cut the local signed/notarized `.dmg` AND edit `/Volumes/LLMs/Dev/diolog-swe-bench` directly to add `gravity.ts` and run a subscription-backed `MODEL-9` pilot baseline right now:** Touches another dirty repo (`disclosure-desk-judging`) directly to run `MODEL-9` pilot tasks.
- **D. Hold both the local DMG and the `diolog-swe-bench` adapter until the owner enables Gemini API billing, installs Harbor, and confirms the public name:** Produces no signed artifact or adapter code now.

## Files to read
- `/Users/lukerhodes/Dev/gravity/scripts/make-macos-dmg.sh`
- `/Users/lukerhodes/Dev/gravity/scripts/release-check.sh`
- `/Users/lukerhodes/Dev/gravity/docs/wiring-status.md`
- `/Users/lukerhodes/Dev/gravity/docs/prd.md` (§18 Evaluation lines 565-602, §20 SEC-5 line 626, §23 Milestones lines 660-670)
- `/Users/lukerhodes/Dev/gravity/docs/status/2026-11-24-whats-left/questions.json`
