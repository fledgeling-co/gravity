// Package tui is Gravity's Bubble Tea application (PRD §16, design of record
// docs/design/tui/). It plays the launch sequence (TUI-19), shows the first-run
// header (main-empty), and drives live turns: the user types a prompt, the loop
// runs, and the streamed reply, tool receipts, approvals and the outcome render
// in the transcript. The loop is injected as a Runner, so the TUI drives a
// scripted fake in tests and the real runtime loop in the binary (§5.3).
//
// Rendering is inline (no alt-screen): finished transcript entries are printed
// into the terminal's own scrollback with tea.Println, so nothing is lost when it
// scrolls off and the terminal's selection and copy work; the current turn stays
// live in the view so its tool calls can expand. The header sits at the top and
// the input at the bottom, with the gap between them shrinking as history fills
// the screen.
package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	gctx "github.com/fledgeling-co/gravity/internal/ctx"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/theme"
	"github.com/fledgeling-co/gravity/internal/tui/firstrun"
	"github.com/fledgeling-co/gravity/internal/tui/splash"
	tuistrings "github.com/fledgeling-co/gravity/internal/tui/strings"
	"github.com/fledgeling-co/gravity/internal/usage"
	"github.com/fledgeling-co/gravity/internal/workspace"
)

const (
	splashW = 72
	splashH = 9 // the launch animation plays in the header rows (TUI-19)
	fps     = 30
)

type phase int

const (
	phaseFirstRun phase = iota
	phasePlugins
	phaseMCP
	phaseResumePicker
	phaseForkPicker
	phaseDiff
	phaseAgentsDash
)

type initialPromptMsg struct {
	text string
}

// voiceTranscribedMsg delivers the result of an async push-to-talk or audio
// file transcription (TUI-30).
type voiceTranscribedMsg struct {
	text string
	err  error
}

// mediaClipboardMsg delivers the raw bytes from an explicit on-demand Ctrl+V
// clipboard image capture (MM-1). The bytes are added to m.mediaTray on the
// Bubble Tea Update loop so no background goroutine mutates model state.
type mediaClipboardMsg struct {
	data []byte
	err  error
}

// MediaTurnController is an optional extension of TurnController that accepts
// validated multimodal attachments alongside the user prompt text (MM-1).
type MediaTurnController interface {
	StartWithMedia(ctx context.Context, prompt string, attachments []MediaAttachment) <-chan SessionEvent
}

// voicePushToTalk is the optional push-to-talk lifecycle satisfied by
// *voice.Service when voice.enabled=true (TUI-30).
type voicePushToTalk interface {
	VoiceTranscriber
	Enabled() bool
	Recording() bool
	Start(ctx context.Context) error
	StopAndTranscribe(ctx context.Context) (string, error)
	Cancel()
}

type tickMsg struct{}

// secTickMsg drives the running status line's clock.
type secTickMsg struct{}

// retryWaitDoneMsg fires when a model retry's backoff delay elapses so the
// running status transitions from "waiting to retry" back to "thinking" while
// the retry request is in flight (MODEL-8). seq guards against stale timers.
type retryWaitDoneMsg struct {
	seq int
}

// turnClosedMsg fires if a runner closes its event channel without emitting a
// terminal EvDone or EvErr, so the TUI ends the turn instead of wedging.
type turnClosedMsg struct{}

// btwEventMsg wraps a side-query SessionEvent so `/btw` streams independently
// from the main running turn (TUI-26).
type btwEventMsg struct {
	ev SessionEvent
	ch <-chan SessionEvent // the side query it came from; stale ones are drained
}

// btwClosedMsg fires if a `/btw` side-query channel closes cleanly.
type btwClosedMsg struct {
	ch <-chan SessionEvent
}

// shellEscapeDoneMsg delivers the async result of a `!cmd` / `!!cmd` escape (TUI-22).
type shellEscapeDoneMsg struct {
	res ShellEscapeResult
	err error
}

// statuslineResultMsg delivers async output from `ui.statusline_command` (TUI-28).
type statuslineResultMsg struct {
	out string
	err error
}

// bgAttachDoneMsg delivers the async result of attaching to a detached daemon session.
type bgAttachDoneMsg struct {
	id   string
	note string
	err  error
}

// ForkTurnProvider is optionally implemented by a SessionManager to list turns
// for the interactive `/fork --pick` turn picker (SESS-10).
type ForkTurnProvider interface {
	Turns() ([]ForkTurnItem, error)
}

// Runner starts a turn for a prompt and returns a channel of events; it closes
// the channel after an EvDone or EvErr. ctx cancellation interrupts the turn.
type Runner func(ctx context.Context, prompt string) <-chan SessionEvent

// approvalState is an approval being asked (TUI-10): the request and the scope
// options with a cursor.
type approvalState struct {
	ev   EvApproval
	opts []ApprovalDecision
	idx  int
	at   time.Time // when it appeared; keys inside approvalGrace are ignored
}

// approvalGrace swallows keystrokes that were already in flight when an approval
// appeared — the user typing their next prompt — so a stray Enter, digit or y is
// never taken as consent.
const approvalGrace = 400 * time.Millisecond

// Model is the root application model. It is copied on every update, so all
// mutable buffers it shares across copies are held by pointer.
type Model struct {
	caps      theme.Caps
	st        theme.Styles
	themeMode theme.Mode
	w, h      int
	phase     phase
	anim      *splash.Anim
	frame     int
	noSplash  bool
	md        *mdCache

	// session wiring
	runner       Runner
	turnCtrl     TurnController
	keySink      func(key string) (Runner, error)         // api-key capture: first run and /login (AUTH-7)
	keyTurnSink  func(key string) (TurnController, error) // api-key capture returning full TurnController (AUTH-7, TUI-25/26)
	info         func(name, arg string) (string, bool)    // data-backed slash commands (TUI-14)
	mdCommands   map[string]MarkdownCommand               // Markdown slash commands (EXT-8)
	resumeNote   string                                   // a startup offer to resume the previous session (TUI-15)
	authStatus   string
	capturingKey bool
	modeSet      func(string)
	rewind       func() (string, error)
	clear        func() error
	themePersist func(string) error
	cwd, model   string
	mode, think  string
	models       []ModelChoice
	modelSet     func(string)
	thinkSet     func(string)
	thinkLevels  func(string) []string
	picker       *picker

	// Wave 1A sessions & window title (SESS-7..10)
	sessions        SessionManager
	setWindowTitle  bool
	repoName        string
	sessionTitle    string
	resumePicker    *ResumePicker
	forkPicker      *ForkTurnPicker
	forkPendingName string

	// input & Composer v2 (TUI-20..24)
	ta                textarea.Model
	history           []string
	histIdx           int
	histDraft         string
	palette           []string
	paletteIdx        int
	escAt             time.Time // first Esc on a non-empty input; a second within EscClearTimeout clears it
	pastes            []string  // text pasted into the input this prompt, wrapped for the model (CTX-9)
	queuedPastes      map[int][]string
	completion        CompletionProvider
	popup             *CompletionPopup
	promptHistory     *PromptHistory
	reverseSearch     *ReverseSearch
	toasts            *ToastStack
	shellEscape       *ShellEscapeConfig
	pendingShellNotes []string
	ws                *workspace.Workspace
	redactor          *redact.Redactor

	// transcript
	entries       []entry
	committed     int // entries[:committed] are printed to the terminal's scrollback
	printedLines  int // display lines printed so far, for the header-to-input gap
	headerPrinted bool
	cur           *strings.Builder // the reply streaming in this turn

	// the running turn & Wave 1C steering / queue / /btw / notify / statusline (TUI-25..29)
	running          bool
	cancel           context.CancelFunc
	evCh             <-chan SessionEvent
	turnStart        time.Time
	step             string
	turnUsage        bool
	approval         *approvalState
	promptQueue      *runtime.PromptQueue
	btwRunning       bool
	btwCancel        context.CancelFunc
	btwCh            <-chan SessionEvent
	btwQuestion      string
	btwBuf           *strings.Builder
	notifier         Notifier
	statuslineCfg    *StatuslineExecConfig
	statuslineCustom string
	gitBranch        string
	copyOpts         CopyOptions
	// autoApprove is "yes, and don't ask again this session" — never for a
	// destructive command, and cleared on any mode change or session switch.
	autoApprove bool
	// clearBoundary is the index of the first entry of the current
	// conversation: entries before it belong to a cleared or switched-away
	// session and are invisible to /copy.
	clearBoundary int

	// usage shelves (TUI-7) & AUTH-15/16/16a funding/quota report
	usageReport      *usage.Report
	sessionTokens    int
	sessionCost      float64
	priced           bool
	fast             bool
	contextPct       int
	lastInputTokens  int
	lastCachedTokens int
	retrySeq         int

	// extension, MCP, diff & Wave 3 surfaces (§15.2, MCP-4, EXT-10, GIT-6, MM-1, TUI-30..32)
	ext               ExtensionManager
	extSnap           ExtensionSnapshot
	extStatus         string
	mcpMgr            MCPManager
	mcpPanel          *MCPPanel
	diffView          *DiffView
	initialPrompt     string
	mediaTray         *MediaTray
	queuedMedia       map[int][]MediaAttachment
	mediaRunner       func(ctx context.Context, prompt string, attachments []MediaAttachment) <-chan SessionEvent
	voice             VoiceTranscriber
	voiceRecording    bool
	bgMgr             BgSessionManager
	agentsStore       AgentsDashStore
	agentsDash        *AgentsDash
	vim               *VimController
	keyModePersist    func(string) error
	suggestions       *SuggestionController
	lastUserPrompt    string
	lastAssistantText string
	turnRanDiff       bool
	turnTestsFailed   bool
	turnTestsPassed   bool
	turnCreatedPlan   bool
}

// Option configures the model.
type Option func(*Model)

// WithUsageReport attaches a live usage/quota report (AUTH-15/16/16a) so /usage
// renders honest billing-link + quota status and paid-tool slash commands gate
// free-tier accounts cleanly.
func WithUsageReport(r usage.Report) Option {
	return func(m *Model) {
		cp := r
		if cp.BillingLink == "" {
			cp.BillingLink = usage.BillingURL
		}
		m.usageReport = &cp
	}
}

// WithRunner wires the loop runner that a turn is dispatched to.
func WithRunner(r Runner) Option { return func(m *Model) { m.runner = r } }

// WithContext sets the header data (model, mode, working directory).
func WithContext(model, mode, dir string) Option {
	return func(m *Model) { m.model, m.mode, m.cwd = model, mode, dir }
}

// WithKeyEntry wires api-key capture: on a first run with no credential the
// screen asks for a Gemini key, and /login asks at any time; the sink stores it
// in the keychain and returns a wired runner.
func WithKeyEntry(sink func(key string) (Runner, error)) Option {
	return func(m *Model) { m.keySink = sink }
}

// WithTurnKeyEntry wires api-key capture returning a full TurnController so
// first-run key capture and `/login` key rotation preserve mid-turn steering
// and `/btw` side queries while swapping the active credentials cleanly.
func WithTurnKeyEntry(sink func(key string) (TurnController, error)) Option {
	return func(m *Model) { m.keyTurnSink = sink }
}

func (m Model) needKey() bool {
	return m.runner == nil && m.turnCtrl == nil && (m.keySink != nil || m.keyTurnSink != nil)
}
func (m Model) showKeyEntry() bool { return m.needKey() || m.capturingKey }

// WithCommandInfo wires the provider that answers data-backed slash commands
// (/usage, /cost, /account, /mcp, /policy) with text to show.
func WithCommandInfo(info func(name, arg string) (string, bool)) Option {
	return func(m *Model) { m.info = info }
}

// MarkdownCommand is a user- or plugin-defined slash command whose body is sent
// to the model when the command is run (EXT-8).
type MarkdownCommand struct {
	Description string
	Body        string
}

// WithCommands registers Markdown slash commands, keyed by their name including
// the leading slash (EXT-8). Running one sends its body to the model.
func WithCommands(cmds map[string]MarkdownCommand) Option {
	return func(m *Model) { m.mdCommands = cmds }
}

// WithResume sets the startup offer shown when a resumable session exists for
// this directory (TUI-15); "" shows nothing. Running /resume continues it.
func WithResume(note string) Option {
	return func(m *Model) { m.resumeNote = note }
}

// WithThemeMode selects the light or dark palette (TUI-3: auto|light|dark).
// Uses zero-latency COLORFGBG detection for auto so PERF-2 launch stays fast.
func WithThemeMode(mode theme.Mode) Option {
	return func(m *Model) {
		m.themeMode = mode
		resolved := theme.ResolveMode(mode)
		lipgloss.SetHasDarkBackground(resolved != theme.ModeLight)
		m.st = theme.NewStylesForMode(m.caps, resolved)
		m.ta = newInput(m.st)
	}
}

// WithThemePersist wires an optional callback invoked by `/theme` to save the
// user's theme preference.
func WithThemePersist(fn func(mode string) error) Option {
	return func(m *Model) { m.themePersist = fn }
}

// WithSessionManager wires the Phase 0 SessionManager backing `/rename`,
// `/resume`, `/fork`, `/export`, `/context`, and `/clear` (SESS-7..10).
func WithSessionManager(mgr SessionManager) Option {
	return func(m *Model) {
		m.sessions = mgr
		if mgr != nil {
			if t := strings.TrimSpace(mgr.Title()); t != "" {
				m.sessionTitle = t
			}
		}
	}
}

// WithSessionTitle pre-populates the active session title on launch (e.g., when
// resuming a named session via `gty -r` or `gty -c`, SESS-8/SESS-9).
func WithSessionTitle(title string) Option {
	return func(m *Model) {
		if t := strings.TrimSpace(title); t != "" {
			m.sessionTitle = t
		}
	}
}

// WithFastRouting sets the initial `/fast` low-latency routing toggle so `/cost`
// pricing status matches the effective routed model from startup (MODEL-14).
func WithFastRouting(enabled bool) Option {
	return func(m *Model) { m.fast = enabled }
}

// WithWindowTitle enables OSC 0/2 terminal window title updates on launch,
// rename, resume, and exit cleanup (SESS-8, `ui.set_window_title`).
func WithWindowTitle(enabled bool, repo string) Option {
	return func(m *Model) {
		m.setWindowTitle = enabled
		m.repoName = repo
	}
}

// WithCompletionProvider wires cursor-aware `/` (commands + multi-skill) and
// `@`/`@@` workspace file completion (TUI-20, TUI-21).
func WithCompletionProvider(p CompletionProvider) Option {
	return func(m *Model) { m.completion = p }
}

// WithPromptHistory wires persisted redacted prompt history and Ctrl+R reverse
// search backed by path (TUI-23).
func WithPromptHistory(path string, redactor *redact.Redactor) Option {
	return func(m *Model) {
		if redactor != nil {
			m.redactor = redactor
		}
		if h, err := LoadPromptHistory(path, redactor); err == nil {
			m.promptHistory = h
		} else {
			m.promptHistory = NewPromptHistory(path, redactor)
		}
	}
}

// WithShellEscape configures `!cmd` / `!!cmd` sandboxed shell escapes (TUI-22).
func WithShellEscape(cfg ShellEscapeConfig) Option {
	return func(m *Model) {
		c := cfg
		m.shellEscape = &c
		if c.Redactor != nil && m.redactor == nil {
			m.redactor = c.Redactor
		}
	}
}

// WithTurnController wires mid-turn steering (`Alt+Enter` / `/steer`) and
// isolated read-only `/btw` side queries (TUI-25, TUI-26). When non-nil, it
// also sets the primary turn runner to tc.Start.
func WithTurnController(tc TurnController) Option {
	return func(m *Model) {
		m.turnCtrl = tc
		if tc != nil {
			m.runner = tc.Start
		}
	}
}

// WithPromptQueue wires the FIFO follow-up prompt queue (TUI-25).
func WithPromptQueue(q *runtime.PromptQueue) Option {
	return func(m *Model) { m.promptQueue = q }
}

// WithNotifier wires terminal and desktop completion/approval alerts (TUI-27).
func WithNotifier(n Notifier) Option {
	return func(m *Model) { m.notifier = n }
}

// WithStatusline configures optional sandboxed `ui.statusline_command` execution (TUI-28).
func WithStatusline(cfg StatuslineExecConfig) Option {
	return func(m *Model) {
		c := cfg
		m.statuslineCfg = &c
	}
}

// WithGitBranch sets the workspace git branch displayed in the persistent statusline.
func WithGitBranch(branch string) Option {
	return func(m *Model) { m.gitBranch = branch }
}

// WithMCPManager wires the interactive `/mcp` management modal (MCP-4).
func WithMCPManager(mgr MCPManager) Option {
	return func(m *Model) { m.mcpMgr = mgr }
}

// WithInitialPrompt pre-seeds an initial prompt submitted automatically when
// the interactive TUI starts (`gty "<prompt>"` or `gty -i "<prompt>"`, CLI-9).
func WithInitialPrompt(prompt string) Option {
	return func(m *Model) { m.initialPrompt = strings.TrimSpace(prompt) }
}

// WithCopyOptions overrides clipboard transport options for `/copy` (TUI-29).
func WithCopyOptions(opts CopyOptions) Option {
	return func(m *Model) { m.copyOpts = opts }
}

// WithMediaPasteConfig configures the composer's inline multimodal attachment
// tray (MM-1: PNG/JPEG/WebP/PDF paste, drop, and on-demand Ctrl+V clipboard).
func WithMediaPasteConfig(cfg MediaPasteConfig) Option {
	return func(m *Model) { m.mediaTray = NewMediaTray(cfg) }
}

// WithMediaRunner wires a turn runner that accepts validated multimodal
// attachments alongside the user prompt text (MM-1).
func WithMediaRunner(fn func(ctx context.Context, prompt string, attachments []MediaAttachment) <-chan SessionEvent) Option {
	return func(m *Model) { m.mediaRunner = fn }
}

// WithVoiceTranscriber wires the opt-in push-to-talk and audio-file voice
// transcriber backing `/voice` and `F5` (TUI-30).
func WithVoiceTranscriber(v VoiceTranscriber) Option {
	return func(m *Model) { m.voice = v }
}

// WithBgSessionManager wires the opt-in background session manager for the
// `/agents` dashboard and `←` quick toggle (TUI-31).
func WithBgSessionManager(mgr BgSessionManager) Option {
	return func(m *Model) { m.bgMgr = mgr }
}

// WithAgentsDashStore wires the active/settled sessions and subagent store for
// the `/agents` dashboard and `←` quick toggle (TUI-31).
func WithAgentsDashStore(store AgentsDashStore) Option {
	return func(m *Model) { m.agentsStore = store }
}

// WithKeyMode configures composer editing keybindings (`ui.key_mode`:
// "default" or "vim") and an optional callback persisting `/vim` changes (TUI-32).
func WithKeyMode(mode string, persist func(string) error) Option {
	return func(m *Model) {
		m.vim = NewVimController(strings.EqualFold(strings.TrimSpace(mode), "vim"))
		m.keyModePersist = persist
	}
}

// WithPromptSuggestions wires opt-in post-turn ghost-text next-prompt
// suggestions (`ui.prompt_suggestions`, strictly OFF by default, TUI-32).
func WithPromptSuggestions(ctrl *SuggestionController) Option {
	return func(m *Model) { m.suggestions = ctrl }
}

// modeCycle is the order shift+tab and /mode step through (TUI-11).
var modeCycle = []string{"ask", "accept-edits", "auto", "plan"}

// WithModeControl wires permission-mode switching.
func WithModeControl(cur string, set func(string)) Option {
	return func(m *Model) {
		if cur != "" {
			m.mode = cur
		}
		m.modeSet = set
	}
}

// setMode applies a permission mode (TUI-11) and clears any "don't ask again"
// grant, so a mode change re-establishes the gate.
func (m Model) setMode(mode string) Model {
	m.mode = mode
	m.autoApprove = false
	if m.modeSet != nil {
		m.modeSet(mode)
	}
	return m // the chip on the input's border shows the mode
}

func (m Model) cycleMode() Model {
	i := 0
	for j, md := range modeCycle {
		if md == m.mode {
			i = j
			break
		}
	}
	return m.setMode(modeCycle[(i+1)%len(modeCycle)])
}

func validMode(s string) bool {
	for _, md := range modeCycle {
		if md == s {
			return true
		}
	}
	return false
}

// WithRewind wires /rewind (EDIT-10, SESS-3).
func WithRewind(fn func() (string, error)) Option {
	return func(m *Model) { m.rewind = fn }
}

// WithClear wires /clear so it resets conversation history, rewind marks,
// edit tracker, plan, and session state cleanly (SESS-7).
func WithClear(fn func() error) Option {
	return func(m *Model) { m.clear = fn }
}

// ModelChoice is a model offered by the /model picker.
type ModelChoice struct {
	ID     string
	Detail string
}

// WithModelControl wires /model.
func WithModelControl(choices []ModelChoice, set func(string)) Option {
	return func(m *Model) { m.models, m.modelSet = choices, set }
}

// WithThinkControl wires /think.
func WithThinkControl(levels func(model string) []string, set func(string)) Option {
	return func(m *Model) { m.thinkLevels, m.thinkSet = levels, set }
}

func isModelPriced(id string) bool {
	id = strings.TrimSpace(id)
	if id == "" {
		return false
	}
	_, ok := model.NewRegistry().Get(id)
	return ok
}

func (m Model) activeModelForPricing() string {
	if m.fast {
		return model.SelectFastModel(m.model, model.NewRegistry())
	}
	return m.model
}

func (m Model) setModel(id string) Model {
	m.model = id
	m.priced = isModelPriced(m.activeModelForPricing())
	if m.modelSet != nil {
		m.modelSet(id)
	}
	m.note("model: " + id)
	return m
}

func (m Model) setThink(level string) Model {
	m.think = level
	if m.thinkSet != nil {
		m.thinkSet(level)
	}
	if level == "" {
		m.note("thinking: the model's default")
	} else {
		m.note("thinking: " + level)
	}
	return m
}

// New builds the root model. The launch animation is skipped when asked, or when
// the terminal has no colour (the glow needs colour to read).
func New(noSplash bool, opts ...Option) Model {
	// Gravity uses explicit sRGB palette colours (theme.go) and overrides all
	// textarea adaptive styles; declare dark background up front so lipgloss /
	// termenv does not stall ~130 ms probing OSC 11 before the first frame (PERF-1).
	lipgloss.SetHasDarkBackground(true)
	caps := theme.Detect()
	st := theme.NewStyles(caps)
	skipSplash := noSplash || caps.NoColor
	var anim *splash.Anim
	if !skipSplash {
		anim = splash.New(splashW, splashH)
	}
	m := Model{
		caps:          caps,
		st:            st,
		themeMode:     theme.ModeAuto,
		noSplash:      skipSplash,
		anim:          anim,
		md:            newMDCache(),
		cur:           &strings.Builder{},
		btwBuf:        &strings.Builder{},
		ta:            newInput(st),
		popup:         NewCompletionPopup(),
		reverseSearch: NewReverseSearch(),
		toasts:        NewToastStack(),
		promptQueue:   runtime.NewPromptQueue(),
		phase:         phaseFirstRun,
	}
	for _, o := range opts {
		o(&m)
	}
	m.priced = isModelPriced(m.activeModelForPricing())
	if m.cwd != "" {
		if m.repoName == "" {
			m.repoName = filepath.Base(m.cwd)
		}
		if ws, err := workspace.New(m.cwd); err == nil {
			m.ws = ws
		}
	}
	if m.mediaTray == nil {
		m.mediaTray = NewMediaTray(MediaPasteConfig{WorkspaceRoot: m.cwd})
	}
	if m.vim == nil {
		m.vim = NewVimController(false)
	}
	if m.resumeNote != "" {
		m.note(m.resumeNote) // TUI-15: the resume offer sits above the input on launch
	}
	m.layoutInput()
	return m
}

func (m Model) Init() tea.Cmd {
	var cmds []tea.Cmd
	if !m.noSplash {
		cmds = append(cmds, tick())
	}
	if wt := WindowTitleCmd(m.setWindowTitle, m.currentSessionTitle(), m.repoName); wt != nil {
		cmds = append(cmds, wt)
	}
	if sc := m.refreshStatuslineCmd(); sc != nil {
		cmds = append(cmds, sc)
	}
	if m.initialPrompt != "" && !m.showKeyEntry() {
		p := m.initialPrompt
		cmds = append(cmds, func() tea.Msg { return initialPromptMsg{text: p} })
	}
	if len(cmds) == 0 {
		return nil
	}
	if len(cmds) == 1 {
		return cmds[0]
	}
	return tea.Batch(cmds...)
}

func (m Model) currentSessionTitle() string {
	if strings.TrimSpace(m.sessionTitle) != "" {
		return m.sessionTitle
	}
	if m.sessions != nil {
		return m.sessions.Title()
	}
	return ""
}

func (m Model) quitCmd() tea.Cmd {
	// Cancel any in-flight turn or /btw side query so neither outlives the UI.
	if m.cancel != nil {
		m.cancel()
	}
	if m.btwCancel != nil {
		m.btwCancel()
	}
	if m.suggestions != nil {
		m.suggestions.Close()
	}
	if ptt, ok := m.voice.(voicePushToTalk); ok && ptt.Recording() {
		ptt.Cancel()
	}
	if !m.setWindowTitle {
		return tea.Quit
	}
	return tea.Sequence(ClearWindowTitleCmd(true), tea.Quit)
}

func (m Model) statuslineState() StatuslineState {
	sid := ""
	if m.sessions != nil {
		sid = m.sessions.CurrentID()
	}
	qlen := 0
	if m.promptQueue != nil {
		qlen = m.promptQueue.Len()
	}
	return StatuslineState{
		Model:         m.model,
		Thinking:      m.think,
		Mode:          m.mode,
		Branch:        m.gitBranch,
		SessionTitle:  m.currentSessionTitle(),
		SessionID:     sid,
		WorkDir:       m.cwd,
		ContextPct:    m.contextPct,
		SessionTokens: m.sessionTokens,
		SessionCost:   m.sessionCost,
		Priced:        m.priced,
		Running:       m.running,
		QueuedCount:   qlen,
	}
}

func (m Model) refreshStatuslineCmd() tea.Cmd {
	if m.statuslineCfg == nil || strings.TrimSpace(m.statuslineCfg.Command) == "" {
		return nil
	}
	cfg := *m.statuslineCfg
	state := m.statuslineState()
	return func() tea.Msg {
		out, err := RunStatuslineCommand(context.Background(), cfg, state)
		return statuslineResultMsg{out: out, err: err}
	}
}

func (m Model) notifyCmd(kind NotifyKind, elapsed time.Duration, title, body string) tea.Cmd {
	if m.notifier == nil {
		return nil
	}
	n := m.notifier
	return func() tea.Msg {
		if an, ok := n.(*AlertNotifier); ok {
			an.NotifyIfElapsed(kind, elapsed, title, body)
		} else {
			n.Notify(kind, title, body)
		}
		return nil
	}
}

func tick() tea.Cmd {
	return tea.Tick(time.Second/fps, func(time.Time) tea.Msg { return tickMsg{} })
}

func secTick() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return secTickMsg{} })
}

// note appends a dim informational line to the transcript.
func (m *Model) note(s string) {
	m.entries = append(m.entries, entry{kind: entNote, text: s, block: strings.Contains(s, "\n")})
}

// layoutInput sizes the textarea to the box's inner width and the rows its
// value needs.
func (m *Model) layoutInput() {
	inner := m.width() - 4
	if inner < 8 {
		inner = 8
	}
	m.ta.SetWidth(inner)
	m.ta.SetHeight(inputRows(m.ta.Value(), inner))
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		widthChanged := m.w != 0 && msg.Width != m.w
		m.w, m.h = msg.Width, msg.Height
		m.layoutInput()
		var cmds []tea.Cmd
		if m.phase == phaseMCP && m.mcpPanel != nil {
			if _, c := m.mcpPanel.Update(msg); c != nil {
				cmds = append(cmds, c)
			}
		}
		if m.phase == phaseResumePicker && m.resumePicker != nil {
			rp, c := m.resumePicker.Update(msg)
			updated := rp.(ResumePicker)
			m.resumePicker = &updated
			if c != nil {
				cmds = append(cmds, c)
			}
		}
		if m.phase == phaseForkPicker && m.forkPicker != nil {
			fp, c := m.forkPicker.Update(msg)
			updated := fp.(ForkTurnPicker)
			m.forkPicker = &updated
			if c != nil {
				cmds = append(cmds, c)
			}
		}
		if m.phase == phaseDiff && m.diffView != nil {
			dv, c := m.diffView.Update(msg)
			updated := dv.(DiffView)
			m.diffView = &updated
			if c != nil {
				cmds = append(cmds, c)
			}
		}
		if m.phase == phaseAgentsDash && m.agentsDash != nil {
			ad, c := m.agentsDash.Update(msg)
			updated := ad.(AgentsDash)
			m.agentsDash = &updated
			if c != nil {
				cmds = append(cmds, c)
			}
		}
		var reflowCmd tea.Cmd
		if widthChanged && m.headerPrinted {
			reflowCmd = m.reflow()
		}
		m, flushPrint := m.flushEntries()
		if reflowCmd != nil && flushPrint != nil {
			cmds = append(cmds, tea.Sequence(reflowCmd, flushPrint))
		} else {
			cmds = append(cmds, reflowCmd, flushPrint)
		}
		return m, batchNonNil(cmds...)
	case tea.FocusMsg:
		if m.notifier != nil {
			m.notifier.SetFocused(true)
		}
		return m, nil
	case tea.BlurMsg:
		if m.notifier != nil {
			m.notifier.SetFocused(false)
		}
		return m, nil
	case tea.MouseMsg:
		if m.popup != nil && m.popup.Active() {
			if m.handlePopupMouse(msg) {
				m.layoutInput()
			}
		}
		return m, nil
	case ToastExpireMsg:
		if m.toasts != nil {
			m.toasts.Update(msg)
		}
		return m, nil
	case EditorFinishedMsg:
		if msg.Err != nil {
			if m.toasts != nil {
				_, cmd := m.toasts.Error(msg.Err.Error())
				return m, cmd
			}
			m.note("editor failed: " + msg.Err.Error())
			return m, nil
		}
		if msg.Changed {
			m.ta.SetValue(msg.Content)
			m.ta.CursorEnd()
			m.layoutInput()
			m.refreshPalette()
			if m.toasts != nil {
				_, cmd := m.toasts.Success("draft updated from editor")
				return m, cmd
			}
		} else if m.toasts != nil {
			_, cmd := m.toasts.Info("editor closed without changes")
			return m, cmd
		}
		return m, nil
	case shellEscapeDoneMsg:
		if msg.err != nil {
			m.note("shell escape failed: " + msg.err.Error())
			var tcmd tea.Cmd
			if m.toasts != nil {
				_, tcmd = m.toasts.Error(msg.err.Error())
			}
			return m.flush(tcmd)
		}
		m.entries = append(m.entries, entry{kind: entNote, text: msg.res.Receipt, block: true})
		var tcmd tea.Cmd
		if msg.res.ContextNote != "" {
			m.pendingShellNotes = append(m.pendingShellNotes, msg.res.ContextNote)
			if m.toasts != nil {
				_, tcmd = m.toasts.Info("shell output queued for next turn")
			}
		}
		return m.flush(tcmd)
	case copyDoneMsg:
		if msg.err != nil {
			m.note("copy failed: " + msg.err.Error())
			if m.toasts != nil {
				_, tcmd := m.toasts.Error(msg.err.Error())
				return m.flush(tcmd)
			}
			return m.flush(nil)
		}
		copied := fmt.Sprintf("copied last reply (%d bytes via %s)", msg.bytes, msg.method)
		m.note(copied)
		if m.toasts != nil {
			_, tcmd := m.toasts.Success(copied)
			return m.flush(tcmd)
		}
		return m.flush(nil)
	case statuslineResultMsg:
		if msg.err == nil {
			m.statuslineCustom = msg.out
		}
		return m, nil
	case extOpDoneMsg:
		m.extStatus = msg.status
		if msg.hasDoctor {
			m.extSnap.doctor = msg.doctor
			m.extSnap.doctorLoaded = true
		}
		if m.ext != nil {
			m.refreshExt(msg.reloadDoctor)
		}
		return m, nil
	case MCPPanelCloseMsg:
		m.phase = phaseFirstRun
		m.mcpPanel = nil
		return m, nil
	case ResumePickedMsg:
		m.phase = phaseFirstRun
		m.resumePicker = nil
		if m.sessions == nil {
			return m, nil
		}
		if m.running {
			m.note("cannot resume while a turn is running — press esc to stop it first")
			return m.flush(nil)
		}
		note, err := m.sessions.Resume(msg.Session.ID)
		if err != nil {
			m.note("resume failed: " + err.Error())
			return m.flush(nil)
		}
		drain := m.resetForSessionSwitch()
		m.sessionTitle = m.sessions.Title()
		m.priced = isModelPriced(m.activeModelForPricing())
		m.note(note)
		return m.flush(batchNonNil(drain, WindowTitleCmd(m.setWindowTitle, m.sessionTitle, m.repoName)))
	case ResumeCancelledMsg:
		m.phase = phaseFirstRun
		m.resumePicker = nil
		return m, nil
	case ForkTurnPickedMsg:
		m.phase = phaseFirstRun
		m.forkPicker = nil
		name := m.forkPendingName
		m.forkPendingName = ""
		if m.sessions == nil {
			return m, nil
		}
		note, err := m.sessions.Fork(msg.Turn.Turn, name)
		if err != nil {
			m.note("fork failed: " + err.Error())
		} else {
			m.note(note)
		}
		return m.flush(nil)
	case ForkTurnCancelledMsg:
		m.phase = phaseFirstRun
		m.forkPicker = nil
		m.forkPendingName = ""
		return m, nil
	case diffLoadedMsg:
		if msg.err != nil {
			m.note("diff failed: " + msg.err.Error())
			return m.flush(nil)
		}
		if m.phase != phaseFirstRun {
			return m, nil
		}
		dv := NewDiffView(
			msg.snap,
			WithDiffSize(m.width(), m.h),
			WithDiffTheme(m.caps, m.themeMode),
		)
		m.turnRanDiff = true
		m.diffView = &dv
		m.phase = phaseDiff
		return m, m.diffView.Init()
	case DiffClosedMsg:
		m.phase = phaseFirstRun
		m.diffView = nil
		return m, nil
	case DiffCommitDraftMsg:
		// GIT-1, GIT-6: pressing `c` in /diff sends a draft-only prompt to the
		// model and NEVER runs `git commit` automatically.
		m.phase = phaseFirstRun
		m.diffView = nil
		if strings.TrimSpace(msg.Prompt) == "" {
			return m, nil
		}
		mm, cmd := m.submitOrQueuePrompt(msg.Prompt)
		return mm.flush(cmd)
	case AgentsDashClosedMsg:
		m.phase = phaseFirstRun
		m.agentsDash = nil
		return m, nil
	case AgentsDashOpenMsg:
		m.phase = phaseFirstRun
		m.agentsDash = nil
		if msg.Item.Detached && m.bgMgr != nil {
			bgMgr := m.bgMgr
			id := msg.Item.ID
			return m, func() tea.Msg {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				note, err := bgMgr.Attach(ctx, id)
				return bgAttachDoneMsg{id: id, note: note, err: err}
			}
		}
		if m.sessions != nil && strings.TrimSpace(msg.Item.ID) != "" {
			if m.running {
				m.note("cannot open a session while a turn is running — press esc to stop it first")
				return m.flush(nil)
			}
			note, err := m.sessions.Resume(msg.Item.ID)
			if err != nil {
				m.note("resume failed: " + err.Error())
				return m.flush(nil)
			}
			drain := m.resetForSessionSwitch()
			m.sessionTitle = m.sessions.Title()
			m.priced = isModelPriced(m.activeModelForPricing())
			m.note(note)
			return m.flush(batchNonNil(drain, WindowTitleCmd(m.setWindowTitle, m.sessionTitle, m.repoName)))
		}
		return m, nil
	case bgAttachDoneMsg:
		if msg.err != nil {
			m.note("attach failed: " + msg.err.Error())
		} else {
			m.note(msg.note + " — run `gty attach " + msg.id + "` in a terminal to stream interactively")
		}
		return m.flush(nil)
	case AgentsDashStoppedMsg:
		if strings.TrimSpace(msg.ID) != "" {
			m.note("stopped background session " + msg.ID)
			if m.toasts != nil {
				_, tcmd := m.toasts.Info("stopped " + msg.ID)
				return m.flush(tcmd)
			}
		}
		return m.flush(nil)
	case PromptSuggestionMsg:
		if m.suggestions != nil {
			m.suggestions.Update(msg)
		}
		return m, nil
	case voiceTranscribedMsg:
		m.voiceRecording = false
		if msg.err != nil {
			m.note("voice: " + msg.err.Error())
			if m.toasts != nil {
				_, tcmd := m.toasts.Error(msg.err.Error())
				return m.flush(tcmd)
			}
			return m.flush(nil)
		}
		transcript := strings.TrimSpace(msg.text)
		if transcript == "" {
			m.note("voice: no speech detected")
			return m.flush(nil)
		}
		cur := m.ta.Value()
		if cur != "" && !strings.HasSuffix(cur, " ") && !strings.HasSuffix(cur, "\n") {
			cur += " "
		}
		m.ta.SetValue(cur + transcript)
		m.ta.CursorEnd()
		m.layoutInput()
		m.refreshPalette()
		if m.toasts != nil {
			_, tcmd := m.toasts.Success("transcribed voice input")
			return m.flush(tcmd)
		}
		return m.flush(nil)
	case mediaClipboardMsg:
		if msg.err != nil {
			m.note("paste media: " + msg.err.Error())
			if m.toasts != nil {
				_, tcmd := m.toasts.Warn(msg.err.Error())
				return m.flush(tcmd)
			}
			return m.flush(nil)
		}
		if m.mediaTray == nil {
			return m.flush(nil)
		}
		att, err := m.mediaTray.AddBytes(msg.data, "clipboard")
		if err != nil {
			m.note("paste media: " + err.Error())
			if m.toasts != nil {
				_, tcmd := m.toasts.Warn(err.Error())
				return m.flush(tcmd)
			}
			return m.flush(nil)
		}
		if m.toasts != nil {
			_, tcmd := m.toasts.Success("attached " + att.Label)
			return m.flush(tcmd)
		}
		return m.flush(nil)
	case initialPromptMsg:
		m.initialPrompt = ""
		if strings.TrimSpace(msg.text) == "" || m.showKeyEntry() {
			return m, nil
		}
		mm, cmd := m.runPrompt(msg.text)
		return mm.flush(cmd)
	case btwEventMsg:
		if msg.ch != m.btwCh {
			// A side query abandoned by /clear or a session switch: keep
			// draining it so its goroutine can exit, but never render it.
			return m, drainEvents(msg.ch)
		}
		mm, cmd := m.handleBtwEvent(msg.ev)
		return mm.flush(cmd)
	case btwClosedMsg:
		if msg.ch == m.btwCh && m.btwRunning {
			m.finishBtw("")
		}
		return m.flush(nil)
	case tea.KeyMsg:
		mm, cmd := m.handleKey(msg)
		mm.layoutInput()
		return mm.flush(cmd)
	case tickMsg:
		if m.noSplash || m.anim.Done(m.frame) {
			return m, nil
		}
		m.frame++
		return m, tick()
	case secTickMsg:
		if m.running {
			return m, secTick()
		}
		return m, nil
	case retryWaitDoneMsg:
		if m.running && m.step == "waiting to retry" && msg.seq == m.retrySeq {
			m.step = "thinking"
		}
		return m, nil
	case SessionEvent:
		mm, cmd := m.handleEvent(msg)
		return mm.flush(cmd)
	case turnClosedMsg:
		if m.running {
			m.finishText()
			m.endTurn()
		}
		return m.flush(nil)
	}
	if m.phase == phaseMCP && m.mcpPanel != nil {
		_, cmd := m.mcpPanel.Update(msg)
		return m, cmd
	}
	if m.phase == phaseAgentsDash && m.agentsDash != nil {
		ad, cmd := m.agentsDash.Update(msg)
		updated := ad.(AgentsDash)
		m.agentsDash = &updated
		if m.agentsDash.Closed() {
			m.phase = phaseFirstRun
			m.agentsDash = nil
		}
		return m, cmd
	}
	return m, nil
}

func batchNonNil(cmds ...tea.Cmd) tea.Cmd {
	var out []tea.Cmd
	for _, c := range cmds {
		if c != nil {
			out = append(out, c)
		}
	}
	switch len(out) {
	case 0:
		return nil
	case 1:
		return out[0]
	default:
		return tea.Batch(out...)
	}
}

func (m Model) handleKey(msg tea.KeyMsg) (Model, tea.Cmd) {
	// Support raw DECSET 1004 focus sequences delivered as key runes on terminals
	// or harnesses that do not translate them to tea.FocusMsg/tea.BlurMsg.
	if msg.Type == tea.KeyRunes && len(msg.Runes) > 0 {
		if focused, ok := ParseFocusEvent(string(msg.Runes)); ok {
			if m.notifier != nil {
				m.notifier.SetFocused(focused)
			}
			return m, nil
		}
	}
	if msg.Type == tea.KeyCtrlC {
		// EvApproval paused the event pump until the user answers; declining
		// here must restart it on every branch that keeps the TUI running,
		// or the turn wedges with backend events unread on evCh.
		var resumeCmd tea.Cmd
		if m.approval != nil {
			m.approval.ev.Reply <- Decline
			m.approval = nil
			if m.evCh != nil {
				resumeCmd = waitForEvent(m.evCh)
			}
		}
		switch {
		case m.voiceRecording:
			if ptt, ok := m.voice.(voicePushToTalk); ok {
				ptt.Cancel()
			}
			m.voiceRecording = false
			m.note("voice recording cancelled")
			return m, resumeCmd
		case m.phase == phasePlugins || m.phase == phaseMCP || m.phase == phaseResumePicker || m.phase == phaseForkPicker || m.phase == phaseDiff || m.phase == phaseAgentsDash:
			m.phase = phaseFirstRun
			m.mcpPanel = nil
			m.resumePicker = nil
			m.forkPicker = nil
			m.diffView = nil
			m.agentsDash = nil
			m.forkPendingName = ""
			return m, resumeCmd
		case m.reverseSearch != nil && m.reverseSearch.Active():
			_, orig := m.reverseSearch.HandleKey(tea.KeyMsg{Type: tea.KeyEsc})
			m.ta.SetValue(orig)
			m.ta.CursorEnd()
			return m, resumeCmd
		case m.running && m.cancel != nil: // ctrl+c stops a running turn
			m.cancel()
			return m, resumeCmd
		case m.ta.Value() != "" || (m.mediaTray != nil && m.mediaTray.Count() > 0): // then clears the input & media tray
			m.ta.Reset()
			m.pastes = nil
			if m.mediaTray != nil {
				m.mediaTray.Clear()
			}
			m.palette = nil
			if m.popup != nil {
				m.popup.Close()
			}
			return m, resumeCmd
		}
		return m, m.quitCmd() // and on an empty idle input, quits
	}
	if m.approval != nil {
		return m.handleApprovalKey(msg)
	}
	if m.phase == phasePlugins {
		mm, cmd := m.handlePluginsKey(msg)
		return mm.(Model), cmd
	}
	if m.phase == phaseMCP && m.mcpPanel != nil {
		_, cmd := m.mcpPanel.Update(msg)
		if m.mcpPanel.Closed() {
			m.phase = phaseFirstRun
			m.mcpPanel = nil
		}
		return m, cmd
	}
	if m.phase == phaseResumePicker && m.resumePicker != nil {
		rp, cmd := m.resumePicker.Update(msg)
		updated := rp.(ResumePicker)
		m.resumePicker = &updated
		return m, cmd
	}
	if m.phase == phaseForkPicker && m.forkPicker != nil {
		fp, cmd := m.forkPicker.Update(msg)
		updated := fp.(ForkTurnPicker)
		m.forkPicker = &updated
		return m, cmd
	}
	if m.phase == phaseDiff && m.diffView != nil {
		dv, cmd := m.diffView.Update(msg)
		updated := dv.(DiffView)
		m.diffView = &updated
		return m, cmd
	}
	if m.phase == phaseAgentsDash && m.agentsDash != nil {
		ad, cmd := m.agentsDash.Update(msg)
		updated := ad.(AgentsDash)
		m.agentsDash = &updated
		if m.agentsDash.Closed() {
			m.phase = phaseFirstRun
			m.agentsDash = nil
		}
		return m, cmd
	}
	if m.picker != nil {
		mm, cmd := m.handlePickerKey(msg)
		return mm.(Model), cmd
	}
	if m.reverseSearch != nil && m.reverseSearch.Active() {
		act, text := m.reverseSearch.HandleKey(msg)
		if act == ReverseSearchAccept || act == ReverseSearchCancel {
			m.ta.SetValue(text)
			m.ta.CursorEnd()
			m.refreshPalette()
		}
		return m, nil
	}
	if msg.Type == tea.KeyF5 && !m.showKeyEntry() {
		mm, cmd := m.toggleVoice()
		return mm.(Model), cmd
	}
	if msg.Type == tea.KeyCtrlV && !m.showKeyEntry() && m.mediaTray != nil {
		cfg := m.mediaTray.Config()
		return m, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			data, _, err := ReadClipboardImage(ctx, cfg)
			return mediaClipboardMsg{data: data, err: err}
		}
	}
	if msg.Type == tea.KeyCtrlR && !m.showKeyEntry() {
		if m.vim != nil && m.vim.Enabled() && m.vim.Mode() == VimModeNormal {
			res := m.vim.HandleKey(msg, &m.ta)
			if res.Consumed {
				m.refreshPalette()
				return m, nil
			}
		}
		if m.popup != nil {
			m.popup.Close()
		}
		m.palette = nil
		m.reverseSearch.Open(m.effectiveHistory(), m.ta.Value())
		return m, nil
	}
	if msg.Type == tea.KeyCtrlG && !m.showKeyEntry() {
		if m.popup != nil {
			m.popup.Close()
		}
		m.palette = nil
		cmd, err := OpenInEditorCmd(m.ta.Value())
		if err != nil {
			if m.toasts != nil {
				_, tcmd := m.toasts.Warn(err.Error())
				return m, tcmd
			}
			m.note(err.Error())
			return m, nil
		}
		return m, cmd
	}
	// Opt-in ghost-text prompt suggestions (TUI-32): Tab or Right accepts on an
	// empty idle composer; any other key dismisses immediately so typing is never
	// obstructed. Strictly inactive when disabled (default).
	popupOpen := (m.popup != nil && m.popup.Active()) || len(m.palette) > 0
	if !m.showKeyEntry() && !m.running && !popupOpen && m.suggestions != nil && m.suggestions.Enabled() && m.suggestions.GhostText() != "" {
		act, accepted := m.suggestions.HandleKey(msg, m.ta.Value())
		if act == SuggestionActionAccept && accepted != "" {
			m.ta.SetValue(accepted)
			m.ta.CursorEnd()
			m.refreshPalette()
			return m, nil
		}
	}
	// TUI-31: pressing Left arrow on an empty idle composer opens the /agents dashboard.
	if msg.Type == tea.KeyLeft && !m.showKeyEntry() && !m.running && !popupOpen && m.ta.Value() == "" &&
		(m.vim == nil || !m.vim.Enabled() || m.vim.Mode() == VimModeNormal) &&
		(m.agentsStore != nil || m.bgMgr != nil) {
		mm, cmd := m.openAgentsDash()
		return mm.(Model), cmd
	}
	// TUI-32: Vim modal editing layer. Popup navigation takes precedence while
	// autocomplete is open; Esc transitions INSERT/VISUAL -> NORMAL (consuming
	// Esc) and bubbles out of idle NORMAL to Gravity's interrupt / double-Esc.
	if !m.showKeyEntry() && m.vim != nil && m.vim.Enabled() {
		if msg.Type == tea.KeyEsc && m.voiceRecording {
			if ptt, ok := m.voice.(voicePushToTalk); ok {
				ptt.Cancel()
			}
			m.voiceRecording = false
			m.note("voice recording cancelled")
			return m, nil
		}
		popupKey := popupOpen && (msg.Type == tea.KeyUp || msg.Type == tea.KeyDown ||
			msg.Type == tea.KeyTab || msg.Type == tea.KeyEnter || msg.Type == tea.KeyEsc ||
			msg.Type == tea.KeyPgUp || msg.Type == tea.KeyPgDown || msg.Type == tea.KeyHome || msg.Type == tea.KeyEnd)
		if !popupKey && !msg.Paste {
			res := m.vim.HandleKey(msg, &m.ta)
			if res.Consumed {
				m.escAt = time.Time{}
				m.refreshPalette()
				return m, nil
			}
		}
	}
	switch msg.Type {
	case tea.KeyShiftTab:
		if !m.running {
			return m.cycleMode(), nil
		}
		return m, nil
	case tea.KeyEsc:
		switch {
		case m.voiceRecording:
			if ptt, ok := m.voice.(voicePushToTalk); ok {
				ptt.Cancel()
			}
			m.voiceRecording = false
			m.note("voice recording cancelled")
		case m.capturingKey && !m.needKey():
			m.capturingKey = false
			m.authStatus = ""
			m.ta.Reset()
			m.pastes = nil // never keep a pasted key after cancelling /login
		case m.popup != nil && m.popup.Active():
			tok := m.popup.Token()
			if tok.Kind == TriggerSlash && tok.AtStart && !strings.ContainsRune(m.ta.Value(), ' ') {
				m.ta.Reset()
				m.popup.Close()
				m.palette = nil
			} else {
				m.popup.Dismiss()
			}
		case len(m.palette) > 0:
			m.ta.Reset()
			m.palette = nil
		case m.ta.Value() == "" && m.promptQueue != nil && m.promptQueue.Len() > 0:
			if dropped, ok := m.promptQueue.CancelLast(); ok {
				delete(m.queuedPastes, dropped.ID)
				delete(m.queuedMedia, dropped.ID)
				if m.toasts != nil {
					_, tcmd := m.toasts.Info("cancelled queued prompt: " + truncate(dropped.Text, 40))
					return m, tcmd
				}
			}
		case m.running && m.cancel != nil:
			m.cancel() // interrupt; the session stays resumable (TUI-11)
		case m.btwRunning && m.btwCancel != nil:
			m.btwCancel()
		case m.ta.Value() != "":
			if !m.escAt.IsZero() && time.Since(m.escAt) <= EscClearTimeout {
				m.ta.Reset()
				m.pastes = nil
				m.escAt = time.Time{}
			} else {
				m.escAt = time.Now()
			}
		}
		return m, nil
	case tea.KeyCtrlO:
		m.toggleExpand()
		return m, nil
	case tea.KeyEnter:
		// Alt+Enter steers an active running turn mid-stream (TUI-25); when idle,
		// Alt+Enter falls through to textarea newline insertion.
		if msg.Alt {
			if m.running {
				draft := strings.TrimSpace(m.ta.Value())
				if draft != "" {
					m.ta.Reset()
					m.palette = nil
					if m.popup != nil {
						m.popup.Close()
					}
					mm, cmd := m.steerActiveTurn(draft)
					return mm.(Model), cmd
				}
				return m, nil
			}
			break
		}
		if m.popup != nil && m.popup.Active() {
			tok := m.popup.Token()
			if it, ok := m.popup.Selected(); ok {
				if tok.Kind == TriggerSlash && tok.AtStart && !strings.ContainsRune(m.ta.Value(), ' ') && it.Kind == CompletionCommand {
					mm, cmd := m.runCommand(it.Label)
					return mm.(Model), cmd
				}
				m.acceptPopupItem(it)
				return m, nil
			}
		}
		if len(m.palette) > 0 {
			mm, cmd := m.runCommand(m.palette[m.paletteIdx])
			return mm.(Model), cmd
		}
		return m.send()
	case tea.KeyTab:
		if m.popup != nil && m.popup.Active() {
			tok := m.popup.Token()
			items := m.popup.Items()
			if len(items) > 1 {
				if common := CommonCompletionPrefix(items); len([]rune(common)) > len([]rune(tok.Raw)) {
					nextVal, nextCur := ApplyPrefix(m.ta.Value(), tok, common)
					m.setValueAndCursor(nextVal, nextCur)
					m.refreshPalette()
					return m, nil
				}
			}
			if it, ok := m.popup.Selected(); ok {
				if tok.Kind == TriggerSlash && tok.AtStart && !strings.ContainsRune(m.ta.Value(), ' ') && it.Kind == CompletionCommand {
					m.ta.SetValue(it.Label)
					m.ta.CursorEnd()
					m.refreshPalette()
					return m, nil
				}
				m.acceptPopupItem(it)
			}
			return m, nil
		}
		if len(m.palette) > 0 {
			if p := commonPrefix(m.palette); len(p) > len(m.ta.Value()) {
				m.ta.SetValue(p)
			} else {
				m.ta.SetValue(m.palette[m.paletteIdx])
			}
			m.ta.CursorEnd()
			m.refreshPalette()
		}
		return m, nil
	case tea.KeyPgUp, tea.KeyPgDown, tea.KeyHome, tea.KeyEnd:
		if m.popup != nil && m.popup.Active() {
			act, _ := m.popup.HandleKey(msg)
			if act == PopupActionNavigate {
				m.paletteIdx = m.popup.Index()
				return m, nil
			}
		}
	case tea.KeyUp, tea.KeyDown:
		if m.popup != nil && m.popup.Active() {
			m.popup.HandleKey(msg)
			m.paletteIdx = m.popup.Index()
			return m, nil
		}
		if n := len(m.palette); n > 0 {
			if msg.Type == tea.KeyUp {
				m.paletteIdx = (m.paletteIdx - 1 + n) % n
			} else {
				m.paletteIdx = (m.paletteIdx + 1) % n
			}
			return m, nil
		}
		if m.ta.LineCount() <= 1 {
			if msg.Type == tea.KeyUp {
				m.recallHistory(-1)
			} else {
				m.recallHistory(1)
			}
			return m, nil
		}
	case tea.KeyRunes:
		if !msg.Paste && string(msg.Runes) == "?" && m.ta.Value() == "" && !m.showKeyEntry() {
			return m.openPicker(m.keysPicker()), nil
		}
	case tea.KeyBackspace:
		if !m.showKeyEntry() && m.ta.Value() == "" && m.mediaTray != nil && m.mediaTray.Count() > 0 {
			m.mediaTray.RemoveLast()
			return m, nil
		}
	}
	m.escAt = time.Time{}
	if msg.Paste && len(msg.Runes) > 0 {
		rawPaste := string(msg.Runes)
		if !m.showKeyEntry() && m.mediaTray != nil {
			added, handled, err := m.mediaTray.AddFromPaste(rawPaste)
			if err != nil {
				m.note("media attachment refused: " + err.Error())
				if m.toasts != nil {
					_, tcmd := m.toasts.Error(err.Error())
					return m, tcmd
				}
				return m, nil
			}
			if handled && len(added) > 0 {
				var labels []string
				for _, a := range added {
					labels = append(labels, a.Label)
				}
				msgText := "attached " + strings.Join(labels, " ")
				if m.toasts != nil {
					_, tcmd := m.toasts.Success(msgText)
					return m, tcmd
				}
				m.note(msgText)
				return m, nil
			}
		}
		// While the key-entry prompt is up the paste is an API key: it goes
		// to the textarea only and is never retained for the model (CTX-9).
		if !m.showKeyEntry() {
			m.pastes = append(m.pastes, rawPaste)
		}
	}
	if msg.Type == tea.KeySpace && len(msg.Runes) == 0 {
		msg.Runes = []rune{' '} // some sources send the space key without its rune
	}
	// Give the textarea its full height while it takes the key, so a multi-line
	// paste is not scrolled out of view before the box grows to fit it.
	m.ta.SetHeight(maxInputRows)
	var cmd tea.Cmd
	m.ta, cmd = m.ta.Update(msg)
	m.refreshPalette()
	return m, cmd
}

func (m *Model) cursorRune() int {
	// Shared with the vim controller: LineInfo.ColumnOffset is the rune offset
	// (CharOffset counts display cells and overcounts wide CJK/emoji runes).
	return taCursorRune(m.ta)
}

func (m *Model) setValueAndCursor(v string, targetRune int) {
	runes := []rune(v)
	targetRune = clampInt(targetRune, 0, len(runes))
	m.ta.SetValue(v)
	lines := strings.Split(v, "\n")
	targetLine := 0
	targetCol := targetRune
	for i, l := range lines {
		ll := len([]rune(l))
		if targetCol <= ll {
			targetLine = i
			break
		}
		targetCol -= ll + 1
		if i == len(lines)-1 {
			targetLine = i
			targetCol = ll
		}
	}
	for steps := 0; steps < len(lines)*4+8 && m.ta.Line() > targetLine; steps++ {
		m.ta.CursorUp()
	}
	for steps := 0; steps < len(lines)*4+8 && m.ta.Line() < targetLine; steps++ {
		m.ta.CursorDown()
	}
	m.ta.SetCursor(targetCol)
}

func (m *Model) acceptPopupItem(it CompletionItem) {
	if m.popup == nil || !m.popup.Active() {
		return
	}
	tok := m.popup.Token()
	nextVal, nextCur := ApplyCompletion(m.ta.Value(), tok, it)
	m.popup.Close()
	m.palette = nil
	m.paletteIdx = 0
	m.setValueAndCursor(nextVal, nextCur)
	if it.Kind == CompletionDir {
		m.refreshPalette()
	}
}

func (m *Model) handlePopupMouse(msg tea.MouseMsg) bool {
	if m.popup == nil || !m.popup.Active() {
		return false
	}
	// Compute popup bounding box directly above the input box in the footer.
	popupLines := strings.Count(m.popup.View(m.width(), m.caps, m.themeMode), "\n") + 1
	inputRowsCount := len(strings.Split(m.ta.View(), "\n")) + 2 // border top + bottom
	footerBelowPopup := inputRowsCount + 1                      // + keybar
	if m.running && m.approval == nil {
		footerBelowPopup++
	}
	popupY := m.h - footerBelowPopup - popupLines
	if popupY < 0 {
		popupY = 0
	}
	bounds := PopupBounds{X: 0, Y: popupY, Width: m.width(), Height: popupLines}
	act, it := m.popup.HandleMouse(msg, bounds)
	switch act {
	case PopupActionAccept:
		m.acceptPopupItem(it)
		return true
	case PopupActionNavigate, PopupActionHover:
		m.paletteIdx = m.popup.Index()
		return true
	case PopupActionDismiss:
		m.palette = nil
		return true
	}
	return false
}

func (m Model) effectiveHistory() *PromptHistory {
	if m.promptHistory != nil {
		return m.promptHistory
	}
	h := NewPromptHistory("", m.redactor)
	for _, item := range m.history {
		_ = h.Add(item, m.cwd)
	}
	return h
}

// toggleExpand expands or collapses the most recent expandable tool call still
// in the live transcript (ctrl+o, TUI-8).
func (m *Model) toggleExpand() {
	for i := len(m.entries) - 1; i >= m.committed; i-- {
		if e := m.entries[i]; e.kind == entTool && e.tool.expandable() {
			e.tool.expanded = !e.tool.expanded
			return
		}
	}
}

// send dispatches the submitted input: a shell escape (`!cmd`/`!!cmd`), a slash
// command to an action, a typed key to the key sink, a queued follow-up prompt
// when a turn is running (TUI-25), or a prompt to the model.
func (m Model) send() (Model, tea.Cmd) {
	text := strings.TrimSpace(m.ta.Value())
	hasMedia := m.mediaTray != nil && m.mediaTray.Count() > 0
	if text == "" && !hasMedia {
		return m, nil
	}
	if text == "" && hasMedia && !m.showKeyEntry() {
		text = "Analyze the attached media."
	}
	if m.showKeyEntry() {
		m.ta.Reset()
		m.pastes = nil
		if m.keyTurnSink != nil {
			tc, err := m.keyTurnSink(text)
			if err != nil {
				m.authStatus = "could not save the key: " + err.Error()
				return m, nil
			}
			m.turnCtrl = tc
			if tc != nil {
				m.runner = tc.Start
			} else {
				m.runner = nil
			}
		} else {
			runner, err := m.keySink(text)
			if err != nil {
				m.authStatus = "could not save the key: " + err.Error()
				return m, nil
			}
			m.runner = runner
			m.turnCtrl = nil // clear any stale TurnController on legacy key rotation
		}
		m.capturingKey = false
		m.authStatus = ""
		m.note("API key saved. Ask it to build, fix or explain something.")
		return m, nil
	}
	if esc, ok := ParseShellEscape(text); ok {
		m.pushHistory(text)
		m.ta.Reset()
		m.pastes = nil
		m.palette = nil
		if m.popup != nil {
			m.popup.Close()
		}
		return m.runShellEscape(esc)
	}
	if strings.HasPrefix(text, "/") {
		name := text
		if i := strings.IndexAny(text, " \t\n"); i >= 0 {
			name = text[:i]
		}
		// If the leading token is a discovered /skill (not a slash command), route
		// to prompt submission so `<invoked_skills>` is injected into the user turn.
		if !m.isKnownSlashCommand(name) && m.completion != nil {
			if skills, err := m.completion.ResolveInvokedSkills(text); err == nil && len(skills) > 0 && skills[0].Token == name {
				m.pushHistory(text)
				return m.submitOrQueuePrompt(text)
			}
		}
		m.pushHistory(text)
		mm, cmd := m.runCommand(text)
		return mm.(Model), cmd
	}
	m.pushHistory(text)
	return m.submitOrQueuePrompt(text)
}

func (m Model) runShellEscape(esc ShellEscape) (Model, tea.Cmd) {
	if m.shellEscape == nil {
		m.note("shell escape is not configured in this session")
		return m, nil
	}
	cfg := *m.shellEscape
	return m, func() tea.Msg {
		res, err := RunShellEscape(context.Background(), esc, cfg)
		return shellEscapeDoneMsg{res: res, err: err}
	}
}

func (m Model) submitOrQueuePrompt(text string) (Model, tea.Cmd) {
	var attachments []MediaAttachment
	if m.mediaTray != nil && m.mediaTray.Count() > 0 {
		attachments = m.mediaTray.Attachments()
	}
	if m.running {
		if m.promptQueue == nil {
			m.promptQueue = runtime.NewPromptQueue()
		}
		id, err := m.promptQueue.Enqueue(text)
		if err != nil {
			m.note("could not queue prompt: " + err.Error())
			return m, nil
		}
		if len(m.pastes) > 0 {
			if m.queuedPastes == nil {
				m.queuedPastes = map[int][]string{}
			}
			m.queuedPastes[id] = append([]string(nil), m.pastes...)
			m.pastes = nil
		}
		if len(attachments) > 0 {
			if m.queuedMedia == nil {
				m.queuedMedia = map[int][]MediaAttachment{}
			}
			m.queuedMedia[id] = attachments
			if m.mediaTray != nil {
				m.mediaTray.Clear()
			}
		}
		m.ta.Reset()
		if m.vim != nil {
			m.vim.ResetForNewPrompt()
		}
		m.palette = nil
		if m.popup != nil {
			m.popup.Close()
		}
		queued := fmt.Sprintf("queued (%d) — will send after current turn", m.promptQueue.Len())
		var tcmd tea.Cmd
		if m.toasts != nil {
			_, tcmd = m.toasts.Info(queued)
		} else {
			m.note(queued)
		}
		return m, tcmd
	}
	return m.runPromptWithMedia(text, m.pastes, attachments, true)
}

func (m Model) openAgentsDash() (tea.Model, tea.Cmd) {
	if m.agentsStore == nil && m.bgMgr == nil {
		m.note("agents dashboard is not available in this session")
		return m, nil
	}
	opts := []AgentsDashOption{
		WithDashTheme(m.caps, m.themeMode),
		WithDashSize(m.width(), m.h),
	}
	if m.bgMgr != nil {
		opts = append(opts, WithDashBgManager(m.bgMgr))
	}
	d := NewAgentsDash(m.agentsStore, opts...)
	m.agentsDash = &d
	m.phase = phaseAgentsDash
	return m, m.agentsDash.Init()
}

func (m Model) handleVoiceCommand(arg string) (tea.Model, tea.Cmd) {
	trimmed := strings.TrimSpace(arg)
	if strings.EqualFold(trimmed, "cancel") || strings.EqualFold(trimmed, "abort") {
		if ptt, ok := m.voice.(voicePushToTalk); ok && ptt.Recording() {
			ptt.Cancel()
			m.voiceRecording = false
			m.note("voice recording cancelled")
			return m, nil
		}
		m.voiceRecording = false
		m.note("voice: not currently recording")
		return m, nil
	}
	if trimmed != "" && !strings.EqualFold(trimmed, "start") && !strings.EqualFold(trimmed, "stop") && !strings.EqualFold(trimmed, "toggle") {
		if m.voice == nil {
			m.note("voice is disabled (set voice.enabled=true in user config to opt in)")
			return m, nil
		}
		if err := m.voice.Available(); err != nil {
			m.note("voice: " + err.Error())
			return m, nil
		}
		v := m.voice
		path := trimmed
		m.note("voice: transcribing " + path + "…")
		return m, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			text, err := v.Transcribe(ctx, path)
			return voiceTranscribedMsg{text: text, err: err}
		}
	}
	return m.toggleVoice()
}

func (m Model) toggleVoice() (tea.Model, tea.Cmd) {
	if m.voice == nil {
		m.note("voice is disabled (set voice.enabled=true in user config to opt in)")
		return m, nil
	}
	if err := m.voice.Available(); err != nil {
		m.note("voice: " + err.Error())
		if m.toasts != nil {
			_, tcmd := m.toasts.Warn(err.Error())
			return m, tcmd
		}
		return m, nil
	}
	ptt, ok := m.voice.(voicePushToTalk)
	if !ok {
		m.note("voice: pass /voice <audio-file> to transcribe an audio file")
		return m, nil
	}
	if ptt.Recording() || m.voiceRecording {
		m.voiceRecording = false
		m.note("voice: stopping and transcribing…")
		return m, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			text, err := ptt.StopAndTranscribe(ctx)
			return voiceTranscribedMsg{text: text, err: err}
		}
	}
	if err := ptt.Start(context.Background()); err != nil {
		m.note("voice: " + err.Error())
		if m.toasts != nil {
			_, tcmd := m.toasts.Error(err.Error())
			return m, tcmd
		}
		return m, nil
	}
	m.voiceRecording = true
	m.note("voice recording started — press F5 or run /voice to stop and transcribe (esc cancels)")
	if m.toasts != nil {
		_, tcmd := m.toasts.Info("recording voice (F5 to stop)")
		return m, tcmd
	}
	return m, nil
}

func (m Model) steerActiveTurn(msg string) (tea.Model, tea.Cmd) {
	text := strings.TrimSpace(msg)
	if text == "" {
		m.note("usage: /steer <message> (or Alt+Enter while a turn is running)")
		return m, nil
	}
	if !m.running {
		m.note("no active turn to steer — send a normal prompt instead")
		return m, nil
	}
	if m.turnCtrl == nil {
		m.note("mid-turn steering is not available for this runner")
		return m, nil
	}
	if err := m.turnCtrl.Steer(text); err != nil {
		m.note("steer failed: " + err.Error())
		if m.toasts != nil {
			_, tcmd := m.toasts.Error(err.Error())
			return m, tcmd
		}
		return m, nil
	}
	m.note("steering queued for after current tool batch: " + truncate(text, 80))
	if m.toasts != nil {
		_, tcmd := m.toasts.Success("steering active turn")
		return m, tcmd
	}
	return m, nil
}

func (m Model) startBtw(question string) (tea.Model, tea.Cmd) {
	q := strings.TrimSpace(question)
	if q == "" {
		m.note("usage: /btw <question>")
		return m, nil
	}
	if m.turnCtrl == nil {
		m.note("/btw side queries are not available for this runner")
		return m, nil
	}
	if m.btwRunning {
		m.note("a /btw side query is already running — wait for it to finish")
		return m, nil
	}
	bctx, cancel := context.WithCancel(context.Background())
	m.btwRunning = true
	m.btwCancel = cancel
	m.btwQuestion = q
	m.btwBuf.Reset()
	m.btwCh = m.turnCtrl.RunSideQuery(bctx, q)
	return m, waitForBtwEvent(m.btwCh)
}

func waitForBtwEvent(ch <-chan SessionEvent) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return btwClosedMsg{ch: ch}
		}
		return btwEventMsg{ev: ev, ch: ch}
	}
}

func (m Model) handleBtwEvent(ev SessionEvent) (Model, tea.Cmd) {
	switch e := ev.(type) {
	case EvText:
		m.btwBuf.WriteString(e.Text)
		return m, waitForBtwEvent(m.btwCh)
	case EvDone:
		body := m.btwBuf.String()
		if body == "" && e.Text != "" {
			body = e.Text
		}
		m.finishBtw(body)
		return m, nil
	case EvErr:
		msg := "side query failed: " + e.Err.Error()
		if isCanceled(e.Err) {
			msg = "(side query cancelled)"
		}
		m.finishBtw(msg)
		return m, nil
	default:
		return m, waitForBtwEvent(m.btwCh)
	}
}

func (m *Model) finishBtw(body string) {
	if body == "" {
		body = m.btwBuf.String()
	}
	m.entries = append(m.entries, entry{kind: entBtw, sub: m.btwQuestion, text: body})
	m.btwBuf.Reset()
	m.btwRunning = false
	if m.btwCancel != nil {
		m.btwCancel() // release the side query's context resources
	}
	m.btwCancel = nil
	m.btwCh = nil
	m.btwQuestion = ""
}

// abandonBtw cancels an in-flight /btw side query without rendering its
// result: its remaining events are drained (see btwEventMsg) and dropped.
func (m *Model) abandonBtw() tea.Cmd {
	ch := m.btwCh
	if m.btwCancel != nil {
		m.btwCancel()
	}
	m.btwRunning = false
	m.btwCancel = nil
	m.btwCh = nil
	m.btwQuestion = ""
	if m.btwBuf != nil {
		m.btwBuf.Reset()
	}
	if ch == nil {
		return nil
	}
	return drainEvents(ch)
}

// drainEvents reads ch to closure in the background, discarding every event,
// so an abandoned producer never blocks on a full channel.
func drainEvents(ch <-chan SessionEvent) tea.Cmd {
	if ch == nil {
		return nil
	}
	return func() tea.Msg {
		for range ch {
		}
		return nil
	}
}

// resetForSessionSwitch clears every piece of per-session state when the
// conversation changes underneath the TUI — /clear, /resume (picker or
// argument) and opening a session from /agents — so trust granted in one
// session ("don't ask again"), queued !!cmd notes, usage meters, attachments
// and copy/suggestion context never leak into another (POL-6, SESS-9). It
// returns a command draining any abandoned /btw side query.
func (m *Model) resetForSessionSwitch() tea.Cmd {
	m.autoApprove = false
	m.pendingShellNotes = nil
	m.pastes = nil
	m.queuedPastes = nil
	m.queuedMedia = nil
	if m.promptQueue != nil {
		m.promptQueue.Clear()
	}
	m.sessionTokens = 0
	m.sessionCost = 0
	m.contextPct = 0
	m.lastInputTokens = 0
	m.lastCachedTokens = 0
	m.turnUsage = false
	m.lastUserPrompt = ""
	m.lastAssistantText = ""
	m.turnRanDiff = false
	m.turnTestsFailed = false
	m.turnTestsPassed = false
	m.turnCreatedPlan = false
	if m.mediaTray != nil {
		m.mediaTray.Clear()
	}
	if m.suggestions != nil {
		m.suggestions.Dismiss()
	}
	if m.vim != nil {
		m.vim.ResetForNewPrompt()
	}
	// /copy must never reach a reply from the previous conversation.
	m.clearBoundary = len(m.entries)
	return m.abandonBtw()
}

// runPrompt dispatches a prompt to the model: the typed text, or a Markdown
// slash command's body (EXT-8). It commits the previous turn to scrollback,
// wraps any pasted text (CTX-9), injects `<invoked_skills>`, bounded redacted
// `@file` attachments, and queued `!!cmd` notes strictly into user-turn content
// (preserving CTX-1 byte-stable system prefix), and starts the turn.
func (m Model) runPrompt(text string) (Model, tea.Cmd) {
	var attachments []MediaAttachment
	if m.mediaTray != nil && m.mediaTray.Count() > 0 {
		attachments = m.mediaTray.Attachments()
	}
	return m.runPromptWithMedia(text, m.pastes, attachments, true)
}

func (m Model) runPromptWithMedia(text string, pastes []string, attachments []MediaAttachment, clearInput bool) (Model, tea.Cmd) {
	if m.running {
		return m, nil // callers use submitOrQueuePrompt to enqueue while running
	}
	if m.runner == nil && m.turnCtrl == nil && m.mediaRunner == nil {
		m.note(tuistrings.NoModelConnectedNote)
		return m, nil
	}
	if len(attachments) > 0 {
		_, hasMediaCtrl := m.turnCtrl.(MediaTurnController)
		if !hasMediaCtrl && m.mediaRunner == nil {
			m.note("inline media attachments require the direct loop (--backend=api-key or --backend=gateway); use `gty analyze <file>` on the driven agy path")
			return m, nil
		}
	}
	if m.suggestions != nil {
		m.suggestions.Dismiss()
	}
	// Build user-turn enrichments (CTX-1: system prefix stays byte-stable).
	var prefixBlocks []string
	var drainedNotes []string
	if len(m.pendingShellNotes) > 0 {
		drainedNotes = append([]string(nil), m.pendingShellNotes...)
		prefixBlocks = append(prefixBlocks, drainedNotes...)
	}
	if m.completion != nil {
		skills, err := m.completion.ResolveInvokedSkills(text)
		if err != nil {
			m.note("skill resolution failed: " + err.Error())
			return m, nil
		}
		if len(skills) > 0 {
			prefixBlocks = append(prefixBlocks, FormatInvokedSkillsBlock(skills))
		}
	}
	mentions := ExtractFileMentions(text)
	if len(mentions) > 0 && m.ws != nil {
		home, _ := os.UserHomeDir()
		attBlock, _, err := FormatFileAttachments(
			m.ws, m.redactor, mentions, home,
			DefaultAttachmentFileBytes, DefaultAttachmentTotalBytes,
		)
		if err != nil {
			m.note("file attachment refused: " + err.Error())
			if m.toasts != nil {
				_, tcmd := m.toasts.Error(err.Error())
				return m, tcmd
			}
			return m, nil
		}
		if attBlock != "" {
			prefixBlocks = append(prefixBlocks, attBlock)
		}
	}
	if len(drainedNotes) > 0 {
		m.pendingShellNotes = nil
	}

	prevEnd := len(m.entries)
	displayPrompt := text
	if len(attachments) > 0 {
		labels := make([]string, 0, len(attachments))
		for _, a := range attachments {
			labels = append(labels, a.Label)
		}
		displayPrompt = strings.Join(labels, " ") + "\n" + text
	}
	m.entries = append(m.entries, entry{kind: entUser, text: displayPrompt})
	if clearInput {
		m.pastes = nil
		if m.mediaTray != nil && len(attachments) > 0 {
			m.mediaTray.Clear()
		}
		m.ta.Reset()
		if m.vim != nil {
			m.vim.ResetForNewPrompt()
		}
		m.palette = nil
		if m.popup != nil {
			m.popup.Close()
		}
		m.layoutInput()
	}
	m.running = true
	m.retrySeq++
	m.turnUsage = false
	m.lastUserPrompt = text
	m.lastAssistantText = ""
	m.turnTestsFailed = false
	m.turnTestsPassed = false
	m.turnCreatedPlan = false
	m.cur.Reset()
	m.turnStart = time.Now()
	m.step = "thinking"
	// Commit the previous turn (and the new prompt itself if it already exceeds
	// the viewport) in a single tea.Println so scrollback stays strictly ordered.
	commitTarget := prevEnd
	if m.h > 0 {
		commitTarget = m.flushTarget(prevEnd, true)
	}
	commit := m.commitThrough(commitTarget)
	// CTX-9: pasted text reaches the model inside <pasted_content id="…"> with a
	// random id, so a pasted document cannot pose as the user's own instruction.
	forModel := text
	for _, p := range pastes {
		if strings.TrimSpace(p) == "" || !strings.Contains(forModel, p) {
			continue
		}
		if wrapped, err := gctx.WrapPasted(p); err == nil {
			forModel = strings.Replace(forModel, p, wrapped, 1)
		}
	}
	if len(prefixBlocks) > 0 {
		forModel = strings.Join(prefixBlocks, "\n\n") + "\n\n" + forModel
	}
	runCtx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	if len(attachments) > 0 {
		if mtc, ok := m.turnCtrl.(MediaTurnController); ok {
			m.evCh = mtc.StartWithMedia(runCtx, forModel, attachments)
		} else if m.mediaRunner != nil {
			m.evCh = m.mediaRunner(runCtx, forModel, attachments)
		} else if m.turnCtrl != nil {
			m.evCh = m.turnCtrl.Start(runCtx, forModel)
		} else {
			m.evCh = m.runner(runCtx, forModel)
		}
	} else if m.turnCtrl != nil {
		m.evCh = m.turnCtrl.Start(runCtx, forModel)
	} else if m.mediaRunner != nil {
		m.evCh = m.mediaRunner(runCtx, forModel, nil)
	} else {
		m.evCh = m.runner(runCtx, forModel)
	}
	return m, batchNonNil(commit, waitForEvent(m.evCh), secTick())
}

// finishText moves the streamed reply into the transcript as a text entry.
func (m *Model) finishText() {
	if m.cur.Len() > 0 {
		m.entries = append(m.entries, entry{kind: entText, text: m.cur.String()})
		m.cur.Reset()
	}
}

// stepLabel is the running status line's description of a tool call.
func stepLabel(name string, args map[string]any) string {
	return cleanLine(rawStepLabel(name, args))
}

func rawStepLabel(name string, args map[string]any) string {
	switch name {
	case "run_command":
		return "running " + argStr(args, "command")
	case "view_file", "view_file_outline":
		return "reading " + argStr(args, "path")
	case "edit", "write_to_file":
		return "editing " + argStr(args, "path")
	case "grep_search", "find_by_name", "tool_search":
		return "searching"
	case "delegate":
		return "running a subagent"
	}
	return displayName(name)
}

func isCanceled(err error) bool {
	return err != nil && (errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "context canceled"))
}

func (m Model) handleEvent(ev SessionEvent) (Model, tea.Cmd) {
	switch e := ev.(type) {
	case EvText:
		m.cur.WriteString(e.Text)
		m.step = "writing"
		return m, waitForEvent(m.evCh)
	case EvToolStart:
		m.finishText()
		m.entries = append(m.entries, entry{kind: entTool, tool: &toolEntry{name: e.Name, args: e.Args, running: true}})
		m.step = stepLabel(e.Name, e.Args)
		return m, waitForEvent(m.evCh)
	case EvTool:
		m.finishText()
		if e.Name == "update_topic" && !e.IsError {
			m.dropRunning(e.Name)
			m.entries = append(m.entries, entry{kind: entTopic, text: argStr(e.Args, "title"), sub: argStr(e.Args, "summary")})
		} else if t := m.runningTool(e.Name); t != nil {
			t.running, t.isErr, t.output, t.dur, t.diff, t.args = false, e.IsError, e.Output, e.Dur, e.Diff, e.Args
		} else {
			m.entries = append(m.entries, entry{kind: entTool, tool: &toolEntry{name: e.Name, args: e.Args,
				isErr: e.IsError, output: e.Output, dur: e.Dur, diff: e.Diff}})
		}
		if e.Name == "update_plan" && !e.IsError {
			m.turnCreatedPlan = true
		}
		if e.Name == "run_command" && runtime.IsVerification(argStr(e.Args, "command")) {
			if e.IsError {
				m.turnTestsFailed = true
			} else {
				m.turnTestsPassed = true
			}
		}
		m.step = "thinking"
		return m, waitForEvent(m.evCh)
	case EvUsage:
		m.turnUsage = true
		m.sessionTokens += e.Tokens
		m.contextPct = e.ContextPct
		if e.InputTokens > 0 {
			m.lastInputTokens = e.InputTokens
			m.lastCachedTokens = e.CachedInputTokens
		}
		if e.Priced {
			m.sessionCost += e.Cost
			m.priced = true
		}
		return m, waitForEvent(m.evCh)
	case EvRetry:
		// Say why the turn paused, in the transcript, so a slow turn is explained
		// rather than looking hung (MODEL-8).
		m.finishText()
		what := "the model is busy"
		if e.Status == 429 {
			what = "rate limited"
		}
		note := fmt.Sprintf("%s (%d) — retry %d of %d in %s", what, e.Status, e.Attempt, e.Max, formatRetryDelay(e.Delay))
		m.note(note)
		m.retrySeq++
		if e.Delay > 0 {
			m.step = "waiting to retry"
			return m, batchNonNil(waitForEvent(m.evCh), retryWaitCmd(e.Delay, m.retrySeq))
		}
		m.step = "thinking"
		return m, waitForEvent(m.evCh)
	case EvApproval:
		if m.autoApprove && !e.Destructive {
			e.Reply <- ApproveOnce
			return m, waitForEvent(m.evCh)
		}
		m.finishText()
		opts := []ApprovalDecision{ApproveOnce, ApproveSession}
		if e.Rule != "" {
			opts = append(opts, ApproveAndRule) // only when the rule it writes is narrow
		}
		opts = append(opts, Decline)
		if e.Destructive {
			opts = []ApprovalDecision{ApproveOnce, Decline}
		}
		// The cursor starts on No (design main-approval): approving is a deliberate
		// move, never the default.
		m.approval = &approvalState{ev: e, opts: opts, idx: len(opts) - 1, at: time.Now()}
		m.step = "waiting for your approval"
		return m, m.notifyCmd(NotifyApproval, 0, "Gravity needs approval", e.Subject) // the pump resumes once the user answers
	case EvDone:
		if m.cur.Len() == 0 && e.Text != "" && !m.turnHasText() {
			m.cur.WriteString(e.Text)
		}
		if m.cur.Len() > 0 {
			m.lastAssistantText = m.cur.String()
		} else if e.Text != "" {
			m.lastAssistantText = e.Text
		}
		m.finishText()
		if !m.turnUsage {
			m.sessionTokens += e.Tokens
		}
		elapsed := time.Since(m.turnStart)
		wasCanceled := e.Outcome == "error" && strings.Contains(e.Reason, "context canceled")
		switch {
		case wasCanceled:
			m.entries = append(m.entries, entry{kind: entInterrupted})
		case e.Outcome != "done" || e.Files > 0 || e.Verified != "":
			d := e
			m.entries = append(m.entries, entry{kind: entOutcome, out: &d})
		}
		m.endTurn()
		var cmds []tea.Cmd
		if !wasCanceled {
			cmds = append(cmds, m.notifyCmd(NotifyTurnComplete, elapsed, "Gravity finished", m.currentSessionTitle()))
		}
		cmds = append(cmds, m.refreshStatuslineCmd())
		if !wasCanceled && m.promptQueue != nil {
			if next, ok := m.promptQueue.Pop(); ok {
				pastes := m.queuedPastes[next.ID]
				delete(m.queuedPastes, next.ID)
				media := m.queuedMedia[next.ID]
				delete(m.queuedMedia, next.ID)
				m2, nextCmd := m.runPromptWithMedia(next.Text, pastes, media, false)
				cmds = append(cmds, nextCmd)
				return m2, batchNonNil(cmds...)
			}
		}
		if !wasCanceled && m.suggestions != nil && m.suggestions.Enabled() {
			sig := TurnSignals{
				EditedFiles: e.Files,
				RanDiff:     m.turnRanDiff,
				TestsFailed: m.turnTestsFailed,
				TestsPassed: m.turnTestsPassed || e.Verified != "",
				CreatedPlan: m.turnCreatedPlan,
				Outcome:     e.Outcome,
			}
			m.turnRanDiff = false
			if scmd := m.suggestions.OnTurnComplete(sig, m.lastUserPrompt, m.lastAssistantText); scmd != nil {
				cmds = append(cmds, scmd)
			}
		}
		return m, batchNonNil(cmds...)
	case EvErr:
		m.finishText()
		canceled := isCanceled(e.Err)
		if canceled {
			m.entries = append(m.entries, entry{kind: entInterrupted})
		} else {
			m.entries = append(m.entries, entry{kind: entError, errv: errViewOf(e.Err)})
		}
		m.endTurn()
		var cmds []tea.Cmd
		if !canceled {
			cmds = append(cmds, m.notifyCmd(NotifyError, 0, "Gravity turn failed", e.Err.Error()))
			if m.suggestions != nil && m.suggestions.Enabled() {
				sig := TurnSignals{HadError: true, TestsFailed: m.turnTestsFailed}
				if scmd := m.suggestions.OnTurnComplete(sig, m.lastUserPrompt, e.Err.Error()); scmd != nil {
					cmds = append(cmds, scmd)
				}
			}
		}
		cmds = append(cmds, m.refreshStatuslineCmd())
		return m, batchNonNil(cmds...)
	}
	return m, nil
}

func (m *Model) endTurn() {
	m.running = false
	m.retrySeq++
	if m.cancel != nil {
		// The terminal event has arrived; release the turn context.
		m.cancel()
	}
	m.cancel = nil
	m.evCh = nil
	m.approval = nil
	m.step = ""
}

// formatRetryDelay renders a retry wait cleanly so small positive jittered
// delays never round down to "0s".
func formatRetryDelay(d time.Duration) string {
	if d <= 0 || d < time.Millisecond {
		return "<1ms"
	}
	if d < 100*time.Millisecond {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	return d.Round(100 * time.Millisecond).String()
}

func retryWaitCmd(d time.Duration, seq int) tea.Cmd {
	return tea.Tick(d, func(time.Time) tea.Msg { return retryWaitDoneMsg{seq: seq} })
}

// turnHasText reports whether this turn already rendered model text.
func (m Model) turnHasText() bool {
	for i := len(m.entries) - 1; i >= 0; i-- {
		switch m.entries[i].kind {
		case entText:
			return true
		case entUser:
			return false
		}
	}
	return false
}

// runningTool finds the in-flight receipt for a tool name.
func (m Model) runningTool(name string) *toolEntry {
	for i := len(m.entries) - 1; i >= m.committed; i-- {
		if e := m.entries[i]; e.kind == entTool && e.tool.running && e.tool.name == name {
			return e.tool
		}
	}
	return nil
}

func (m *Model) dropRunning(name string) {
	for i := len(m.entries) - 1; i >= m.committed; i-- {
		if e := m.entries[i]; e.kind == entTool && e.tool.running && e.tool.name == name {
			m.entries = append(m.entries[:i], m.entries[i+1:]...)
			return
		}
	}
}

// handleApprovalKey takes the user's answer to a pending approval (TUI-10):
// ↑/↓ and Enter, or the option's number; Esc declines.
func (m Model) handleApprovalKey(msg tea.KeyMsg) (Model, tea.Cmd) {
	a := m.approval
	if !a.at.IsZero() && time.Since(a.at) < approvalGrace {
		return m, nil // typed before the question was on screen
	}
	choose := func(i int) (Model, tea.Cmd) {
		d := a.opts[i]
		a.ev.Reply <- d
		m.approval = nil
		m.step = "thinking"
		switch d {
		case ApproveSession:
			m.autoApprove = true // never reached for a destructive action
			m.note("approved — not asking again this session")
		case ApproveAndRule:
			m.note("approved — allow rule added to your policy")
		case Decline:
			m.note("declined — tell gravity what to do instead")
		default:
			m.note("approved")
		}
		return m, waitForEvent(m.evCh)
	}
	switch msg.Type {
	case tea.KeyUp:
		a.idx = (a.idx - 1 + len(a.opts)) % len(a.opts)
	case tea.KeyDown:
		a.idx = (a.idx + 1) % len(a.opts)
	case tea.KeyEnter:
		return choose(a.idx)
	case tea.KeyEsc:
		return choose(len(a.opts) - 1) // the last option is always Decline
	case tea.KeyRunes:
		if len(msg.Runes) == 1 {
			r := msg.Runes[0]
			if r >= '1' && int(r-'1') < len(a.opts) {
				return choose(int(r - '1'))
			}
			switch r {
			case 'y', 'Y':
				return choose(0)
			case 'n', 'N':
				return choose(len(a.opts) - 1)
			}
		}
	}
	return m, nil
}

// approvalLabel is an option's text in the approval list (POL-6 scopes); the
// policy option names the exact rule it would write.
func approvalLabel(d ApprovalDecision, rule string) string {
	switch d {
	case ApproveSession:
		return "Yes, and don't ask again this session"
	case ApproveAndRule:
		return "Yes, and add an allow rule to policy: " + rule
	case Decline:
		return "No, tell gravity what to do differently"
	}
	return "Yes"
}

// approvalBlock renders the pending approval inline (design main-approval): the
// exact command or the edit's diff, what is known about it, the question, and
// the scopes with a cursor.
func (m Model) approvalBlock(w int) []string {
	a := m.approval
	var lines []string
	subject := cleanLine(a.ev.Subject)
	if a.ev.Tool == "run_command" {
		lines = append(lines, "  "+m.st.Strong.Render(subject))
	} else {
		lines = append(lines, m.st.Accent.Render("● "+displayName(a.ev.Tool)+"("+subject+")"))
		if len(a.ev.Preview) > 0 {
			lines = append(lines, m.renderDiff(a.ev.Preview, w, 12)...)
		}
	}
	if a.ev.Detail != "" {
		lines = append(lines, m.st.Dim.Render("  "+cleanLine(a.ev.Detail)))
	}
	q := "Do you want to run this command?"
	switch a.ev.Tool {
	case "edit", "write_to_file":
		q = "Do you want to make this edit?"
	case "run_command":
	default:
		q = "Do you want to allow " + displayName(a.ev.Tool) + "?"
	}
	if a.ev.Destructive {
		q = m.warnStyle().Render("⚠ destructive  ") + m.st.Text.Render(q)
	} else {
		q = m.st.Text.Render(q)
	}
	lines = append(lines, "", q)
	for i, d := range a.opts {
		label := fmt.Sprintf("%d. %s", i+1, approvalLabel(d, cleanLine(a.ev.Rule)))
		if i == a.idx {
			lines = append(lines, m.st.Accent.Render("❯ "+label))
		} else {
			lines = append(lines, "  "+m.st.Text.Render(label))
		}
	}
	lines = append(lines, m.st.Dim.Render("  ↑↓ choose · enter select · esc no"))
	for i := range lines {
		lines[i] = ansiTruncate(lines[i], w)
	}
	return lines
}

// waitForEvent reads the next event from the turn's channel. A closed channel
// yields turnClosedMsg so the model cleanly exits the running state even if a
// runner closes the channel without sending EvDone or EvErr.
func waitForEvent(ch <-chan SessionEvent) tea.Cmd {
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return turnClosedMsg{}
		}
		return ev
	}
}

// --- scrollback ------------------------------------------------------------------

// headerLines is the first-run header (with the animation while it plays).
func (m Model) headerLines(withAnim bool) []string {
	anim := ""
	if withAnim {
		anim = m.animFrame()
	}
	h := firstrun.View(m.st, m.width(), firstrun.Context{
		Model: m.model, Thinking: m.think, Dir: m.cwd, Anim: anim})
	return strings.Split(h, "\n")
}

// commitThrough prints entries[committed:k] — and the header, the first time —
// into the terminal's scrollback, and returns the print command.
func (m *Model) commitThrough(k int) tea.Cmd {
	if k > len(m.entries) {
		k = len(m.entries)
	}
	if k <= m.committed && m.headerPrinted {
		return nil
	}
	w := m.width()
	var lines []string
	if !m.headerPrinted {
		lines = append(lines, m.headerLines(false)...)
		m.headerPrinted = true
	}
	var prev *entry
	if m.committed > 0 {
		prev = &m.entries[m.committed-1]
	}
	body := m.renderEntries(m.entries[m.committed:k], prev, w)
	if prev == nil && len(body) > 0 && len(lines) > 0 {
		lines = append(lines, "")
	}
	lines = append(lines, body...)
	m.committed = k
	if len(lines) == 0 {
		return nil
	}
	m.printedLines += len(lines)
	return tea.Println(strings.Join(lines, "\n"))
}

// reflow repaints after a width change. The terminal re-wraps what is already
// on screen at the new width, which would leave the old frame above the new
// one, so the visible screen is cleared and the tail of the history that fits
// is printed again at the new width. Earlier scrollback is left untouched.
func (m *Model) reflow() tea.Cmd {
	w := m.width()
	all := m.headerLines(false)
	if body := m.renderEntries(m.entries[:m.committed], nil, w); len(body) > 0 {
		all = append(append(all, ""), body...)
	}
	room := m.h - len(m.footerLines()) - len(m.liveLines())
	if room < 0 {
		room = 0
	}
	if len(all) > room {
		all = all[len(all)-room:]
	}
	m.printedLines = len(all)
	if len(all) == 0 {
		return tea.ClearScreen
	}
	return tea.Sequence(tea.ClearScreen, tea.Println(strings.Join(all, "\n")))
}

// flushTarget computes the highest finished entry index >= start that must be
// committed to scrollback so the remaining live view + footer fit within m.h.
func (m Model) flushTarget(start int, headerPrinted bool) int {
	if m.h <= 0 {
		return start
	}
	if start < m.committed {
		start = m.committed
	}
	if start > len(m.entries) {
		start = len(m.entries)
	}
	footerLen := len(m.footerLines())
	probe := m
	probe.committed = start
	probe.headerPrinted = headerPrinted || start > m.committed
	target := start
	for target < len(m.entries) {
		if len(probe.liveLines())+footerLen <= m.h {
			break
		}
		if e := m.entries[target]; e.kind == entTool && e.tool.running {
			break
		}
		target++
		probe.committed = target
		probe.headerPrinted = true
	}
	return target
}

func (m Model) flushEntries() (Model, tea.Cmd) {
	target := m.flushTarget(m.committed, m.headerPrinted)
	if target <= m.committed {
		return m, nil
	}
	return m, m.commitThrough(target)
}

// flush prints finished entries to scrollback when the live view would no
// longer fit the screen, so nothing is cropped away. A tool call still running
// stays live so its result can land on it. All overflowing entries in one
// update are emitted via a single commitThrough call so scrollback stays
// strictly chronological.
func (m Model) flush(cmd tea.Cmd) (Model, tea.Cmd) {
	m, printCmd := m.flushEntries()
	return m, batchNonNil(cmd, printCmd)
}

// liveLines renders what is above the footer and not yet in scrollback: the
// header until it is printed, the live entries, and the reply streaming in.
func (m Model) liveLines() []string {
	w := m.width()
	var top []string
	if !m.headerPrinted {
		top = append(top, m.headerLines(true)...)
	}
	var prev *entry
	if m.committed > 0 {
		prev = &m.entries[m.committed-1]
	}
	live := m.renderEntries(m.entries[m.committed:], prev, w)
	if len(top) > 0 && len(live) > 0 {
		top = append(top, "")
	}
	top = append(top, live...)
	if m.cur.Len() > 0 {
		if len(top) > 0 {
			top = append(top, "")
		}
		top = append(top, strings.Split(m.md.renderMode(m.cur.String(), w, m.caps.NoColor, m.lightTheme()), "\n")...)
	}
	if m.btwRunning {
		if len(top) > 0 {
			top = append(top, "")
		}
		top = append(top, m.st.Accent.Render("◐ btw: ")+m.st.Strong.Render(cleanLine(m.btwQuestion)))
		if m.btwBuf != nil && m.btwBuf.Len() > 0 {
			for _, l := range strings.Split(m.md.renderMode(m.btwBuf.String(), max(16, w-4), m.caps.NoColor, m.lightTheme()), "\n") {
				top = append(top, m.st.Dim.Render("  │ ")+l)
			}
		}
	}
	// A pending approval sits inline after the transcript, at the command it asks
	// about (design main-approval).
	if m.approval != nil {
		if len(top) > 0 {
			top = append(top, "")
		}
		top = append(top, m.approvalBlock(w)...)
	}
	return top
}

func (m Model) View() string {
	top := m.liveLines()
	footer := m.footerLines()
	if m.h > 0 {
		room := m.h - len(footer)
		if room < 0 {
			room = 0
		}
		if len(top) > room {
			top = top[len(top)-room:]
		}
		// The gap between the content and the input: the screen rows not taken by
		// the live content or by scrollback lines still visible above the view.
		for pad := room - len(top) - m.printedLines; pad > 0; pad-- {
			top = append(top, "")
		}
	}
	return strings.Join(append(top, footer...), "\n")
}

// animFrame renders the launch animation's current frame while it plays; once it
// settles it resolves to the static header (TUI-19).
func (m Model) animFrame() string {
	if m.noSplash || m.anim.Done(m.frame) {
		return ""
	}
	return m.anim.RenderANSI(m.frame, m.caps)
}

// footerLines is the region pinned to the bottom: toasts, an open modal/picker/
// reverse-search/completion popup, the running status line, the input box and
// the keybar.
func (m Model) footerLines() []string {
	var parts []string
	if m.toasts != nil {
		if tv := m.toasts.View(m.width(), m.caps, m.themeMode); tv != "" {
			parts = append(parts, strings.Split(tv, "\n")...)
		}
	}
	switch {
	case m.phase == phasePlugins:
		parts = append(parts, strings.Split(m.viewPlugins(), "\n")...)
	case m.phase == phaseMCP && m.mcpPanel != nil:
		parts = append(parts, strings.Split(m.mcpPanel.View(), "\n")...)
	case m.phase == phaseResumePicker && m.resumePicker != nil:
		parts = append(parts, strings.Split(m.resumePicker.View(), "\n")...)
	case m.phase == phaseForkPicker && m.forkPicker != nil:
		parts = append(parts, strings.Split(m.forkPicker.View(), "\n")...)
	case m.phase == phaseDiff && m.diffView != nil:
		parts = append(parts, strings.Split(m.diffView.View(), "\n")...)
	case m.phase == phaseAgentsDash && m.agentsDash != nil:
		parts = append(parts, strings.Split(m.agentsDash.View(), "\n")...)
	case m.picker != nil:
		parts = append(parts, strings.Split(m.viewPicker(), "\n")...)
	case m.reverseSearch != nil && m.reverseSearch.Active():
		parts = append(parts, strings.Split(m.reverseSearch.View(m.width(), m.caps, m.themeMode), "\n")...)
	case m.popup != nil && m.popup.Active():
		parts = append(parts, strings.Split(m.popup.View(m.width(), m.caps, m.themeMode), "\n")...)
	case len(m.palette) > 0:
		parts = append(parts, strings.Split(m.viewPalette(), "\n")...)
	}
	if m.running && m.approval == nil {
		parts = append(parts, m.statusLine())
	}
	if !m.showKeyEntry() && m.mediaTray != nil && m.mediaTray.Count() > 0 {
		if trayView := m.mediaTray.Render(m.width(), m.caps, m.themeMode); trayView != "" {
			parts = append(parts, strings.Split(trayView, "\n")...)
		}
	}
	if m.showKeyEntry() {
		parts = append(parts, m.st.Text.Render(tuistrings.KeyEntryPrompt))
		parts = append(parts, strings.Split(m.inputBox([]string{m.st.Accent.Render("› ") + m.st.Text.Render(strings.Repeat("•", len([]rune(m.ta.Value()))))}), "\n")...)
		if m.authStatus != "" {
			parts = append(parts, m.st.Dim.Render(cleanLine(m.authStatus)))
		}
	} else {
		body := strings.Split(m.ta.View(), "\n")
		if m.ta.Value() == "" && !m.running && m.suggestions != nil && m.suggestions.Enabled() {
			if ghost := m.suggestions.ViewInline(m.st.Accent.Render("› "), m.width()-4, m.caps, m.themeMode); ghost != "" {
				body = []string{ghost}
			}
		}
		parts = append(parts, strings.Split(m.inputBox(body), "\n")...)
	}
	parts = append(parts, m.keybar())
	return parts
}

// statusLine is the live line above the input while a turn runs (TUI-6): the
// current step and how long the turn has run.
func (m Model) statusLine() string {
	step := m.step
	if step == "" {
		step = "thinking"
	}
	el := time.Since(m.turnStart).Truncate(time.Second)
	clock := fmt.Sprintf("%ds", int(el.Seconds()))
	if el >= time.Minute {
		clock = fmt.Sprintf("%dm%02ds", int(el.Minutes()), int(el.Seconds())%60)
	}
	return m.st.Accent.Render("● "+truncate(step, m.width()-40)+" … "+clock) +
		m.st.Dim.Render("   ·   esc to interrupt")
}

func truncate(s string, n int) string {
	if n < 8 {
		n = 8
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

var ansiStrip = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]`)

// transcriptText is the whole transcript as plain text (for tests and the
// screen-reader mode's parity).
func (m Model) transcriptText() string {
	return ansiStrip.ReplaceAllString(strings.Join(m.renderEntries(m.entries, nil, 100), "\n"), "")
}

// ansiTruncate cuts a styled line to width cells.
func ansiTruncate(s string, w int) string {
	if lipgloss.Width(s) <= w {
		return s
	}
	return ansi.Truncate(s, w-1, "…")
}
