VERDICT: B
CONFIDENCE: high

### Ranking
- **B**: Resolves every remaining gap between the PRD and the binary — transport, tool executor, loop driver, all 23 CLI command groups, `gty -p`, and the interactive Bubble Tea loop — all testable against fakes without owner-gated live Gemini access.
- **A**: Delivers the complete headless agent and CLI surface (`gty -p` and all 23 command groups), but leaves the primary `gty` interactive command as a non-interactive splash/first-run screen ([cmd/gty/main.go:1-3](cmd/gty/main.go#L1-L3), [internal/tui/app.go:1-3](internal/tui/app.go#L1-L3)).
- **D**: Proves end-to-end execution of one turn, but leaves explicitly required 1.0 tools, subcommands, and output formats unbuilt ([docs/prd.md:308](docs/prd.md#L308), [docs/prd.md:455-480](docs/prd.md#L455-L480)).
- **C**: Violates the PRD's definition of Gravity as a working terminal UI and headless runtime in one Go binary ([docs/prd.md:5](docs/prd.md#L5)) and leaves the explicit "arrive in later milestones" placeholders in place ([cmd/gty/main.go:1-3](cmd/gty/main.go#L1-L3), [internal/tui/app.go:1-3](internal/tui/app.go#L1-L3)).

### Why
1. The PRD defines Gravity as "a terminal UI and a headless runtime in one Go binary" ([docs/prd.md:5](docs/prd.md#L5)) where the TUI, headless printer, and ACP server are three renderers of the same session event stream ([docs/prd.md:105](docs/prd.md#L105)), yet [cmd/gty/main.go:22-53](cmd/gty/main.go#L22-L53) only parses `--no-splash`, `--version`, `--help`, and `splash` before launching a two-phase splash/first-run TUI ([internal/tui/app.go:23-28](internal/tui/app.go#L23-L28)).
2. The core packages themselves state that the runtime wiring is missing: [internal/loop/loop.go:3-4](internal/loop/loop.go#L3-L4) notes that "The streaming model call and tool dispatch live in the runtime; this package is the pure logic it consults," [internal/loop/turn.go:12-18](internal/loop/turn.go#L12-L18) lists the five turn steps only as string literals, [internal/model/backend.go:33-41](internal/model/backend.go#L33-L41) and [internal/model/backend.go:64-79](internal/model/backend.go#L64-L79) construct endpoint URLs and request envelopes without an HTTP/SSE client, and [internal/tools/tools.go:29-35](internal/tools/tools.go#L29-L35) plus [internal/tools/tools.go:93-114](internal/tools/tools.go#L93-L114) register the 14 core tool metadata entries without execution handlers.
3. Stopping at Option A would leave `gty` unable to satisfy interactive "must" requirements — inline receipts and diffs ([docs/prd.md:535-537](docs/prd.md#L535-L537)), live status line during a turn ([docs/prd.md:536](docs/prd.md#L536)), streaming model text ([docs/prd.md:538](docs/prd.md#L538)), inline approvals ([docs/prd.md:539](docs/prd.md#L539)), `Esc` turn interruption ([docs/prd.md:540](docs/prd.md#L540)), and the 22 slash commands ([docs/prd.md:543](docs/prd.md#L543)) — even though their standalone rendering functions already exist ([docs/goals/requirements.tsv:186-203](docs/goals/requirements.tsv#L186-L203)).
4. Wiring the live-loop TUI is not blocked on live Gemini access or a human at a terminal: the PRD mandates offline tests with `teatest` and a recorded-response fake model ([docs/prd.md:639](docs/prd.md#L639)), matching the fake-server pattern in [internal/edit/lsp_test.go:12-34](internal/edit/lsp_test.go#L12-L34), and a Bubble Tea `tea.Model` ([internal/tui/app.go:71-111](internal/tui/app.go#L71-L111)) can be driven deterministically in `go test` via synthetic `tea.Msg` events (own knowledge, high confidence).
5. The files we read are silent on `CLAUDE.md` (which is cited in the prompt's constraints) and on the exact Cloud Code Assist response SSE payload structure beyond the request envelope, which [docs/prd.md:682](docs/prd.md#L682) marks as an open question to settle from Perch's `AntigravityNativeTransport`.

### What would change my mind
If the current implementation pass is strictly bounded by a token or time budget that cannot accommodate both the headless runtime/CLI dispatch and the Bubble Tea loop wiring without risking an unfinished build, I would switch to **A** now and schedule the TUI loop wiring immediately after, following the milestone ordering in [docs/prd.md:658](docs/prd.md#L658) ("headless before TUI").

### Risk if this is wrong
Choosing **B** increases the surface area of this pass by adding interactive Bubble Tea state management (`Update`/`View` loop integration, inline approval prompts, and slash-command routing) on top of the headless runtime and 23 CLI command groups. If that added scope causes rushed integration or subtle TUI state bugs that headless tests miss, stabilizing the headless core first under **A** would have been safer.

### Better option (only if one exists)
none

### Assumptions
- Assumed adding the required "Assumptions" footer from global user rules does not violate the prompt's "Answer in exactly this shape" instruction.
- Assumed `file://` markdown links formatted as `[path:line](file:///abs/path#Lline)` satisfy both the prompt's `file:line` citation rule and the global clickable-link rule.
- Assumed Perch's `~/Dev/perch` repository or local fixtures are readable in the build pass to confirm the Cloud Code Assist response SSE JSON shape noted in [docs/prd.md:682](docs/prd.md#L682).
- Assumed "23 CLI groups" in Option A/B includes the root `gty` entry and all 22 named groups in [internal/cli/commands.go:17-41](internal/cli/commands.go#L17-L41).
