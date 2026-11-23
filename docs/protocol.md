# Protocols

The machine-readable surfaces are versioned together (SESS-6, CLI-6).

## stream-json (CLI-6)
One JSON object per event: turn start, model delta, tool call, tool result, plan
update, topic update, usage, outcome. Errors follow AIP-193 (`docs/errors.md`).

## ACP (EXT-6)
JSON-RPC 2.0, one object per line, over stdio. Methods: `initialize`,
`authenticate`, `session/new`, `session/load`, `session/prompt`, `session/cancel`
(`internal/acp`). An unhandled method returns `-32601` rather than a silent drop.

## Hooks (EXT-9)
Each hook is an executable run with a JSON object on stdin and a 10s timeout. The
object carries the event name, session id, turn index and the event payload
(`internal/ext`). Exit 0 allows (stdout adds context); a non-zero exit blocks and
returns stdout to the model as the reason. Hook stdout is wrapped untrusted.
