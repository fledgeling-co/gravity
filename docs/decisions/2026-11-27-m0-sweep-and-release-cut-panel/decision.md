# Decision: M0 benchmark sweep scope and local 0.1.0-rc1 completion cut

**Question:** With Gravity's codebase, live dual-backend verification, merged `diolog-swe-bench` adapter, Harbor 0.27.0 ACP manifest, and local pre-release DMG pipeline all verified — while a full M0/1.0 benchmark sweep costs real metered API dollars and hours, Docker is currently stopped, and `diolog-swe-bench` has unrelated uncommitted edits — what should Gravity execute right now to close this completion pass?

## Context

Gravity (`gty`, `/Users/lukerhodes/Dev/gravity`, branch `main`, local-only) has all 211/211 PRD requirements built and tested, all 7/7 §19 performance budgets empirically verified (`PERF-1` 7.21 ms / 13.94 MiB peak RSS; `PERF-2` 27.0 ms; `PERF-3` 17.3 MiB / 1 proc; `PERF-4` 11.53 MiB heap; `PERF-5` 0.00 MiB / 0 procs; `PERF-6` 0.67 ms p95; `PERF-7` 10 MiB stripped binary), and 40/40 PTY TUI scenarios passing.

Both backends are live-verified on 27 Nov 2026:
- Subscription (`MODEL-9` drive-agy on `agy` 1.5.18): headless, interactive PTY TUI, approvals, `/rewind`, `/resume`, `gty acp`, `gty --attempts=2`, and a live `diolog-swe-bench` `gravityAdapter.run(...)` smoke check (`ok: true`, `providerStatus: "done"`, `steps: 1`, `model: "gemini-4-argon"`).
- Direct API key (macOS keychain `dev.gravity.cli`, billing active): full coding task + `go test ./...` inside macOS Seatbelt (`gemini-4-hydrogen`, `outcome: "done"`, `10,161` cached tokens), `gty analyze`, `gty image`, `gty tts` + `gty transcribe` round-trip, `gty files list`, and `gty research` live Interactions API creation + plural `errors` decoding.

Today's remaining fixes (re-entrant `sync.Once` deadlock in `cmd/gty/secrets.go`, plural `errors` in `internal/gemapi/runner.go`, transient 503 retry + `gemini-4-hydrogen` default in `internal/gemapi/client.go`, media flag forwarding in `cmd/gty/dispatch.go`, `--permission`/`--backend`/`--model` propagation to `gty eval` and `gty acp`, sandbox `GOCACHE`, and `eval/harbor/gravity-acp.json` validated against `harbor 0.27.0`) are in the working tree awaiting final test/gate verification and DMG rebuild.

The `gravity` adapter is merged into `/Volumes/LLMs/Dev/diolog-swe-bench` (`packages/harness/src/adapters/gravity.ts`, `gravity.test.ts`, `index.ts`, `types.ts`, `metrics/leaderboard.ts`) with `tsgo --noEmit` clean and 6/6 unit tests passing; that repo is on dirty branch `disclosure-desk-judging` with ~20 unrelated uncommitted files from the owner. Docker Desktop is currently stopped. Live Google direct API shows transient 503 high-demand spikes on `gemini-4-argon`, while `gemini-4-hydrogen` (direct API) and `MODEL-9` subscription (`agy` 1.5.18) are responsive. PRD §22 notes Gemini 4 API pricing doubles on 1 December 2026 (4 days away).

## Constraints

- Owner, in conversation: *"continue and keep going until everything is complete. use /decision-panel for any open questions"*
- Owner, in conversation: *"ok do what you need, i provided the api key for gravity previously, merge what you need. trademark is not a concern for now. Use /decision-panel for any remaining open questions"*
- `docs/prd.md:592-601,664`: M0/1.0 release gates require ≥ 80 shared tasks on `diolog-swe-bench` with Gemini 4 Argon across thinking levels (pass^3, paired 95% CI vs mini-swe-agent and `agy`) and held-out split discipline (`EVAL-8`).
- `docs/prd.md:653`: Gemini 4 API pricing doubles on 1 December 2026.
- Decision-panel skill rule: *"actions that are destructive, irreversible, outward-facing or cost money still wait for their confirmation."*
- Git / workspace hygiene: Local commits only on `/Users/lukerhodes/Dev/gravity` `main` (never push); never commit or revert unrelated dirty files in `/Volumes/LLMs/Dev/diolog-swe-bench`.

## Options

- **A. Finalize clean local `0.1.0-rc1` now and hand off ready-to-launch M0/Harbor commands:** Run all Gravity gates (`go test ./...`, `perf-check.sh`, 40/40 PTY TUI shots, `prd-gate.sh`, `docs-check.sh`), rebuild and re-notarize `dist/gravity-0.1.0-rc1-darwin-arm64.dmg` + SBOM + checksums (`release-check.sh`) with today's fixes, delete the temporary adapter clone while keeping the merged `gravity` adapter cleanly verified in `/Volumes/LLMs/Dev/diolog-swe-bench` (without touching unrelated dirty files), commit locally on Gravity `main`, sync status dashboards, and document exact M0/Harbor launch commands for the owner to trigger intentionally (given metered spend, hours of runtime, and Docker startup).
- **B. Run a bounded 3-task live `diolog-swe-bench` pilot into a scratch DB right now, then finalize `0.1.0-rc1`:** Before closing, run 3 real corpus tasks through `diolog-swe-bench`'s `gravity` adapter into an isolated scratch SQLite store (preserving the production benchmark DB and unrelated dirty files) to prove full task-workspace-to-verifier grading end-to-end, record pilot results in `docs/wiring-status.md`, and then execute all steps of A (gates, re-notarized DMG, local commit, status sync).
- **C. Start Docker and launch the full M0 80-task pass^3 `diolog-swe-bench` + Harbor Terminal-Bench 2.1 sweeps right now:** Start Docker Desktop and immediately launch multi-hour, metered-cost M0 and Harbor sweeps before closing this completion pass.

## Files to read

- `/Users/lukerhodes/Dev/gravity/docs/prd.md` (lines 575-680)
- `/Users/lukerhodes/Dev/gravity/docs/wiring-status.md`
- `/Users/lukerhodes/Dev/gravity/docs/decisions/2026-11-27-release-dmg-and-m0-path-panel/decision.json`
- `/Users/lukerhodes/Dev/gravity/eval/harbor/gravity-acp.json`
- `/Volumes/LLMs/Dev/diolog-swe-bench/packages/harness/src/adapters/gravity.ts`
