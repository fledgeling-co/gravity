# Goal: implement the Gravity PRD to 100%

- **slug:** gravity-prd
- **armed:** 2026-11-23
- **project:** /Users/lukerhodes/Dev/gravity
- **bound:** 600 turns / 2026-12-14 / stuck after 4 identical failures

## Objective

Build the Gravity coding-agent harness until every requirement in `docs/prd.md`
is either implemented with evidence or explicitly blocked on the owner. "Done" is
`scripts/prd-gate.sh` green: all 211 requirement IDs marked `done` (with a
file:symbol or test as evidence) or `blocked` (with a reason) in
`docs/goals/requirements.tsv`, with the repo building, vetting and testing clean.
Production code only — no stubs, mocks or placeholders (repo `CLAUDE.md`).

## Worklist

The authoritative per-requirement list is **`docs/goals/requirements.tsv`** (211
rows, parsed from the PRD by `scripts/prd-ids.sh`). Drive it milestone by
milestone (PRD §23); mark each row `done`/`blocked` with evidence as it lands.

| ID | Milestone | Requirement groups | Status |
|---|---|---|---|
| M0 | Baselines | repo, `gty eval` store + runner + paired CI, diolog-swe-bench adapter, EVAL-1..8 | wired (live metered baselines wait on billing + Harbor) |
| M1 | Headless core | PROMPT-1..7, LOOP-1..10, MODEL-1..13, AUTH-1..18, CFG, SESS, LOG, ERR, TOOL, EDIT, SHELL, CLI | done & live-verified |
| M2 | Tool/edit/loop tuning | EDIT-5..10, TOOL-6..7, WS-1..6, PLAN-2, LOOP-8/10 | done |
| M3 | Context & safety | CTX-1..9, SBX-1..6, POL-1..6, EVAL-4 | done |
| M4 | TUI | TUI-1..19, COPY-1..4, ERR-4, PERF-1..9 | done (40/40 PTY scenarios + live PTY verified) |
| M5 | Extensions, accounts, Gemini tools | EXT-1..9, AGENT-1..5, MODEL-9..10, VER, GAPI-1..5, CLI | done & live-verified |
| M6 | Public 1.0 | ENG-4..6, SEC-1..5, §18.4 gates, name review | code & gates done (fresh DMG + name review owner-gated) |

Total: 211 requirements.

## Gates

Run by the guard at the end of every turn. Exit 0 is the only thing that counts.

| Name | Command | Passes when |
|---|---|---|
| build | `go build ./...` | compiles |
| vet | `go vet ./...` | no vet findings |
| tests | `go test ./...` | all tests pass |
| prd-complete | `scripts/prd-gate.sh` | every requirement done/blocked with evidence |

Gates run in that order (cheap/fundamental first; the finish-line gate last).

## Blocked-item policy

Mark a requirement `blocked` in `requirements.tsv` (status `blocked`, evidence =
the reason) **only** when it genuinely needs something the owner must supply:

- a live Gemini model call or a real subscription/`agy` login token — note that
  the auth *code* (binary scan, OAuth-URL construction, envelope building,
  transport) is implementable and unit-testable with fixtures, so only live
  end-to-end verification blocks, not the AUTH/MODEL code itself;
- M0 eval **baselines** that require metered or subscription runs (the eval
  harness, adapters and statistics are buildable);
- M6 name / trademark review.

Everything else must be `done` with evidence. Do not mark `blocked` to avoid
work. Accumulate questions for the owner under Open questions below; do not stop
the run to ask unless nothing can move without them.

## Resources

| Resource | Reserved | Conflicts with |
|---|---|---|
| Go toolchain (1.26) | local | — |
| network (go mod fetch of charmbracelet etc.) | yes | offline turns park dependency work |
| Gemini subscription / metered key | **not available** | every live-call + baseline item is `blocked` until supplied |

## Delivery

- **Driver:** this session (in-session build; no fleet).
- **Model / effort:** session model (Opus) / high — justified by the engineering
  depth of a full harness.
- **Concurrency cap:** subagents only for a genuinely large independent track
  (e.g. a wide survey); default is direct in-session work, 1 at a time.
- **If a build breaks:** the `build`/`vet`/`tests` gates catch it; fix before
  advancing the requirement.

## How turns end

A message with no tool call ends the turn. Do not end one with a summary that
announces the next step, an offer to carry on, a list of decisions that block
nothing, or because the turn has been long. Put status notes in the same message
as the next tool call and carry on with whatever does not need an answer. Commit
each completed requirement group locally. Stop only when nothing can move without
the owner, or the action is destructive/irreversible/outward-facing (those wait
for confirmation).

## Stop conditions

- `scripts/prd-gate.sh` is green and build/vet/tests pass (goal met).
- The turn, deadline or stuck bound is reached.
- Every remaining requirement is `blocked` on the owner (report and stop).

## Open questions

<!-- appended during the run -->
