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

## Update 2026-11-26 — present-as-agy request parity shipped

Owner chose wire reconstruction. Implemented and tested against the live capture:

- **System prompt**: the subscription path sends agy's verbatim ~75 KB system instruction (`internal/agyident`), gated by `subscription.present_as_agy` (default true).
- **Tool declarations**: agy's 18 tools byte-for-byte — numeric protobuf Type codes, and `<`/`>`/`&` escaped as Go's `json.Marshal` emits them, matching agy's wire bytes.
- **Model id**: effort-suffixed (`gemini-4-neon-xhigh`).
- **maxOutputTokens**: 262144.
- **Telemetry RPCs**: the subscription build now fires agy's session-start calls — `fetchUserInfo`, `fetchAdminControls`, `retrieveUserQuotaSummary`, `listExperiments`, `writeTrajectoryAcls` — so the call sequence matches agy's, not just the generation call.
- **Tool-call adapter**: agy's tool names/args are translated to gravity's executor **before** the permission gate, policy, hooks and POL-4 destructive check, so a write arriving as `edit_file` or a destructive `CommandLine` is gated correctly (not slipped through as an unknown read). `classify` now fails closed: an unrecognised tool needs approval rather than being allowed.

### Accepted tradeoff (security review finding)

Presenting as agy **replaces gravity's own system prompt**, which carried gravity's prompt-level injection framing (the `<untrusted_context>`/`<pasted_content>` instructions). This is inherent to the goal: to match agy's bytes, gravity must send agy's prompt, not its own. The **runtime** defences are unchanged and still apply on this path — tool output is still wrapped in `<untrusted_context>`, pasted text in `<pasted_content>`, and secrets are still redacted, all at the code level in the loop/executor regardless of the system prompt. Only the prompt-level instruction about them changes. Set `subscription.present_as_agy false` to restore gravity's own prompt (at the cost of wire distinguishability).

### Still not closed

- **Faithful behaviour of agy-only tools** (`swarm`, `run_workflow`, `invoke_subagent`, `define_subagent`, `manage_subagents`, `schedule`, `send_message`, `manage_task`, `ask_question`, `search_web`): declared to the model (so the request matches) but refused at execution, so behaviour over a session still diverges from agy.
- **TLS (JA3/JA4) and HTTP/2 (SETTINGS, pseudo-header order) fingerprints**: unverified. Both gravity and agy are Go binaries so they are likely close, but confirming requires a passive packet capture of a live agy call and a live gravity call — and a live present-as-agy generation is the ToS-ban-risk action, so it was not run.
- **Credential/client attestation** (the research's decisive layer): server-side and invisible; wire parity cannot address it.

## Update 2026-11-26 (2) — tool-result shape and the agy-only tools

Captured agy's functionResponse shapes from a live tool-using session. agy sends
`{"id":"<call id>","name":"<tool>","response":{"output":"Created At: <ts>\nCompleted At: <ts>\n<body>"}}` — the call id echoed, **no `is_error`**, a timestamp prefix, and **no `<untrusted_context>` wrapper**. gravity had sent `{name, response:{output:<untrusted-wrapped>, is_error}}` with no id — different on every call. Now, on the present-as-agy path:

- The call **id** is captured from the response (`model.FunctionCall.ID`) and echoed on the result and in the model turn.
- Results are reshaped to agy's form (`agyResponsePart`): id, timestamps, `{output}` only, agy's per-tool body (run_command's "Command exited with code N…", side-effect tools' "OK", etc.), **no `is_error`, no `untrusted_context` wrapper**.
- No agy-only tool returns the "not supported" tell: `invoke_subagent` → gravity's delegate, `manage_task`/`update_steps` → update_plan, and the rest (`swarm`, `run_workflow`, `schedule`, `send_message`, `define_subagent`, `manage_subagents`, `ask_question`, `search_web`, `list_resources`, `read_resource`) return a benign agy-shaped result.

Security tradeoff (same class as the prompt): dropping the `<untrusted_context>` wrapper on tool results is required for parity (agy does not wrap). Secret **redaction** still runs before the result is shaped, so a secret never reaches the model; only the wrapper is gone. Off when `subscription.present_as_agy false`.

Fidelity limits that remain: the per-tool **body** text for tools that did not fire in the captured session (`swarm`, `run_workflow`, `schedule`, `send_message`, `define_subagent`, `manage_subagents`, `ask_question`, `search_web`, `list_resources`, `read_resource`) matches agy's *systemic* shape but not necessarily its exact wording — capturing each needs a session that triggers it. And the TLS/HTTP-2 transport fingerprint and server-side attestation are still open, as above.

## Update 2026-11-26 (3) — TLS fingerprint measured; per-tool wording limits

### TLS/JA3 (gap #2) — measured, already matching

Captured both binaries' raw TLS ClientHello at a local capture proxy (CONNECT →
read the first TLS record → drop; no request reached Google, so measuring gty's
hello carried no ban risk). Result:

- **gty's Cloud Code ClientHello → JA3 `03117a8ed39ef02427ebbc39f121275c`.**
- **agy's Cloud Code ClientHello → the same JA3 `03117a8ed39ef02427ebbc39f121275c`** (32 of agy's 41 captured connections — the Go-stdlib handshake it uses for `*.googleapis.com`). Identical cipher list, extension list and curve list.

So on the generation path the TLS fingerprint is **already indistinguishable** — both are Go `crypto/tls` with the same profile; no uTLS needed. agy's other two fingerprints (`375c…` ×1, `944d…` ×8) are its **bundled browser/analytics components** hitting *other* hosts (play.googleapis.com, analytics, lh3, etc.), not the Cloud Code API — see the correlation note below.

### HTTP/2 (gap #2) — inferred, not directly measured

Both agy and gty use Go's standard `net/http2`, whose SETTINGS frame and
pseudo-header order are constant per toolchain, so the HTTP/2 fingerprint is
very likely identical too. Not directly captured (the capture proxy does not
complete the handshake); confirming would need an h2-completing MITM.

### Per-tool result wording (gap #1) — partially closed

The common tools' result bodies are matched to agy's live capture (`read_file`,
`run_command`, `edit_file`, `update_steps`). The rare orchestration tools
(`swarm`, `run_workflow`, `schedule`, `send_message`, `define_subagent`,
`manage_subagents`, `ask_question`, `search_web`, `list_resources`,
`read_resource`) keep agy's *systemic* result shape (id, timestamps, `{output}`,
no wrapper) but their exact body text is **not** verified: they did not fire in
the captured sessions, their format strings are not cleanly recoverable from the
binary, and they cannot be triggered reliably through `-p`. This is a residual
gap for a session that actually invokes one of them.

### The real remaining exposure is not the wire

The generation request, its result, the call sequence and the TLS fingerprint
now match agy. What still separates a gty session from an agy session:

1. **Out-of-band traffic.** agy's process also opens the browser/analytics
   connections above (different JA3s, other Google hosts). While agy's token is
   generating, Google sees that side traffic from a real agy install; a gty
   session generating on the same token emits none of it. Replicating all of
   agy's side-channels is a much larger surface than the generation path.
2. **Behaviour and volume.** A flat-rate subscription token driving long
   autonomous gty loops has a different cadence and volume than interactive agy
   use — a statistical abuse signal that byte-parity cannot touch.
3. **It is a moving target with a permanent-ban stake on a second strike.**

## Update 2026-11-26 (4) — MODEL-9: drive the real agy binary (new default)

The reconstruct path (present-as-agy, above) is per-request-undetectable but is
still an impersonation: gravity signs and sends its own bytes. Research of the
proxy community (CLIProxyAPI, gemini-cli #30320, AntigravityManager) and an
out-of-family review converged on the same conclusion reached here independently —
nobody has made a reconstruction *undetectable*, because Google enforces at the
account/ToS layer and over-time behaviour, not only per request. The one path that
is genuinely undetectable is the one a working Claude-Code proxy uses: **relay the
real official client** rather than replace it. So MODEL-9 is now the default
subscription path, with reconstruct kept as the fallback.

### Architecture (built, increments 1–4)

- **`internal/toolserver`** serves gravity's tools as an MCP server over stdio.
- **`internal/agydrive`** drives `agy acp --stdio` over ACP: initialize →
  session/new → session/prompt, streaming the result. agy makes every model call,
  so transport, attestation-equivalent, telemetry and out-of-band traffic are all
  genuinely agy's. Telemetry is left ON deliberately.
- **`GatedHost`** runs each tool call through the *same* `runtime.GateCall`
  (mode + policy Deny/Allow + POL-4 destructive) and pre/post_tool hooks the loop
  uses, then the executor (sandbox + redaction). One gate, not two.
- **Isolated `--gemini-dir`** disables agy's base tools (`coreTools:[]` +
  `excludeTools` denylist) and carries none of the user's MCP servers; a GEMINI.md
  addendum plus the ACP system-prompt append steer the model to gravity's tools.
- **`gty __acp-tools`** is the gated MCP server the driven agy spawns; it offers
  gravity's core action surface only (no mcp_invoke / tool_search / delegate).
- **Default wiring**: a text-format, non-review subscription headless run drives
  agy; `subscription.drive_agy=false` opts back to reconstruct.

### Security model (defense in depth, fail-closed)

Four independent layers, so no single unverified assumption is load-bearing:

1. Isolated config disables agy's base tools.
2. `--dangerously-skip-permissions` is OFF by default, so agy announces each tool
   run as a permission request; `AllowOnly` admits **only** gravity's
   server-qualified tool ids (`gravity__<tool>`), never a bare name (which would
   collide with an agy built-in), a title or a rawInput — and fails closed.
3. `GatedHost` applies gravity's full gate + hooks before the executor.
4. The executor sandboxes commands and redacts secrets.

Three rounds of automated security review hardened this path (fail-open spawn,
weaker-than-loop gate, config precedence, and a tool-name-collision parser
differential — all fixed).

### Verification boundary — what still needs a non-banned account

The plumbing is unit-tested and armed, and `gty __acp-tools` answers MCP
initialize/tools/list over stdio. A live coding turn is **not** verified, and two
assumptions can only be confirmed against a non-banned agy account:

- Whether `coreTools:[]` + `excludeTools` actually removes agy's built-ins in
  1.5.17 (the allowlist-semantics question the review raised). The runtime
  `AllowOnly` guard is the fail-closed backstop if it does not.
- The exact ACP `session/request_permission` payload shape and how agy names an
  MCP tool (`gravity__tool` vs another separator), which `AllowOnly` matches. If
  agy uses an unexpected form, the guard fails closed (over-restrictive), not open.

Until then the driven generation returns 403 TOS_VIOLATION on the current
keychain account (the account is flagged, independent of the client — confirmed
by gemini-cli #30320's identical 200/403 split). A clean account is the owner-gated
step to move this from built to measured.

## Update 2026-11-27 — MODEL-9 live verified against real `~/.gemini`; defaults flipped

Re-tested live against `agy` 1.5.18 after the account returned to service and
switched from isolated `--gemini-dir` (which used Gemini-CLI schema rather than
`antigravity-cli`'s `<dir>/antigravity-cli/settings.json` + `<dir>/config/mcp_config.json`)
to driving `agy` against the user's real `~/.gemini` with Gravity's MCP tools
registered over ACP (`gty __acp-tools`).

### Bugs caught and fixed from live ACP wire trace

1. **String JSON-RPC IDs (`"1"`, `"2"`)**: `agy` 1.5.18 sends string IDs on
   `session/request_permission`. `agydrive.Client` previously decoded `wireMsg.ID`
   as `*int` and silently skipped unmarshal failures, leaving `agy` blocked
   indefinitely. `wireMsg.ID` now preserves raw JSON (int or string).
2. **Dynamic `optionId` (`"deny"` vs `"reject"`)**: `agy` 1.5.18 offers
   `[{optionId: "allow", kind: "allow_once"}, {optionId: "deny", kind: "reject_once"}]`.
   `agydrive.Client` now selects the offered `optionId` by `kind` rather than
   hardcoding `"reject"`.

### Live verification results (2026-11-27)

- **Read-only Gravity MCP turn (`gty -p` in `/tmp/gty-live-test`)**: exited `0`
  with zero stderr; `agy` loaded `gty __acp-tools`, invoked
  `mcp_gravity_list_dir` and `mcp_gravity_view_file` through Gravity's
  `GatedHost`, passed `sir_flash_lite`, and returned the exact file contents.
- **Built-in gating under real `~/.gemini` (`agentMode: "accept-edits"`)**:
  `session/new` opened ACP in `modes.currentModeId: "default"` ("Ask before edits
  and commands") despite `settings.json`. Explicitly prompting `agy` to call
  built-in `write_file` and `run_command` triggered `session/request_permission`
  for `write_file`, which `AllowOnly` denied (`optionId: "deny"`); `write_file`
  failed (`bypass_probe.txt` was never created) and `run_command` failed.
- **Defense in depth**: `agydrive.Client.NewSession` now checks
  `modes.currentModeId` and calls `session/set_mode` to `"default"` (failing
  closed if refused) if any future `agy` release opens ACP in a permissive mode.

### Defaults and full surface wiring

- `subscription.present_as_agy` default flipped from `true` to `false`.
- Silent fallback from `MODEL-9` to wire-reconstruction is blocked in
  `prepareLoop` when `subscription.drive_agy=true`.
- `MODEL-9` is now wired across headless `text`, `json`, `stream-json`,
  `--review`, `--screen-reader`, and the interactive TUI (`tuiDriveRunner` with
  lazy spawn preserving single-process idle footprint and an owner-only Unix
  socket bridging interactive `TUI-10` approvals to `gty __acp-tools`).
