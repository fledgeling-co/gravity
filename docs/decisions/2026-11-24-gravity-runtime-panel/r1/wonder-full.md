VERDICT: A
CONFIDENCE: high

### Ranking
A — Matches M1 acceptance that `gty -p` completes tasks with a §7.2 outcome, before the M4 TUI milestone [docs/prd.md:665](docs/prd.md:665).
D — Proves one turn end-to-end but leaves the 14-tool core and CLI-4 command breadth unassembled, so it is an increment inside A, not completion [docs/prd.md:308](docs/prd.md:308).
B — Correct eventual surface, wrong pass: the PRD sequences headless before TUI and puts TUI at M4, after M1 [docs/prd.md:658](docs/prd.md:658).
C — Directly contradicts the PRD, which defines Gravity as a binary with a headless runtime and expressly not a library [docs/prd.md:5](docs/prd.md:5).

### Why
The product is defined as "a terminal UI and a headless runtime in one Go binary" to replace `agy` interactively and headlessly, and §3 explicitly excludes shipping as a library or SDK, so a component library cannot be "100% implemented" [docs/prd.md:5](docs/prd.md:5) [docs/prd.md:41](docs/prd.md:41) [docs/prd.md:56](docs/prd.md:56). The code itself records the gap: the loop package is "pure logic" with model call and dispatch left to a runtime [internal/loop/loop.go:4](internal/loop/loop.go:4), `TurnSteps` is only a list of step names [internal/loop/turn.go:12](internal/loop/turn.go:12), `Tool` carries no implementation to dispatch to [internal/tools/tools.go:30](internal/tools/tools.go:30), the backend file builds URLs and an envelope but posts nothing [internal/model/backend.go:33](internal/model/backend.go:33), and `main.go` says the loop, backend, and subcommands "arrive in later milestones" before only launching the TUI [cmd/gty/main.go:2](cmd/gty/main.go:2) [cmd/gty/main.go:48](cmd/gty/main.go:48). The ledger's "done" evidence confirms this reading rather than refuting it: LOOP-2 rests on `TurnSteps` plus partitioning, CLI-4 on a command registry lookup, and MODEL-1 on backend kinds and endpoints — components, not a run [docs/goals/requirements.tsv:107](docs/goals/requirements.tsv:107) [docs/goals/requirements.tsv:34](docs/goals/requirements.tsv:34) [docs/goals/requirements.tsv:115](docs/goals/requirements.tsv:115). Fake-based verification is the PRD's own route — ENG-3 requires integration tests against a recorded-response fake model and forbids live API calls in tests [docs/prd.md:639](docs/prd.md:639) — and the codebase already follows it with a built fake LSP server [internal/edit/lsp_test.go:13](internal/edit/lsp_test.go:13), so unavailable live access blocks only the final live run, not the runtime. From my own knowledge (high confidence), an injectable HTTP/SSE transport with a scripted fake is a standard, fully testable seam, so nothing in A needs a production-code stub — the real transport ships and the fake lives in tests.

### What would change my mind
The owner amending the PRD to remove the M1 `gty -p` acceptance [docs/prd.md:665](docs/prd.md:665) and the not-a-library non-goal [docs/prd.md:56](docs/prd.md:56), or evidence that an assembled runtime already exists outside the files read — the files are silent on any such external runtime.

### Risk if this is wrong
A is the largest unverified-against-live-Gemini surface, and the PRD flags the exact Cloud Code envelope shape as an open question settled only by a captured request in M1 [docs/prd.md:682](docs/prd.md:682), so a wrong envelope assumption could mean rework across the transport when live access arrives. Deferring the live-loop TUI also delays discovering interactive-only problems until after the headless core hardens.

### Better option (only if one exists)
none
