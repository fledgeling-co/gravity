# Gravity error reasons

Every error Gravity surfaces carries a stable `reason` (PRD ERR-2/ERR-3). This is
the catalogue (ERR-5): one row per reason, with its canonical code, what it means,
and the fix. It is the source `internal/errs/catalogue.go` mirrors, and
`TestErrorsDocMatchesCatalogue` fails the build if the two disagree — a reason the
code emits but this file omits, or the reverse.

Reasons are `UPPER_SNAKE_CASE`, at most 63 characters, matching
`[A-Z][A-Z0-9_]+[A-Z0-9]`. The domain is always `gravity`.

| Reason | Code | Meaning | Fix |
|---|---|---|---|
| `SANDBOX_UNAVAILABLE` | `FAILED_PRECONDITION` | the sandbox Gravity requires is not available on this host | install bubblewrap (Linux) or allow the Seatbelt profile (macOS), or run with `--sandbox=none` to accept host execution |
| `PATH_OUTSIDE_WORKSPACE` | `PERMISSION_DENIED` | a tool tried to read or write a path outside the workspace root | keep file operations within the workspace, or widen it with `--workspace` |
| `EDIT_TARGET_NOT_UNIQUE` | `FAILED_PRECONDITION` | the text an edit anchors on appears zero or more than once in the file | give more surrounding context so the anchor matches exactly one location |
| `MODEL_RATE_LIMITED` | `RESOURCE_EXHAUSTED` | the model backend returned a rate-limit response | wait for the backoff to retry, lower the concurrency cap, or switch to another account |
| `MODEL_BACKEND_ERROR` | `INTERNAL` | the model backend returned an error Gravity does not map to a specific reason | send the prompt again; if it keeps failing, run gty doctor |
| `MODEL_UNAVAILABLE` | `UNAVAILABLE` | the model is overloaded or briefly unavailable | wait a moment and send the prompt again, or switch model with /model |
| `POLICY_APPROVAL_REQUIRED` | `PERMISSION_DENIED` | the action needs approval under the current permission mode | approve the action, add an allow rule to the policy, or switch to a less strict mode |
| `UNSUPPORTED_CLIENT` | `FAILED_PRECONDITION` | the model backend rejected the client identity | update the agy binary Gravity derives its identity from, or switch to the api-key backend |
| `SUBSCRIPTION_AUTH_EXPIRED` | `UNAUTHENTICATED` | the subscription sign-in has expired and could not be refreshed | run `gty auth login` to sign in again, or switch to a metered key with `gty auth switch` |
| `TOS_VIOLATION` | `PERMISSION_DENIED` | the subscription account was disabled by the backend for a terms-of-service violation | appeal the suspension, or switch to another account or metered key with `gty auth switch` |
| `BUDGET_EXHAUSTED` | `RESOURCE_EXHAUSTED` | the run reached its configured token or dollar budget | raise the budget in config, or start a new run |
| `SCHEMA_TOO_NEW` | `FAILED_PRECONDITION` | a stored artifact was written by a newer schema than this build understands | upgrade `gty` to a build that supports the artifact's schema version |
| `UNKNOWN_CONFIG_KEY` | `INVALID_ARGUMENT` | a config key is not in the schema | check the key name; `gty config list` shows every known key |
| `SECRET_IN_CONFIG` | `INVALID_ARGUMENT` | a config value looks like a secret, which must not be stored in config | store it with `gty auth` instead of `gty config set`; config references a keyring entry, not the value |
| `INVALID_CONFIG_VALUE` | `INVALID_ARGUMENT` | a config value is not allowed for its key | use one of the key's allowed values; `gty config describe <key>` lists them |
| `SESSION_LOCKED` | `ABORTED` | another process already holds the writer lock on this session | close the other `gty` on this session, or open it read-only or fork it |
| `SESSION_READ_ONLY` | `FAILED_PRECONDITION` | this session is attached read-only, so it cannot be written | open the session as the sole writer, or fork it to make changes |
| `SCHEMA_MIGRATION_MISSING` | `FAILED_PRECONDITION` | no migration is registered to upgrade a stored schema to the current one | upgrade to a `gty` build that includes the migration, or start a new session |
| `MODEL_PREFILL_UNSUPPORTED` | `FAILED_PRECONDITION` | a request must not end with a model turn; prefilling is no longer supported | remove the trailing model turn; control format with the system instruction or structured outputs |
| `THOUGHT_SIGNATURE_MISSING` | `FAILED_PRECONDITION` | the first function call of a model step is missing its thought signature | preserve the thought signature exactly where it arrived; do not rebuild function-call parts |
| `TOOL_CALLS_INTERLEAVED` | `FAILED_PRECONDITION` | tool calls and their results are interleaved | return all calls, then all results, in the order the calls were made |
| `INVALID_THINKING_LEVEL` | `INVALID_ARGUMENT` | an unknown thinking level | use `low`, `medium` or `high` (`xhigh` is reachable only on the subscription path) |
| `EDIT_READ_BEFORE_WRITE` | `FAILED_PRECONDITION` | an edit targets a file that was not read this session | read the file before editing it |
| `EDIT_STALE_READ` | `ABORTED` | the file changed since it was read, so the edit was not applied | re-read the file and reapply the edit against its current contents |
| `FILE_TOO_LARGE` | `FAILED_PRECONDITION` | the file is larger than the size ceiling for reading or editing whole | use a line range or `grep_search`, or raise the ceiling in config |
| `FILE_CHANGED_OUTSIDE` | `ABORTED` | a file changed outside Gravity since it was last written, so the rewind was refused | re-read the file; rewind cannot safely restore a file that was edited outside Gravity |
| `MCP_PROJECT_UNAPPROVED` | `PERMISSION_DENIED` | a project-defined MCP server has not been approved for its current configuration | review and approve the server in `/mcp`, or leave it disabled |
| `MCP_OAUTH_FAILED` | `UNAUTHENTICATED` | OAuth authentication for the remote MCP server failed or expired | run `gty mcp login <name>` or press `l` in `/mcp` to authenticate again |
| `MCP_UNREACHABLE` | `UNAVAILABLE` | the MCP server could not be started or did not respond within the timeout | check the server command, URL and network access with `gty mcp doctor` |
| `SESSION_IMPORT_UNSAFE` | `INVALID_ARGUMENT` | the session archive contains unsafe paths, symlinks or unsupported entries and was refused | inspect the archive and re-export it with `gty sessions export` before importing |
| `WORKTREE_CONFLICT` | `ABORTED` | the requested git worktree name, branch or directory already exists or has a conflict | choose another worktree name, or inspect existing ones with `gty worktree list` |
| `ZDR_UNAVAILABLE` | `FAILED_PRECONDITION` | zero data retention was requested, but the active model backend cannot guarantee it | switch to a ZDR-capable backend or endpoint, or turn off `routing.zdr_only` |
| `JSON_SCHEMA_MISMATCH` | `FAILED_PRECONDITION` | the model output did not conform to the required `--json-schema` constraint | retry the prompt, inspect the schema passed to `--json-schema`, or simplify its constraints |
| `UPDATE_CHECKSUM_MISMATCH` | `FAILED_PRECONDITION` | the downloaded release archive did not match its published SHA-256 checksum | do not install the downloaded binary; retry `gty update` and verify the release checksums |
| `LSP_UNAVAILABLE` | `UNAVAILABLE` | no language server is installed or reachable for this file type | install the language server on `PATH` or configure it under `lsp.servers` in `settings.yaml` |
| `MEDIA_TOO_LARGE` | `INVALID_ARGUMENT` | the attached media file exceeds the configured `media.max_attachment_mb` ceiling | compress or trim the media file, or raise `media.max_attachment_mb` in user config |
| `MEDIA_UNSUPPORTED` | `INVALID_ARGUMENT` | the attached media file's MIME type or format is not supported by Gravity | convert the file to a supported image, PDF, audio, or video format and try again |
| `VOICE_UNAVAILABLE` | `UNAVAILABLE` | voice push-to-talk recording or transcription is unavailable or disabled | enable `voice.enabled` in user config and verify your microphone and audio capture tool |
| `SCHEDULE_LIMIT_EXCEEDED` | `RESOURCE_EXHAUSTED` | the scheduled task reached its configured `schedule.max_iterations` cap | inspect task results and create a new schedule or raise `schedule.max_iterations` in user config |
| `DAEMON_UNAVAILABLE` | `UNAVAILABLE` | the local Gravity background session daemon is not running or its socket is unreachable | restart the daemon with `gty daemon start` or inspect status with `gty doctor` |
