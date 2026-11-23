# Wiring status — end-to-end vs component-only

This file is the honest map of what is reachable in the running `gty` binary and
driven by the agent loop, versus what is built and unit-tested as a component but
not yet wired. It exists because the requirement ledger (`docs/goals/
requirements.tsv`) records a requirement as done when its *component* is built and
tested, which is not the same as the capability being reachable by a user or
callable by the model. `TestEveryCommandReachable` (cmd/gty) gates the command
side; this document covers the in-loop tool surface the gate cannot see.

Last reviewed: 2026-11-24.

## End-to-end (reachable in the binary / driven by the loop, verified)

- Headless `gty -p` — model transport (live Gemini), the 11 core tools, edit,
  shell (sandboxed), the loop (next-speaker, budgets, loop-detect, completion
  gate), permission gating, output formats, CLI-5 exit codes.
- Live-loop TUI — typing, streaming transcript, tool receipts, Esc/ctrl+c.
- Subcommands: `info`, `doctor`, `tools`, `config`, `policy`, `auth`
  (status/list/switch/login --import-agy), `usage [--explain]`, `sessions`
  (list/describe/fork/search/resume), `models list`, `mcp list`, `migrate agy`,
  `acp` (stdio ACP server), `eval list|report`.
- Account persistence, usage failover in the loop (AUTH-13), EXT-9 lifecycle
  hooks (pre_tool can block a call).

## Component-only — built and unit-tested, NOT yet reachable/driven

These are genuine gaps, not owner-gated by credentials:

| Requirement | Component | What is missing |
|---|---|---|
| TOOL-3 | `google_search` / `url_context` are in the tool registry | They are NOT sent in the model request, so the model cannot web-search. The PRD says Gemini 3/4 allow combining built-in tools with function declarations; wiring them into the request body is pending a live combine check on a Gemini 3/4 model. |
| EXT-1/2/3 | `internal/mcp` Manager (start/idle-stop, defer threshold) | MCP tools are not added to the loop's tool surface, so the model cannot call an MCP server's tools. Needs a configured server to exercise. |
| GAPI-1/GAPI-2 | `internal/gemapi` native + media/research clients | The media/research tools are not registered as callable agent tools or TUI slash commands inside the loop. Execution is also billing-gated (AUTH-16), but the in-loop wiring is the missing part. |

## Owner-gated (built, needs a credential/endpoint to exercise — not a wiring gap)

- Fresh OAuth browser sign-in (`gty auth login` without `--import-agy`).
- Live eval runs (`gty eval run`), Deep Research and the media tools
  (`gty research`, `gty image`, …) — need an api-key account with billing.
- Live multi-account failover end-to-end — the mechanism is wired and tested with
  fakes; it needs a second account to exercise against a real refusal.
