// Phase 0 frozen contracts (PRD v2 §6.3).
//
// These narrow interfaces and data types decouple Wave 1–3 features (sessions,
// composer autocomplete, mid-turn steering & /btw, interactive /mcp modal,
// 4-tab /plugins modal, and terminal/desktop notifications) from cmd/gty and
// internal/tui/app.go so parallel workstreams compile independently with zero
// import cycles.
package tui

import (
	"context"
	"time"
)

// SessionSummary describes a persisted session for the /resume picker and
// session management views (SESS-8, SESS-9, TUI-31).
type SessionSummary struct {
	ID           string
	Title        string
	WorkDir      string
	Branch       string
	Turns        int
	Outcome      string
	UpdatedAt    time.Time
	Archived     bool
	Settled      bool
	SnoozedUntil time.Time
}

// ContextStats holds a bucketed token breakdown of the active working view for
// /context and the persistent composer statusline (TUI-28, TUI-29, CTX-11).
type ContextStats struct {
	SystemTokens        int
	CoreToolTokens      int
	MCPToolTokens       int
	SkillTokens         int
	InstructionTokens   int
	HistoryTokens       int
	TotalTokens         int
	ActualPromptTokens  int
	BudgetTokens        int
	CachedPct           int
	AutoCompact         bool
	CompactThresholdPct int
}

// SessionManager backs /rename, /clear, /resume picker, /fork, /export, and
// /context without coupling the TUI to internal/session or cmd/gty (SESS-7..10).
type SessionManager interface {
	// CurrentID returns the active session identifier, or "" if none is open.
	CurrentID() string
	// Title returns the current session's user-set or auto-generated title.
	Title() string
	// Rename updates the session title atomically on disk and returns any error.
	Rename(title string) error
	// Clear resets history, rewind marks, plan, and edit tracker, closes the
	// prior session cleanly, and opens a fresh session log (SESS-7).
	Clear() error
	// List returns persisted sessions matching query; cwdOnly restricts results
	// to the current working directory.
	List(cwdOnly bool, query string) ([]SessionSummary, error)
	// Resume loads the named session by ID or title and returns a status note.
	Resume(idOrTitle string) (string, error)
	// Fork branches the active session at atTurn (<= 0 means current turn) under
	// name (empty generates one) and returns a status note.
	Fork(atTurn int, name string) (string, error)
	// Export writes the active session in format ("md" or "zip") to destPath
	// (empty chooses a default path) and returns the written path.
	Export(format, destPath string) (string, error)
	// ContextBreakdown returns bucketed token accounting for the working view.
	ContextBreakdown() ContextStats
}

// CompletionKind classifies an item returned by CompletionProvider.
type CompletionKind string

const (
	// CompletionCommand marks a built-in or Markdown slash command.
	CompletionCommand CompletionKind = "command"
	// CompletionSkill marks a discovered SKILL.md skill (/name or /plugin:name).
	CompletionSkill CompletionKind = "skill"
	// CompletionFile marks a workspace file matched via @ mention.
	CompletionFile CompletionKind = "file"
	// CompletionDir marks a workspace directory matched via @ mention.
	CompletionDir CompletionKind = "dir"
)

// CompletionItem is one candidate displayed in the cursor-aware completion
// popup for `/` and `@` triggers (TUI-20, TUI-21, TUI-24).
type CompletionItem struct {
	Label       string         // display token (e.g. "/rename", "/plugin:skill", "@path")
	InsertText  string         // token text inserted on accept; defaults to Label when empty
	Description string         // one-line help or summary rendered beside Label
	Kind        CompletionKind // command, skill, file, or dir
	Source      string         // provenance label (e.g. "built-in", plugin name, "user", "repo")
	Score       int            // higher scores rank earlier in fuzzy completion
}

// InvokedSkill is a resolved skill referenced via `/name` or `/plugin:name`
// inside a prompt and injected into the user turn without mutating the cached
// system prefix (TUI-20, CTX-1).
type InvokedSkill struct {
	Token       string // raw token as typed (e.g. "/design-craft" or "/pkg:design-craft")
	Name        string // canonical skill name
	Namespace   string // owning plugin name, or "" for standalone skills
	Description string // skill summary from SKILL.md frontmatter
	Path        string // absolute path to SKILL.md
}

// CompletionProvider supplies cursor-local completions for `/` (built-in
// commands, Markdown commands, and SKILL.md skills) and `@` (workspace files
// and directories), plus multi-skill prompt resolution (TUI-20, TUI-21).
type CompletionProvider interface {
	// CompleteSlash returns matching slash commands and skills for prefix.
	// Built-in commands are prioritized only when atStart is true.
	CompleteSlash(prefix string, atStart bool) []CompletionItem
	// CompleteFile returns matching workspace files and directories for prefix.
	// When includeIgnored is false, .gitignore and .gravityignore are respected.
	CompleteFile(prefix string, includeIgnored bool) []CompletionItem
	// ResolveInvokedSkills parses every referenced `/skill` token in prompt and
	// resolves its SKILL.md metadata for user-turn injection.
	ResolveInvokedSkills(prompt string) ([]InvokedSkill, error)
}

// TurnController extends the single-turn Runner with mid-turn steering and
// isolated read-only /btw side queries (TUI-25, TUI-26).
type TurnController interface {
	// Start begins a main conversation turn for prompt and streams its events.
	Start(ctx context.Context, prompt string) <-chan SessionEvent
	// Steer injects a redirection message into the active turn after the current
	// in-flight tool batch completes without breaking functionCall/Response pairing.
	Steer(msg string) error
	// RunSideQuery executes a read-only /btw question against a snapshot of the
	// current history without mutating the workspace or main conversation history.
	RunSideQuery(ctx context.Context, question string) <-chan SessionEvent
}

// MCPServerState is the lifecycle status badge shown in the /mcp modal (MCP-4).
type MCPServerState string

const (
	// MCPStateConnected indicates an active, reachable server connection.
	MCPStateConnected MCPServerState = "connected"
	// MCPStateIdle indicates a configured enabled server not yet lazily started.
	MCPStateIdle MCPServerState = "idle"
	// MCPStatePending indicates a project-defined server awaiting user approval.
	MCPStatePending MCPServerState = "pending"
	// MCPStateDisabled indicates an explicitly disabled server.
	MCPStateDisabled MCPServerState = "disabled"
	// MCPStateError indicates a server whose last connection or probe failed.
	MCPStateError MCPServerState = "error"
)

// MCPServerStatus is a point-in-time snapshot of one user, project, or plugin
// MCP server for the interactive /mcp modal (MCP-1..4).
type MCPServerStatus struct {
	Name            string
	Scope           string // "user", "project", or "plugin"
	Transport       string // "stdio" or "http"
	Endpoint        string // command summary or HTTP URL (secret-free)
	State           MCPServerState
	Enabled         bool
	PendingApproval bool
	NeedsAuth       bool
	ToolCount       int
	Tools           []string
	SchemaTokens    int
	Latency         time.Duration
	LastError       string
}

// DoctorStatus is the severity of one health check result.
type DoctorStatus string

const (
	// DoctorOK indicates a passing health check.
	DoctorOK DoctorStatus = "ok"
	// DoctorWarn indicates a non-fatal warning with a recommended remediation.
	DoctorWarn DoctorStatus = "warn"
	// DoctorFail indicates a failing check requiring action or --fix.
	DoctorFail DoctorStatus = "fail"
)

// DoctorCheck is one diagnostic check result surfaced by MCP and extension
// health checks (MCP-2, MCP-4, EXT-10, EXT-11).
type DoctorCheck struct {
	Name    string
	Status  DoctorStatus
	Summary string
	Fix     string
	Fixed   bool
}

// MCPManager backs the interactive /mcp TUI modal (MCP-1..4).
type MCPManager interface {
	// Snapshot returns status rows for all discovered servers; when probe is
	// true, enabled approved servers are actively health-checked with a bound timeout.
	Snapshot(ctx context.Context, probe bool) []MCPServerStatus
	// SetEnabled enables or disables the named MCP server in user config.
	SetEnabled(name string, enabled bool) error
	// Reconnect restarts or re-probes the named MCP server.
	Reconnect(ctx context.Context, name string) error
	// ApproveProjectServer records explicit approval or rejection for a
	// content-hashed project MCP server entry (MCP-3).
	ApproveProjectServer(name string, approve bool) error
	// Login initiates OAuth 2.1 PKCE authentication for a remote HTTP/SSE server
	// and returns a human-readable status line.
	Login(ctx context.Context, name string) (string, error)
	// Doctor probes configured servers and reports per-server health checks.
	Doctor(ctx context.Context) []DoctorCheck
}

// CatalogEntry is one marketplace plugin entry shown in the /plugins Explore
// tab and search results (EXT-10, EXT-11).
type CatalogEntry struct {
	Name        string
	Marketplace string
	Ref         string // install reference, e.g. "name@marketplace"
	Version     string
	Description string
	Installed   bool
	Enabled     bool
	Skills      []string
	Commands    []string
	MCPServers  []string
	Hooks       []string
	TokenCost   int
}

// PluginDetails holds full inspection data for a single plugin in the /plugins
// modal and `gty plugin details` (EXT-10, EXT-11).
type PluginDetails struct {
	Name        string
	Marketplace string
	Version     string
	CommitSHA   string
	Description string
	Root        string
	Installed   bool
	Enabled     bool
	Skills      []string
	Commands    []string
	MCPServers  []string
	Hooks       []string
	TokenCost   int
	Changelog   string
}

// ExtensionManagerV2 backs the 4-tab /plugins modal (Explore, Marketplaces,
// Installed, Doctor) without breaking the v1 ExtensionManager contract during
// Wave 0–1 (EXT-10, EXT-11).
type ExtensionManagerV2 interface {
	// Snapshot returns the current marketplaces, installed plugins, skills, and
	// auto-update flag.
	Snapshot() ExtensionSnapshot
	// SearchCatalog searches registered marketplaces for plugins matching query.
	SearchCatalog(query string) []CatalogEntry
	// Install installs a plugin reference (e.g. "name@marketplace") and returns
	// a status summary.
	Install(ctx context.Context, ref string) (string, error)
	// Uninstall removes an installed plugin by name.
	Uninstall(name string) error
	// SetEnabled enables or disables an installed plugin without uninstalling it.
	SetEnabled(name string, enabled bool) error
	// Details returns full component inventory, commit SHA, token cost, and
	// changelog for the named plugin.
	Details(name string) (PluginDetails, error)
	// UpdateAll updates git-backed marketplaces and installed plugins.
	UpdateAll(ctx context.Context) (string, error)
	// ToggleAutoUpdate flips auto-update-on-start and returns the new state.
	ToggleAutoUpdate() (bool, error)
	// Doctor inspects plugin manifests, links, and marketplaces; when fix is
	// true it repairs recoverable issues in place.
	Doctor(fix bool) ([]DoctorCheck, error)
}

// NotifyKind classifies an alert emitted by Notifier (TUI-27).
type NotifyKind string

const (
	// NotifyTurnComplete signals that a long-running turn finished.
	NotifyTurnComplete NotifyKind = "turn_complete"
	// NotifyApproval signals that a turn is waiting for user approval.
	NotifyApproval NotifyKind = "approval"
	// NotifyError signals that a turn terminated with an error.
	NotifyError NotifyKind = "error"
)

// Notifier emits terminal and desktop completion or approval alerts while
// suppressing desktop popups when the terminal reports focus (TUI-27).
type Notifier interface {
	// Notify dispatches an alert of kind with sanitized title and body text.
	Notify(kind NotifyKind, title, body string)
	// SetFocused records DECSET 1004 terminal focus state to gate desktop alerts.
	SetFocused(focused bool)
}

// --- Wave 3 Frozen Contracts (PRD v2 §3, §6.3) ------------------------------

// MediaAttachment describes a validated multimodal file or clipboard attachment
// (image, PDF, audio, video) queued on the composer for user-turn submission
// (MEDIA-1).
type MediaAttachment struct {
	ID        string // unique attachment identifier within the composer draft
	Path      string // canonical local path (empty for ephemeral clipboard captures)
	MIMEType  string // validated MIME type (e.g. "image/png", "application/pdf")
	Label     string // sanitized display chip label (e.g. "screenshot.png")
	SizeBytes int64  // validated byte size <= media.max_attachment_mb
	Data      []byte // bounded raw bytes when inline-loaded (nil when path-backed)
}

// VoiceTranscriber backs push-to-talk voice input in the TUI composer
// (VOICE-1). Implementations must gate on `voice.enabled=true` and fail closed
// with AIP-193 `VOICE_UNAVAILABLE` when disabled or missing capture tools.
type VoiceTranscriber interface {
	// Available reports nil if voice capture and transcription are ready, or an
	// AIP-193 VOICE_UNAVAILABLE error explaining what is missing.
	Available() error
	// Transcribe transcribes the recorded audio file at audioPath and returns
	// redacted plain text suitable for insertion into the composer.
	Transcribe(ctx context.Context, audioPath string) (string, error)
}

// PromptSuggester generates opt-in ghost-text next-prompt suggestions when
// `ui.prompt_suggestions=true` (TUI-32).
type PromptSuggester interface {
	// Suggest returns a concise single-line suggested follow-up prompt given the
	// most recent exchange, or "" when no suggestion applies.
	Suggest(ctx context.Context, lastUser, lastAssistant string) (string, error)
}

// BgSessionInfo summarizes one background or scheduled Gravity session managed
// by the local daemon (AUTO-1, AUTO-2, TUI-31).
type BgSessionInfo struct {
	ID        string
	Title     string
	WorkDir   string
	Status    string // "running", "idle", "scheduled", "completed", "failed", "stopped"
	PID       int
	StartedAt time.Time
	UpdatedAt time.Time
	LastLine  string
}

// BgSessionManager backs TUI background-session inspection, attach, stop, and
// log tailing without coupling internal/tui to the daemon RPC layer (AUTO-2).
type BgSessionManager interface {
	// List returns known background/daemon sessions.
	List(ctx context.Context) ([]BgSessionInfo, error)
	// Attach connects to the named background session and returns a status note.
	Attach(ctx context.Context, id string) (string, error)
	// Stop terminates the named background session cleanly.
	Stop(ctx context.Context, id string) error
	// Logs returns the last tail lines of redacted output from session id.
	Logs(ctx context.Context, id string, tail int) (string, error)
}
