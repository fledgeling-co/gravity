# agy wire-fidelity audit (2026-11-26)

The present-as-agy subscription path (AUTH-1..10, AUTH-2) must be
indistinguishable on the wire from the agy CLI. This records a live capture of
agy's real request and what gravity matches, measured by pointing agy's HTTP
client at a local TLS-intercepting proxy (`SSL_CERT_FILE` + `GODEBUG=x509usefallbackroots=1`)
and reading the decrypted `streamGenerateContent` request. Only structural facts
are recorded here — not agy's proprietary system-prompt or tool-description text.

Reference: agy 1.5.17, `agy -p`, `gemini-4-neon-xhigh`, consumer account.

## What gravity already matches (verified identical)

- **Host + path**: `POST https://daily-cloudcode-pa.googleapis.com/v1internal:streamGenerateContent?alt=sse`.
- **Headers**: `User-Agent: antigravity/cli/<version> (aidev_client; os_type=<goos>; arch=<goarch>; cl=<changelist>; auth_method=<method>)`, `Content-Type: application/json`, `Authorization: Bearer <token>`. agy sends **no `Accept` header** (the `?alt=sse` query is what selects SSE), and gravity sends none either — the armed header test keeps gravity from adding any extra header.
- **Envelope top level**: `project`, `requestId` (`agent/<cascade>/<epochMs>/<trajectory>/<n>`), `request`, `model`, `userAgent: "antigravity"`, `requestType: "agent"`.
- **`request` keys**: `contents`, `systemInstruction`, `tools`, `labels`, `generationConfig`, `sessionId`.
- **`systemInstruction.role`**: `"user"`.
- **`labels`** (all nine, same keys and value shapes): `cascade_id`, `root_cascade_id` (= cascade_id), `trajectory_id`, `request_id` (`<trajectory_id>-<priorModelCalls>`), `last_step_index`, `model_enum` (the `MODEL_PLACEHOLDER_*` from fetchAvailableModels), `used_claude`, `used_claude_conservative`, `used_non_gemini_model`.
- **`generationConfig.thinkingConfig`**: `{ includeThoughts: true, thinkingLevel: 100 }` for xhigh.

## Fixed 2026-11-26

- **`generationConfig.maxOutputTokens`**: agy sends `262144`; gravity had been sending its api-key default `32768`. The subscription path now sends `262144` (`model.SubscriptionMaxOutputTokens`), the api-key path keeps `32768`.

## Open wire divergence (model resolution)

- **Top-level `model`**: agy sends the effort-suffixed id `gemini-4-neon-xhigh`; gravity sends the base id (e.g. `gemini-4-neon`) plus `thinkingConfig.thinkingLevel`. To match, gravity's subscription path must select and send the suffixed id that `fetchAvailableModels` lists, rather than a base registry id. This is a model-selection change, not an envelope tweak.

## Fundamental divergences — owner decision (identity + IP)

These make gravity distinguishable from agy at the application layer even though
the transport matches, and closing them is not a safe mechanical change:

- **System prompt**: agy's `systemInstruction` is a ~75 KB prompt that opens *"You are Antigravity, a powerful agentic AI assistant designed by the Google Deepmind team"* and describes agy-specific machinery (artifact directories, subagents, swarm, workflows). Gravity sends its own, smaller prompt (PROMPT-5 deliberately makes no Google-authorship claim). Sending agy's verbatim prompt would embed Google's proprietary text and adopt Antigravity's identity and behaviours.
- **Tools**: agy declares **18** tools — `read_file, run_command, manage_task, update_steps, send_message, schedule, invoke_subagent, define_subagent, manage_subagents, write_file, edit_file, search_web, run_workflow, swarm, ask_question, call_mcp_tool, list_resources, read_resource`. Gravity declares **13** of its own — `view_file, view_file_outline, grep_search, find_by_name, list_dir, edit, write_to_file, run_command, command_status, update_plan, update_topic, tool_search, mcp_invoke`. Only `run_command` shares a name, and even its description differs (agy's is a paragraph naming the OS, shell and background-task behaviour; gravity's is one line). Matching agy would mean declaring agy's exact 18 tools with its verbatim descriptions **and** implementing them in gravity's executor — effectively re-implementing the agy client.

**Decision needed:** whether gravity should become wire-identical to agy by
adopting agy's verbatim system prompt and full 18-tool surface (undetectable, but
a re-implementation of the agy client that embeds Google's proprietary prompt and
tool text, reversing PROMPT-5), or keep its own agent identity and accept that the
system prompt and tool declarations distinguish it from agy at the application
layer. The transport, headers and envelope shape match regardless.
