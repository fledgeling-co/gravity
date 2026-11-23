VERDICT: N
CONFIDENCE: medium

### Ranking
- N — A's headless core first, then the live-loop TUI as a second gated pass in the same run; "100%" is claimed only after both.
- A — right first build and right verification method, but it mislabels the live-loop TUI as owner-gated when a fake model can drive it.
- B — same end state as N, but building both in one pass puts the hardest-to-verify surface on top of an unproven loop.
- D — proves a turn runs, yet leaves `gty -p` output formats, 9 of 14 core tools and 23 command groups as registry entries, so the ledger stays wrong.
- C — contradicts the PRD's own definition of the product and of M1.

### Why
The PRD defines Gravity as "a terminal UI and a headless runtime in one Go binary" (docs/prd.md:5), and M1's exit is "`gty -p` completes the M0 development set" with every run ending in a §7.2 outcome (docs/prd.md:665), so a component library is not the specified thing. The code says the same: the loop package states "the streaming model call and tool dispatch live in the runtime" (internal/loop/loop.go:3-4), `main.go` says the loop, backend and subcommands "arrive in later milestones" and only launches the TUI or splash (cmd/gty/main.go:1-3, 43-52), `backend.go` builds URLs and an envelope but sends nothing (internal/model/backend.go:33-79), and the tool registry holds names and gating with no implementations (internal/tools/tools.go:30-35, 93-115). The ledger marks rows done on evidence that is a constant or a registry: LOOP-2 on `TurnSteps`, CLI-4 on a command registry, TUI-9 on a renderer whose own file says the loop arrives in M1 (docs/goals/requirements.tsv:34, 107, 203; internal/tui/app.go:3). Headless goes first because the PRD says "headless before TUI" and makes the TUI, headless printer and ACP server three renderers of one event stream (docs/prd.md:658, 105). The TUI musts that need a live loop — streaming text, receipts, status line, inline approvals (docs/prd.md:536-539) — are testable against a fake model the same way `lsp_test.go` builds and drives a fake server binary (internal/edit/lsp_test.go:13-20), so deferring them as "owner-gated" would repeat the 211/211 error one layer up.

Two limits on this: `~/Dev/gravity/CLAUDE.md` does not exist on disk, so I could not read the production-code-only rule and took it from the brief. Bubble Tea ships a `teatest` package for scripted program tests (my own knowledge, medium confidence); I did not check whether it is in `go.mod`.

### What would change my mind
Evidence that the live-loop TUI cannot be exercised deterministically against a scripted model, leaving only the M4 "manual test script" (docs/prd.md:668) as proof, would move me to A. A statement from the owner that "implemented" means requirement-level components, not a runnable agent, would move me to C.

### Risk if this is wrong
If N is too broad, the owner pays for a TUI wiring pass whose interaction defects only a human at a terminal finds, and some of it is redone after the first live run. If the right answer was A, the cost is that extra pass and a later "100%"; nothing is lost, because N's first stage is A.

### Better option (only if one exists)
N: build A's headless core against fakes (real HTTP+SSE transport behind the backend interface, executor for all 14 core tools, loop driver, `gty -p` with the three output formats and CLI-5 exit codes, dispatch for the 23 groups), gate it on an end-to-end fake-model run that edits a temp workspace and exits with the right code, then wire the Bubble Tea app to the same event stream and test it with a scripted model. Re-grade every ledger row whose evidence is a constant, registry or renderer to "component only" until an end-to-end test cites it, and record the live Gemini run and the M4 manual script as the two owner-gated items.
