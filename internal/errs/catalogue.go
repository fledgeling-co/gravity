package errs

// The reason catalogue (ERR-3, ERR-5): one entry per reason, mapping it to a
// stable canonical code, a human meaning, and the fix the TUI shows (ERR-4).
// docs/errors.md is generated from this map and audited against it in CI; a
// reason the code emits but the doc omits, or the reverse, fails the build.
//
// This is the PRD's starting set (ERR-5). New reasons are added here with their
// code, meaning and fix, and docs/errors.md is regenerated (see TestErrorsDoc).

const (
	ReasonSandboxUnavailable      Reason = "SANDBOX_UNAVAILABLE"
	ReasonPathOutsideWorkspace    Reason = "PATH_OUTSIDE_WORKSPACE"
	ReasonEditTargetNotUnique     Reason = "EDIT_TARGET_NOT_UNIQUE"
	ReasonModelRateLimited        Reason = "MODEL_RATE_LIMITED"
	ReasonModelBackendError       Reason = "MODEL_BACKEND_ERROR"
	ReasonModelUnavailable        Reason = "MODEL_UNAVAILABLE"
	ReasonPolicyApprovalRequired  Reason = "POLICY_APPROVAL_REQUIRED"
	ReasonUnsupportedClient       Reason = "UNSUPPORTED_CLIENT"
	ReasonSubscriptionAuthExpired Reason = "SUBSCRIPTION_AUTH_EXPIRED"
	ReasonTOSViolation            Reason = "TOS_VIOLATION"
	ReasonBudgetExhausted         Reason = "BUDGET_EXHAUSTED"
	ReasonSchemaTooNew            Reason = "SCHEMA_TOO_NEW"
	ReasonUnknownConfigKey        Reason = "UNKNOWN_CONFIG_KEY"
	ReasonSecretInConfig          Reason = "SECRET_IN_CONFIG"
	ReasonInvalidConfigValue      Reason = "INVALID_CONFIG_VALUE"
	ReasonSessionLocked           Reason = "SESSION_LOCKED"
	ReasonSessionReadOnly         Reason = "SESSION_READ_ONLY"
	ReasonSchemaMigrationMissing  Reason = "SCHEMA_MIGRATION_MISSING"
	ReasonModelPrefillUnsupported Reason = "MODEL_PREFILL_UNSUPPORTED"
	ReasonThoughtSignatureMissing Reason = "THOUGHT_SIGNATURE_MISSING"
	ReasonToolCallsInterleaved    Reason = "TOOL_CALLS_INTERLEAVED"
	ReasonInvalidThinkingLevel    Reason = "INVALID_THINKING_LEVEL"
	ReasonEditReadBeforeWrite     Reason = "EDIT_READ_BEFORE_WRITE"
	ReasonEditStaleRead           Reason = "EDIT_STALE_READ"
	ReasonFileTooLarge            Reason = "FILE_TOO_LARGE"
	ReasonFileChangedOutside      Reason = "FILE_CHANGED_OUTSIDE"
	ReasonMCPProjectUnapproved    Reason = "MCP_PROJECT_UNAPPROVED"
	ReasonMCPOAuthFailed          Reason = "MCP_OAUTH_FAILED"
	ReasonMCPUnreachable          Reason = "MCP_UNREACHABLE"
	ReasonSessionImportUnsafe     Reason = "SESSION_IMPORT_UNSAFE"
	ReasonWorktreeConflict        Reason = "WORKTREE_CONFLICT"
	ReasonZDRUnavailable          Reason = "ZDR_UNAVAILABLE"
	ReasonJSONSchemaMismatch      Reason = "JSON_SCHEMA_MISMATCH"
	ReasonUpdateChecksumMismatch  Reason = "UPDATE_CHECKSUM_MISMATCH"
	ReasonLSPUnavailable          Reason = "LSP_UNAVAILABLE"
	ReasonMediaTooLarge           Reason = "MEDIA_TOO_LARGE"
	ReasonMediaUnsupported        Reason = "MEDIA_UNSUPPORTED"
	ReasonVoiceUnavailable        Reason = "VOICE_UNAVAILABLE"
	ReasonScheduleLimitExceeded   Reason = "SCHEDULE_LIMIT_EXCEEDED"
	ReasonDaemonUnavailable       Reason = "DAEMON_UNAVAILABLE"
)

// entry is one catalogue row.
type entry struct {
	Code    Code
	Meaning string
	Fix     string
}

var catalogue = map[Reason]entry{
	ReasonSandboxUnavailable: {
		Code:    CodeFailedPrecondition,
		Meaning: "the sandbox Gravity requires is not available on this host",
		Fix:     "install bubblewrap (Linux) or allow the Seatbelt profile (macOS), or run with --sandbox=none to accept host execution",
	},
	ReasonPathOutsideWorkspace: {
		Code:    CodePermissionDenied,
		Meaning: "a tool tried to read or write a path outside the workspace root",
		Fix:     "keep file operations within the workspace, or widen it with --workspace",
	},
	ReasonEditTargetNotUnique: {
		Code:    CodeFailedPrecondition,
		Meaning: "the text an edit anchors on appears zero or more than once in the file",
		Fix:     "give more surrounding context so the anchor matches exactly one location",
	},
	ReasonModelRateLimited: {
		Code:    CodeResourceExhausted,
		Meaning: "the model backend returned a rate-limit response",
		Fix:     "wait for the backoff to retry, lower the concurrency cap, or switch to another account",
	},
	ReasonModelBackendError: {
		Code:    CodeInternal,
		Meaning: "the model backend returned an error Gravity does not map to a specific reason",
		Fix:     "send the prompt again; if it keeps failing, run gty doctor",
	},
	ReasonModelUnavailable: {
		Code:    CodeUnavailable,
		Meaning: "the model is overloaded or briefly unavailable",
		Fix:     "wait a moment and send the prompt again, or switch model with /model",
	},
	ReasonPolicyApprovalRequired: {
		Code:    CodePermissionDenied,
		Meaning: "the action needs approval under the current permission mode",
		Fix:     "approve the action, add an allow rule to the policy, or switch to a less strict mode",
	},
	ReasonUnsupportedClient: {
		Code:    CodeFailedPrecondition,
		Meaning: "the model backend rejected the client identity",
		Fix:     "update the agy binary Gravity derives its identity from, or switch to the api-key backend",
	},
	ReasonSubscriptionAuthExpired: {
		Code:    CodeUnauthenticated,
		Meaning: "the subscription sign-in has expired and could not be refreshed",
		Fix:     "run gty auth login to sign in again, or switch to a metered key with gty auth switch",
	},
	ReasonTOSViolation: {
		Code:    CodePermissionDenied,
		Meaning: "the subscription account was disabled by the backend for a terms-of-service violation",
		Fix:     "appeal the suspension, or switch to another account or metered key with gty auth switch",
	},
	ReasonBudgetExhausted: {
		Code:    CodeResourceExhausted,
		Meaning: "the run reached its configured token or dollar budget",
		Fix:     "raise the budget in config, or start a new run",
	},
	ReasonSchemaTooNew: {
		Code:    CodeFailedPrecondition,
		Meaning: "a stored artifact was written by a newer schema than this build understands",
		Fix:     "upgrade gty to a build that supports the artifact's schema version",
	},
	ReasonUnknownConfigKey: {
		Code:    CodeInvalidArgument,
		Meaning: "a config key is not in the schema",
		Fix:     "check the key name; gty config list shows every known key",
	},
	ReasonSecretInConfig: {
		Code:    CodeInvalidArgument,
		Meaning: "a config value looks like a secret, which must not be stored in config",
		Fix:     "store it with gty auth instead of gty config set; config references a keyring entry, not the value",
	},
	ReasonInvalidConfigValue: {
		Code:    CodeInvalidArgument,
		Meaning: "a config value is not allowed for its key",
		Fix:     "use one of the key's allowed values; gty config describe <key> lists them",
	},
	ReasonSessionLocked: {
		Code:    CodeAborted,
		Meaning: "another process already holds the writer lock on this session",
		Fix:     "close the other gty on this session, or open it read-only or fork it",
	},
	ReasonSessionReadOnly: {
		Code:    CodeFailedPrecondition,
		Meaning: "this session is attached read-only, so it cannot be written",
		Fix:     "open the session as the sole writer, or fork it to make changes",
	},
	ReasonSchemaMigrationMissing: {
		Code:    CodeFailedPrecondition,
		Meaning: "no migration is registered to upgrade a stored schema to the current one",
		Fix:     "upgrade to a gty build that includes the migration, or start a new session",
	},
	ReasonModelPrefillUnsupported: {
		Code:    CodeFailedPrecondition,
		Meaning: "a request must not end with a model turn; prefilling is no longer supported",
		Fix:     "remove the trailing model turn; control format with the system instruction or structured outputs",
	},
	ReasonThoughtSignatureMissing: {
		Code:    CodeFailedPrecondition,
		Meaning: "the first function call of a model step is missing its thought signature",
		Fix:     "preserve the thought signature exactly where it arrived; do not rebuild function-call parts",
	},
	ReasonToolCallsInterleaved: {
		Code:    CodeFailedPrecondition,
		Meaning: "tool calls and their results are interleaved",
		Fix:     "return all calls, then all results, in the order the calls were made",
	},
	ReasonInvalidThinkingLevel: {
		Code:    CodeInvalidArgument,
		Meaning: "an unknown thinking level",
		Fix:     "use low, medium or high (xhigh is reachable only on the subscription path)",
	},
	ReasonEditReadBeforeWrite: {
		Code:    CodeFailedPrecondition,
		Meaning: "an edit targets a file that was not read this session",
		Fix:     "read the file before editing it",
	},
	ReasonEditStaleRead: {
		Code:    CodeAborted,
		Meaning: "the file changed since it was read, so the edit was not applied",
		Fix:     "re-read the file and reapply the edit against its current contents",
	},
	ReasonFileTooLarge: {
		Code:    CodeFailedPrecondition,
		Meaning: "the file is larger than the size ceiling for reading or editing whole",
		Fix:     "use a line range or grep_search, or raise the ceiling in config",
	},
	ReasonFileChangedOutside: {
		Code:    CodeAborted,
		Meaning: "a file changed outside Gravity since it was last written, so the rewind was refused",
		Fix:     "re-read the file; rewind cannot safely restore a file that was edited outside Gravity",
	},
	ReasonMCPProjectUnapproved: {
		Code:    CodePermissionDenied,
		Meaning: "a project-defined MCP server has not been approved for its current configuration",
		Fix:     "review and approve the server in /mcp, or leave it disabled",
	},
	ReasonMCPOAuthFailed: {
		Code:    CodeUnauthenticated,
		Meaning: "OAuth authentication for the remote MCP server failed or expired",
		Fix:     "run gty mcp login <name> or press l in /mcp to authenticate again",
	},
	ReasonMCPUnreachable: {
		Code:    CodeUnavailable,
		Meaning: "the MCP server could not be started or did not respond within the timeout",
		Fix:     "check the server command, URL and network access with gty mcp doctor",
	},
	ReasonSessionImportUnsafe: {
		Code:    CodeInvalidArgument,
		Meaning: "the session archive contains unsafe paths, symlinks or unsupported entries and was refused",
		Fix:     "inspect the archive and re-export it with gty sessions export before importing",
	},
	ReasonWorktreeConflict: {
		Code:    CodeAborted,
		Meaning: "the requested git worktree name, branch or directory already exists or has a conflict",
		Fix:     "choose another worktree name, or inspect existing ones with gty worktree list",
	},
	ReasonZDRUnavailable: {
		Code:    CodeFailedPrecondition,
		Meaning: "zero data retention was requested, but the active model backend cannot guarantee it",
		Fix:     "switch to a ZDR-capable backend or endpoint, or turn off routing.zdr_only",
	},
	ReasonJSONSchemaMismatch: {
		Code:    CodeFailedPrecondition,
		Meaning: "the model output did not conform to the required --json-schema constraint",
		Fix:     "retry the prompt, inspect the schema passed to --json-schema, or simplify its constraints",
	},
	ReasonUpdateChecksumMismatch: {
		Code:    CodeFailedPrecondition,
		Meaning: "the downloaded release archive did not match its published SHA-256 checksum",
		Fix:     "do not install the downloaded binary; retry gty update and verify the release checksums",
	},
	ReasonLSPUnavailable: {
		Code:    CodeUnavailable,
		Meaning: "no language server is installed or reachable for this file type",
		Fix:     "install the language server on PATH or configure it under lsp.servers in settings.yaml",
	},
	ReasonMediaTooLarge: {
		Code:    CodeInvalidArgument,
		Meaning: "the attached media file exceeds the configured media.max_attachment_mb ceiling",
		Fix:     "compress or trim the media file, or raise media.max_attachment_mb in user config",
	},
	ReasonMediaUnsupported: {
		Code:    CodeInvalidArgument,
		Meaning: "the attached media file's MIME type or format is not supported by Gravity",
		Fix:     "convert the file to a supported image, PDF, audio, or video format and try again",
	},
	ReasonVoiceUnavailable: {
		Code:    CodeUnavailable,
		Meaning: "voice push-to-talk recording or transcription is unavailable or disabled",
		Fix:     "enable voice.enabled in user config and verify your microphone and audio capture tool",
	},
	ReasonScheduleLimitExceeded: {
		Code:    CodeResourceExhausted,
		Meaning: "the scheduled task reached its configured schedule.max_iterations cap",
		Fix:     "inspect task results and create a new schedule or raise schedule.max_iterations in user config",
	},
	ReasonDaemonUnavailable: {
		Code:    CodeUnavailable,
		Meaning: "the local Gravity background session daemon is not running or its socket is unreachable",
		Fix:     "restart the daemon with gty daemon start or inspect status with gty doctor",
	},
}

// Catalogue returns a copy of one reason's catalogue entry for docs/tooling.
func Catalogue(r Reason) (code Code, meaning, fix string, ok bool) {
	e, ok := catalogue[r]
	return e.Code, e.Meaning, e.Fix, ok
}
