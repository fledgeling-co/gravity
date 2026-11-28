package tui

import (
	"context"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/theme"
)

// Opt-in predictive next-prompt ghost text (TUI-32, ui.prompt_suggestions).
//
// Strictly OFF by default (`ui.prompt_suggestions=false`) so Gravity spends
// zero extra tokens and spawns zero background goroutines unless the user
// explicitly opts in. When enabled, fast local post-turn heuristics populate
// immediate ghost text and an optional debounced, context-cancellable async
// callback can refine it. All ghost text is secret-redacted and stripped of
// ANSI/OSC/C0/C1 control sequences before rendering.

var _ PromptSuggester = (*SuggestionController)(nil)

const (
	defaultSuggestDebounce = 250 * time.Millisecond
	defaultSuggestTimeout  = 3 * time.Second
	maxSuggestionRunes     = 120
)

// TurnSignals summarizes what the completed turn did so local heuristics can
// propose a grounded next prompt with zero token cost.
type TurnSignals struct {
	EditedFiles int
	RanDiff     bool
	TestsFailed bool
	TestsPassed bool
	CreatedPlan bool
	HadError    bool
	Outcome     string
}

// SuggestionConfig configures a SuggestionController.
type SuggestionConfig struct {
	// Enabled mirrors `ui.prompt_suggestions`; strictly false by default.
	Enabled bool
	// AsyncFn is an optional model-backed suggester invoked only when Enabled is
	// true, after Debounce elapses, with a bounded cancellable context.
	AsyncFn func(ctx context.Context, lastUser, lastAssistant string) (string, error)
	// Debounce delays async model calls; defaults to 250ms.
	Debounce time.Duration
	// Timeout bounds each async model call; defaults to 3s.
	Timeout time.Duration
	// Redactor scrubs secrets before showing ghost text; defaults to redact.New().
	Redactor *redact.Redactor
}

// PromptSuggestionMsg delivers an asynchronous suggestion result to Bubble Tea.
type PromptSuggestionMsg struct {
	Gen  uint64
	Text string
	Err  error
}

// SuggestionAction reports how SuggestionController handled a composer key.
type SuggestionAction int

const (
	SuggestionActionNone SuggestionAction = iota
	SuggestionActionAccept
	SuggestionActionDismiss
)

// SuggestionController manages opt-in ghost-text next-prompt suggestions and
// implements tui.PromptSuggester (TUI-32). All methods are safe under -race.
type SuggestionController struct {
	mu       sync.Mutex
	enabled  bool
	asyncFn  func(ctx context.Context, lastUser, lastAssistant string) (string, error)
	debounce time.Duration
	timeout  time.Duration
	redactor *redact.Redactor

	gen    uint64
	cancel context.CancelFunc
	ghost  string
}

// NewSuggestionController constructs a SuggestionController. When cfg.Enabled
// is false (the default), zero callbacks run and zero tokens are spent.
func NewSuggestionController(cfg SuggestionConfig) *SuggestionController {
	debounce := cfg.Debounce
	if debounce <= 0 {
		debounce = defaultSuggestDebounce
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultSuggestTimeout
	}
	red := cfg.Redactor
	if red == nil {
		red = redact.New()
	}
	return &SuggestionController{
		enabled:  cfg.Enabled,
		asyncFn:  cfg.AsyncFn,
		debounce: debounce,
		timeout:  timeout,
		redactor: red,
	}
}

// Enabled reports whether opt-in prompt suggestions are enabled.
func (s *SuggestionController) Enabled() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.enabled
}

// SetEnabled turns prompt suggestions on or off. Turning them off immediately
// cancels any in-flight async call and clears visible ghost text.
func (s *SuggestionController) SetEnabled(on bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.enabled = on
	if !on {
		s.invalidateLocked()
	}
	s.mu.Unlock()
}

// GhostText returns the current sanitized suggestion, or "" when inactive.
func (s *SuggestionController) GhostText() string {
	if s == nil {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.enabled {
		return ""
	}
	return s.ghost
}

// Dismiss clears any visible ghost text and cancels any in-flight async call.
func (s *SuggestionController) Dismiss() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.invalidateLocked()
	s.mu.Unlock()
}

// Close cancels any in-flight async suggestion cleanly on TUI shutdown.
func (s *SuggestionController) Close() {
	s.Dismiss()
}

func (s *SuggestionController) invalidateLocked() {
	s.gen++
	s.ghost = ""
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
}

// Suggest implements tui.PromptSuggester. When disabled (the default), it
// returns ("", nil) immediately with zero async calls and zero token spend.
func (s *SuggestionController) Suggest(ctx context.Context, lastUser, lastAssistant string) (string, error) {
	if s == nil {
		return "", nil
	}
	s.mu.Lock()
	enabled := s.enabled
	asyncFn := s.asyncFn
	timeout := s.timeout
	red := s.redactor
	s.mu.Unlock()

	if !enabled {
		return "", nil
	}

	if asyncFn != nil {
		reqCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		raw, err := asyncFn(reqCtx, lastUser, lastAssistant)
		if err != nil {
			return "", err
		}
		if clean := sanitizeSuggestion(raw, red); clean != "" {
			return clean, nil
		}
	}
	return sanitizeSuggestion(HeuristicSuggestion(TurnSignals{}, lastUser, lastAssistant), red), nil
}

// OnTurnComplete updates ghost text after a turn finishes. When disabled, it
// returns nil immediately with zero goroutines and zero tokens. When enabled,
// it immediately applies fast local heuristics and optionally returns a
// debounced, context-cancellable tea.Cmd for the async model callback.
func (s *SuggestionController) OnTurnComplete(sig TurnSignals, lastUser, lastAssistant string) tea.Cmd {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if !s.enabled {
		s.invalidateLocked()
		s.mu.Unlock()
		return nil
	}
	// Cancel any prior pending request and advance generation.
	s.invalidateLocked()
	myGen := s.gen
	s.ghost = sanitizeSuggestion(HeuristicSuggestion(sig, lastUser, lastAssistant), s.redactor)

	asyncFn := s.asyncFn
	if asyncFn == nil {
		s.mu.Unlock()
		return nil
	}
	debounce := s.debounce
	timeout := s.timeout
	red := s.redactor

	reqCtx, cancel := context.WithCancel(context.Background())
	s.cancel = cancel
	s.mu.Unlock()

	return func() tea.Msg {
		defer cancel()
		timer := time.NewTimer(debounce)
		select {
		case <-reqCtx.Done():
			timer.Stop()
			return PromptSuggestionMsg{Gen: myGen, Err: reqCtx.Err()}
		case <-timer.C:
		}

		callCtx, callCancel := context.WithTimeout(reqCtx, timeout)
		defer callCancel()
		raw, err := asyncFn(callCtx, lastUser, lastAssistant)
		if err != nil {
			return PromptSuggestionMsg{Gen: myGen, Err: err}
		}
		return PromptSuggestionMsg{
			Gen:  myGen,
			Text: sanitizeSuggestion(raw, red),
		}
	}
}

// Update processes PromptSuggestionMsg from an async suggestion command. Stale,
// cancelled, or disabled results are ignored cleanly.
func (s *SuggestionController) Update(msg tea.Msg) bool {
	if s == nil {
		return false
	}
	res, ok := msg.(PromptSuggestionMsg)
	if !ok {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.enabled || res.Gen != s.gen || res.Err != nil || res.Text == "" {
		return false
	}
	s.ghost = sanitizeSuggestion(res.Text, s.redactor)
	return s.ghost != ""
}

// HandleKey accepts ghost text on Tab or Right arrow when inputValue is empty,
// and dismisses ghost text immediately on any other key (or whenever input is
// non-empty) so typing is never obstructed (TUI-32).
func (s *SuggestionController) HandleKey(msg tea.KeyMsg, inputValue string) (SuggestionAction, string) {
	if s == nil {
		return SuggestionActionNone, ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.enabled || (s.ghost == "" && s.cancel == nil) {
		return SuggestionActionNone, ""
	}
	if inputValue != "" {
		s.invalidateLocked()
		return SuggestionActionDismiss, ""
	}
	if s.ghost != "" && (msg.Type == tea.KeyTab || msg.Type == tea.KeyRight) {
		accepted := s.ghost
		s.invalidateLocked()
		return SuggestionActionAccept, accepted
	}
	s.invalidateLocked()
	return SuggestionActionDismiss, ""
}

// View renders the dimmed, ANSI-sanitized ghost text sized to width (WCAG-AA
// light/dark + NO_COLOR). Returns "" when disabled or no suggestion is active.
func (s *SuggestionController) View(width int, caps theme.Caps, mode theme.Mode) string {
	return s.ViewInline("", width, caps, mode)
}

// ViewInline renders ghost text immediately to the right of promptPrefix (for
// example "› ") when the composer is empty. Under NO_COLOR it emits zero ANSI
// escape sequences and includes an explicit "[tab]" cue (TUI-18).
func (s *SuggestionController) ViewInline(promptPrefix string, width int, caps theme.Caps, mode theme.Mode) string {
	ghost := s.GhostText()
	if ghost == "" {
		return ""
	}
	if width < 24 {
		width = 80
	}
	resolved := theme.ResolveMode(mode)
	st := theme.NewStylesForMode(caps, resolved)

	suffix := "  tab"
	if caps.NoColor {
		suffix = " [tab]"
	}
	prefixW := lipgloss.Width(promptPrefix)
	suffixW := lipgloss.Width(suffix)
	avail := width - prefixW - suffixW
	if avail < 8 {
		suffix = ""
		avail = maxInt(4, width-prefixW)
	}
	display := ghost
	if lipgloss.Width(display) > avail {
		display = ansi.Truncate(display, avail, "…")
	}

	if caps.NoColor {
		return promptPrefix + display + suffix
	}
	return promptPrefix + st.Dim.Render(display+suffix)
}

// HeuristicSuggestion proposes a fast, zero-token follow-up prompt from the
// completed turn's signals and summary (TUI-32).
func HeuristicSuggestion(sig TurnSignals, lastUser, lastAssistant string) string {
	lowUser := strings.ToLower(strings.TrimSpace(lastUser))
	lowAsst := strings.ToLower(strings.TrimSpace(lastAssistant))

	switch {
	case sig.TestsFailed || sig.HadError || strings.Contains(lowAsst, "--- fail:") || strings.Contains(lowAsst, "failed tests"):
		return "Fix the failing tests and re-run verification"
	case sig.RanDiff || strings.HasPrefix(lowUser, "/diff") || strings.Contains(lowUser, "git diff"):
		return "Draft a commit message for these changes"
	case sig.EditedFiles > 0 && sig.TestsPassed:
		return "Draft a commit message for these changes"
	case sig.EditedFiles > 0:
		return "Run the test suite and fix any failures"
	case sig.CreatedPlan || strings.HasPrefix(lowUser, "/plan"):
		return "Implement the first step of the plan"
	case strings.Contains(lowAsst, "updated ") && (strings.Contains(lowAsst, ".go") || strings.Contains(lowAsst, ".ts")):
		return "Run the test suite and fix any failures"
	case strings.HasPrefix(lowUser, "explain ") || strings.HasPrefix(lowUser, "how does "):
		return "Suggest improvements or edge cases to test"
	default:
		return ""
	}
}

func sanitizeSuggestion(raw string, red *redact.Redactor) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	if red == nil {
		red = redact.New()
	}
	scrubbed := red.Redact(raw)
	clean := SanitizeToastText(scrubbed)
	if clean == "" {
		return ""
	}
	runes := []rune(clean)
	if len(runes) > maxSuggestionRunes {
		clean = strings.TrimSpace(string(runes[:maxSuggestionRunes-1])) + "…"
	}
	return clean
}
