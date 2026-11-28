# Decision: Final v1 gap closure scope and architectural calls

## Question
To close all remaining code, protocol, durability, CLI/TUI, and documentation gaps in Gravity (`9a6760e`) before declaring local `0.1.0-rc1` complete, which final remediation package should be implemented now?

## Options
- **A. Targeted high-signal closure (all confirmed runtime/CLI/ACP/session/proxy/HTTP-MCP/doc bugs + fail-closed `StatePartial` + `HiddenByteCount` provenance wiring; keep `OWN-7` Vertex AI & `MM-1` multimodal deferred)**: Fix space-separated CLI flags and usage validation (`cmd/gty/main.go`), TUI `mcpEnv`/`tuiSession`/`pending` leaks (`cmd/gty/main.go`, `cmd/gty/tuirunner.go`), stateful multi-turn `gty acp` + `--screen-reader` + `acp.Server` cancel/EOF concurrency (`cmd/gty/more_cmds.go`, `internal/acp/server.go`), crash-durable JSONL trailing-line recovery + atomic `history.json` + symlink-safe resume (`internal/session/`), SBX-4 proxy transport reuse/graceful tunnel close (`internal/sandbox/proxy.go`), fail-closed `inProcessLandlock` refusal (`internal/runtime/executor.go`), HTTP MCP status/ID validation (`internal/mcp/client.go`), wire `untrusted.HiddenByteCount` provenance notice (`internal/runtime/loop.go`, `internal/runtime/reviewer.go`), refresh stale `docs/wiring-status.md` / `docs/open-questions.md`, and add unit tests raising `cmd/gty` and low-coverage core paths — while keeping `OWN-7` (Vertex AI), `MM-1` (inline multimodal loop), and Linux Landlock syscalls deferred post-1.0.
- **B. Option A plus implement real Linux Landlock+seccomp (`StatePartial`) and `internal/git` wiring**: Everything in Option A, plus implement real Linux Landlock/seccomp pre-exec sandboxing (`internal/sandbox/`) and replace or integrate unused `internal/git` helpers rather than failing closed on `StatePartial`.
- **C. Option A plus pull forward `OWN-7` (Vertex AI) and/or `MM-1` (inline multimodal attachments) into 1.0**: Everything in Option A, plus implement Vertex AI auth/transport (`OWN-7`) and inline multimodal attachments (`MM-1`) now instead of deferring them post-1.0.
- **D. Minimal bug-fix only (CLI flags + ACP/session durability only; defer leaks, `StatePartial`, `HiddenByteCount`, HTTP MCP, and coverage expansion)**: Fix only the user-visible CLI flag parsing, stateful ACP/`--screen-reader`, and session crash-durability bugs; leave TUI resource leaks, `StatePartial` handling, `HiddenByteCount`, HTTP MCP status checks, proxy transport leak, and low `cmd/gty` coverage for post-1.0.

## Constraints
- "use /decision-panel final decisions where needed then resolve all open issues/gaps" — the owner, in conversation.
- "i dont need a benchmark/evals for the harness yet" & "trademark is not a concern for now" — the owner, in conversation.
- Production code only (no mocks/stubs/fallbacks in non-test code); preserve all 7 `PERF-1..7` budgets (`<=15 ms` / `<=15 MiB` `--version`, `<=60 MiB` binary) — `/Users/lukerhodes/Dev/gravity/scripts/perf-check.sh`.
- Local commits only on `main`; never push; never rewrite git history without owner confirmation — Panel #5 (`/Users/lukerhodes/Dev/gravity/docs/decisions/2026-11-27-agyident-embedded-prompt-and-pii.html`).
- Running on macOS arm64 (no live Linux host or GCP Vertex project configured locally to live-verify Linux Landlock syscalls or Vertex AI).

## Files to read
- `/Users/lukerhodes/Dev/gravity/cmd/gty/main.go`
- `/Users/lukerhodes/Dev/gravity/cmd/gty/tuirunner.go`
- `/Users/lukerhodes/Dev/gravity/cmd/gty/more_cmds.go`
- `/Users/lukerhodes/Dev/gravity/internal/acp/server.go`
- `/Users/lukerhodes/Dev/gravity/internal/session/session.go`
- `/Users/lukerhodes/Dev/gravity/internal/session/resume.go`
- `/Users/lukerhodes/Dev/gravity/internal/sandbox/proxy.go`
- `/Users/lukerhodes/Dev/gravity/internal/sandbox/exec.go`
- `/Users/lukerhodes/Dev/gravity/internal/runtime/executor.go`
- `/Users/lukerhodes/Dev/gravity/internal/mcp/client.go`
- `/Users/lukerhodes/Dev/gravity/internal/untrusted/injection.go`
- `/Users/lukerhodes/Dev/gravity/docs/wiring-status.md`
- `/Users/lukerhodes/Dev/gravity/docs/open-questions.md`
