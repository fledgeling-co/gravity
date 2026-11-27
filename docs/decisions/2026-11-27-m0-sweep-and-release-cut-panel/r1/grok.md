I'll read the decision brief and the four cited sources, then answer in the required verdict shape.

The brief points at an earlier panel decision. I'll read that and the rest of the wiring status before ranking.

VERDICT: A
CONFIDENCE: high

### Ranking
A — Close the uncommitted `0.1.0-rc1` now and hand the owner exact M0/Harbor commands; the sweep is a separate, confirmed spend and cannot be a valid baseline on this tree.
B — A 3-task grader pilot is the right later experiment, but this option spends before the release-candidate binary exists and grades the dirty bench checkout.
C — The full pass^3 matrix plus Harbor starts metered work while Docker is stopped, Argon is returning 503s, and the candidate under test is not rebuilt.

### Why
Today's Gravity fixes are still only in the working tree, waiting on gates and a DMG rebuild (`/tmp/decision-panel/m0-sweep-and-release-cut/decision.md:13`). The prior panel already cut the local DMG and adapter as the unpaid work, and marked "run paired M0/§18.4 held-out baselines, and publish a public 1.0" as `needs_confirmation: true` (`/Users/lukerhodes/Dev/gravity/docs/decisions/2026-11-27-release-dmg-and-m0-path-panel/decision.json:7`, `:21-24`). M0 acceptance is a paired table of at least 80 shared tasks per thinking level, pass^3, with tokens, dollars and RSS (`docs/prd.md:664`); the 1.0 accuracy gate is held-out Gemini 4 Argon only (`docs/prd.md:590`, `:596`), and dollars per accepted task must be reported (`docs/prd.md:598`). The merged adapter hardcodes `cost: { usd: null, source: 'unavailable' }` (`/Volumes/LLMs/Dev/diolog-swe-bench/packages/harness/src/adapters/gravity.ts:272`), so a live sweep cannot fill that column. EVAL-5 and EVAL-7 require fixed infrastructure and a named suite version on every published number (`docs/prd.md:575`, `:577`); this bench checkout is the dirty `disclosure-desk-judging` branch the prior panel already refused as a reproducible suite (`decision.json:54-55`; decision brief `:15`). Docker is stopped and direct-API `gemini-4-argon` is spiking 503 (`decision.md:15`). `eval/harbor/gravity-acp.json:8-15` is only a local `gty acp` manifest; `docs/wiring-status.md:67` still says Harbor is not installed, which disagrees with the brief, and these files do not show a Harbor binary check. The live evidence so far is `gravityAdapter.run(...)` returning done (`decision.md:10`), and the adapter comment says the harness grades the workspace separately (`gravity.ts:102-104`). These files are silent on whether a 3-task verifier needs Docker. Price doubling on 1 December 2026 is certain, with the written mitigation to run M0 before 30 November now that credentials exist (`docs/prd.md:653`), so the handoff has to be concrete commands the owner can launch inside that window: clean pinned bench tree, development-split ids only, scratch SQLite, abort on Argon 503, no held-out tasks (`docs/prd.md:590`).

### What would change my mind
An explicit owner confirmation to spend, after the release-candidate binary is rebuilt, with Argon 503s cleared, Docker running, and a clean pinned bench tree, would flip this to a development-split 3-task scratch-DB pilot and then the M0 matrix before 30 November.

### Risk if this is wrong
If the owner does not launch before 30 November, the same matrix costs double after 1 December 2026 (`docs/prd.md:653`), and the first paid sweep is also the first corpus-to-verifier grading run, so a harness bug shows up inside the expensive window.

### Better option
none
