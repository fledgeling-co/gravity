# Protocols

The machine-readable surfaces are versioned together (SESS-6, CLI-6).

## json (`--output-format=json`)
One JSON object printed to stdout at exit by `gty -p … --output-format=json`
(identical shape on both direct Gemini API and `MODEL-9` driven-`agy` runs):

| field | type | meaning |
|---|---|---|
| `outcome` | string | one of §CLI-5's outcomes (`done`, `done_unverified`, `needs_approval`, `budget_exhausted`, `stalled`, `error`) |
| `exit_code` | int | CLI-5 exit code (`0`, `1`, `2`, `3`, `5`, `6`, `7`) |
| `model` | string | model id used for the run (omitted if unset) |
| `text` | string | final assistant reply text (omitted if empty) |
| `reason` | string | non-done explanation or error text (omitted if empty) |
| `turns` | int | number of model turns executed |
| `cost_usd` | number | USD cost computed from Gravity's price registry (omitted if unpriced or zero usage) |
| `usage` | object | `{input, output, cached, thought?}` token counts |

## stream-json (CLI-6)
One JSON object per line (newline-delimited), produced by
`gty -p … --output-format=stream-json`. Every object carries `schema` (currently
`1`, bumped on any breaking change), `type`, and the 1-based `turn`; event-
specific fields sit under `data`. Implementation: `internal/protocol`.

| `type` | `data` fields |
|---|---|
| `turn_start` | — (one per model call; `turn` counts from 1) |
| `model_delta` | `text` — a streamed fragment of the model's reply |
| `tool_call` | `name`, `args` (object) — every call the model makes, before the permission gate decides it |
| `tool_result` | `name`, `ok` (bool), `bytes` (int), `artifact` (path, present only when output overflowed TOOL-4) |
| `plan_update` | `items`: each `{id, text, status}`, after `update_plan` succeeds |
| `topic_update` | `title`, and `summary` when given, after `update_topic` succeeds |
| `usage` | `input`, `cached`, `output`, `thought` (token counts), `dollars` (0 when the model's price is unknown) — one per model call |
| `outcome` | `outcome` (one of §CLI-5's names), `exit_code`, and `reason` when the outcome carries one |

The type set is closed: a consumer may treat an unknown `type` as a non-fatal
forward-compatible event, but Gravity emits only the eight above. Errors follow
AIP-193 (`docs/errors.md`) and are reported as the run's `outcome`, not as a
stream event.

## ACP (EXT-6)
JSON-RPC 2.0, one object per line, over stdio. Methods: `initialize`,
`authenticate`, `session/new`, `session/load`, `session/prompt`, `session/cancel`
(`internal/acp`). An unhandled method returns `-32601` rather than a silent drop.

## Hooks (EXT-9)
Each hook is an executable run with a JSON object on stdin and a 10s timeout. The
object carries the event name, session id, turn index and the event payload
(`internal/ext`). Exit 0 allows (stdout adds context); a non-zero exit blocks and
returns stdout to the model as the reason. Hook stdout is wrapped untrusted.
