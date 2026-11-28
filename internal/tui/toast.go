package tui

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/fledgeling-co/gravity/internal/theme"
)

// Non-blocking auto-dismissing terminal toast stack (TUI-24).
//
// Toasts convey short transient feedback (info, success, warn, error) without
// interrupting typing or stealing focus. Every message is stripped of terminal
// escape sequences and control characters before storage (SEC-3), and every
// severity carries both an explicit glyph/word label and WCAG-AA light/dark
// colour tokens that degrade cleanly under NO_COLOR (TUI-17, TUI-18).

// ToastLevel classifies a toast notification's severity.
type ToastLevel string

const (
	ToastInfo    ToastLevel = "info"
	ToastSuccess ToastLevel = "success"
	ToastWarn    ToastLevel = "warn"
	ToastError   ToastLevel = "error"
)

const (
	// DefaultToastTTL is the auto-dismiss lifetime for info/success/warn toasts.
	DefaultToastTTL = 4 * time.Second
	// ErrorToastTTL is the auto-dismiss lifetime for error toasts.
	ErrorToastTTL = 6 * time.Second
	// MaxVisibleToasts caps how many toasts render simultaneously so the inline
	// layout never crowds out the transcript or composer.
	MaxVisibleToasts = 3
	// MaxToastQueue caps retained active toasts.
	MaxToastQueue = 8
)

// Toast is a single active notification in a ToastStack.
type Toast struct {
	ID        uint64
	Level     ToastLevel
	Message   string
	CreatedAt time.Time
	ExpiresAt time.Time
}

// ToastExpireMsg is fired by Bubble Tea timers to prune expired toasts.
type ToastExpireMsg struct {
	ID uint64
}

// ToastStack manages non-blocking auto-dismissing terminal notifications.
type ToastStack struct {
	items      []Toast
	nextID     uint64
	maxVisible int
	maxQueue   int
	now        func() time.Time
}

// NewToastStack creates a toast stack with default limits and wall clock.
func NewToastStack() *ToastStack {
	return &ToastStack{
		maxVisible: MaxVisibleToasts,
		maxQueue:   MaxToastQueue,
		now:        time.Now,
	}
}

func (s *ToastStack) clock() time.Time {
	if s != nil && s.now != nil {
		return s.now()
	}
	return time.Now()
}

// ansiControlStripRe strips 7-bit ESC and 8-bit C1 ANSI CSI, OSC (BEL or ST
// terminated), DCS, APC, PM, and SOS escape sequences so forged terminal
// commands vanish completely instead of leaving printable parameter fragments
// behind.
var ansiControlStripRe = regexp.MustCompile(
	`\x1b(?:\[[0-9;?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[PX^_][^\x1b]*\x1b\\|[@-Z\\-_])` +
		`|\x{009b}[0-9;?]*[ -/]*[@-~]` +
		`|\x{009d}[^\x07\x{009c}\x1b]*(?:\x07|\x{009c}|\x1b\\)` +
		`|[\x{0090}\x{0098}\x{009e}\x{009f}][^\x{009c}\x1b]*(?:\x{009c}|\x1b\\)`,
)

// SanitizeToastText removes ANSI escape sequences and C0/C1 control runes and
// collapses whitespace into a safe single line for terminal display (SEC-3).
func SanitizeToastText(raw string) string {
	stripped := ansi.Strip(ansiControlStripRe.ReplaceAllString(raw, ""))
	cleaned := cleanLine(stripped)
	return strings.Join(strings.Fields(cleaned), " ")
}

// Push adds a toast to the stack and returns its ID along with a Bubble Tea
// timer command that emits ToastExpireMsg when the toast expires. Empty
// messages (after sanitization) are ignored.
func (s *ToastStack) Push(level ToastLevel, message string, ttl time.Duration) (uint64, tea.Cmd) {
	if s == nil {
		return 0, nil
	}
	msg := SanitizeToastText(message)
	if msg == "" {
		return 0, nil
	}
	switch level {
	case ToastInfo, ToastSuccess, ToastWarn, ToastError:
	default:
		level = ToastInfo
	}
	if ttl <= 0 {
		if level == ToastError {
			ttl = ErrorToastTTL
		} else {
			ttl = DefaultToastTTL
		}
	}

	now := s.clock()
	s.Prune(now)

	// Deduplicate an already-active identical toast by refreshing its lifetime.
	for i := range s.items {
		if s.items[i].Level == level && s.items[i].Message == msg {
			s.items[i].CreatedAt = now
			s.items[i].ExpiresAt = now.Add(ttl)
			id := s.items[i].ID
			// Move refreshed toast to the newest end.
			refreshed := s.items[i]
			s.items = append(s.items[:i], s.items[i+1:]...)
			s.items = append(s.items, refreshed)
			return id, toastTick(id, ttl)
		}
	}

	s.nextID++
	id := s.nextID
	s.items = append(s.items, Toast{
		ID:        id,
		Level:     level,
		Message:   msg,
		CreatedAt: now,
		ExpiresAt: now.Add(ttl),
	})
	maxQ := s.maxQueue
	if maxQ <= 0 {
		maxQ = MaxToastQueue
	}
	if len(s.items) > maxQ {
		s.items = s.items[len(s.items)-maxQ:]
	}
	return id, toastTick(id, ttl)
}

func toastTick(id uint64, ttl time.Duration) tea.Cmd {
	return tea.Tick(ttl, func(time.Time) tea.Msg {
		return ToastExpireMsg{ID: id}
	})
}

// Info pushes an informational toast with DefaultToastTTL.
func (s *ToastStack) Info(msg string) (uint64, tea.Cmd) {
	return s.Push(ToastInfo, msg, DefaultToastTTL)
}

// Success pushes a success toast with DefaultToastTTL.
func (s *ToastStack) Success(msg string) (uint64, tea.Cmd) {
	return s.Push(ToastSuccess, msg, DefaultToastTTL)
}

// Warn pushes a warning toast with DefaultToastTTL.
func (s *ToastStack) Warn(msg string) (uint64, tea.Cmd) {
	return s.Push(ToastWarn, msg, DefaultToastTTL)
}

// Error pushes an error toast with ErrorToastTTL.
func (s *ToastStack) Error(msg string) (uint64, tea.Cmd) {
	return s.Push(ToastError, msg, ErrorToastTTL)
}

// Dismiss removes the toast with id. It reports whether a toast was removed.
func (s *ToastStack) Dismiss(id uint64) bool {
	if s == nil {
		return false
	}
	for i := range s.items {
		if s.items[i].ID == id {
			s.items = append(s.items[:i], s.items[i+1:]...)
			return true
		}
	}
	return false
}

// DismissAll clears every active toast.
func (s *ToastStack) DismissAll() {
	if s == nil {
		return
	}
	s.items = nil
}

// Prune removes every toast whose ExpiresAt <= now and returns how many were
// removed.
func (s *ToastStack) Prune(now time.Time) int {
	if s == nil || len(s.items) == 0 {
		return 0
	}
	kept := s.items[:0]
	removed := 0
	for _, t := range s.items {
		if !now.Before(t.ExpiresAt) {
			removed++
			continue
		}
		kept = append(kept, t)
	}
	s.items = kept
	return removed
}

// Update handles ToastExpireMsg by pruning expired toasts. It reports whether
// the visible toast list changed.
func (s *ToastStack) Update(msg tea.Msg) bool {
	if s == nil {
		return false
	}
	exp, ok := msg.(ToastExpireMsg)
	if !ok {
		return false
	}
	now := s.clock()
	removed := s.Prune(now)
	// Also dismiss if the timer fired slightly before wall-clock granularity for
	// that specific ID while still honouring refreshed lifetimes.
	if removed == 0 && exp.ID != 0 {
		for _, t := range s.items {
			if t.ID == exp.ID && !now.Add(time.Millisecond).Before(t.ExpiresAt) {
				if s.Dismiss(exp.ID) {
					return true
				}
			}
		}
	}
	return removed > 0
}

// Active returns all currently non-expired toasts, oldest first.
func (s *ToastStack) Active() []Toast {
	if s == nil {
		return nil
	}
	s.Prune(s.clock())
	if len(s.items) == 0 {
		return nil
	}
	out := make([]Toast, len(s.items))
	copy(out, s.items)
	return out
}

// Count returns the number of currently active (non-expired) toasts.
func (s *ToastStack) Count() int {
	if s == nil {
		return 0
	}
	s.Prune(s.clock())
	return len(s.items)
}

// View renders the active toast stack fitted to width using Unicode glyphs.
func (s *ToastStack) View(width int, caps theme.Caps, mode theme.Mode) string {
	return s.ViewWithASCII(width, caps, mode, false)
}

// ViewWithASCII renders up to MaxVisibleToasts most-recent active toasts,
// respecting WCAG-AA light/dark palettes and NO_COLOR, with explicit severity
// labels so meaning never depends on colour alone (TUI-17, TUI-18, TUI-24).
func (s *ToastStack) ViewWithASCII(width int, caps theme.Caps, mode theme.Mode, ascii bool) string {
	active := s.Active()
	if len(active) == 0 {
		return ""
	}
	if width < 24 {
		width = 80
	}
	maxVis := s.maxVisible
	if maxVis <= 0 {
		maxVis = MaxVisibleToasts
	}
	hidden := 0
	visible := active
	if len(visible) > maxVis {
		hidden = len(visible) - maxVis
		visible = visible[len(visible)-maxVis:]
	}

	resolved := theme.ResolveMode(mode)
	st := theme.NewStylesForMode(caps, resolved)

	lines := make([]string, 0, len(visible)+1)
	for _, t := range visible {
		badge := toastBadge(t.Level, ascii)
		badgeStyle := toastStyle(t.Level, caps, resolved)
		prefix := badgeStyle.Render(badge) + " "
		prefixW := lipgloss.Width(prefix)
		msgMax := width - prefixW
		if msgMax < 4 {
			msgMax = 4
		}
		body := t.Message
		if lipgloss.Width(body) > msgMax {
			body = ansi.Truncate(body, msgMax, "…")
		}
		line := prefix + st.Text.Render(body)
		if lipgloss.Width(line) > width {
			line = ansi.Truncate(line, width, "…")
		}
		lines = append(lines, line)
	}
	if hidden > 0 {
		more := fmt.Sprintf("  +%d more notifications", hidden)
		if lipgloss.Width(more) > width {
			more = ansi.Truncate(more, width, "…")
		}
		lines = append(lines, st.Dim.Render(more))
	}
	return strings.Join(lines, "\n")
}

func toastBadge(level ToastLevel, ascii bool) string {
	switch level {
	case ToastSuccess:
		if ascii {
			return "[ok]  "
		}
		return "✓ ok   "
	case ToastWarn:
		if ascii {
			return "[warn]"
		}
		return "▲ warn "
	case ToastError:
		if ascii {
			return "[err] "
		}
		return "✗ error"
	default:
		if ascii {
			return "[info]"
		}
		return "● info "
	}
}

// toastColor returns the WCAG-AA foreground colour for a toast level in dark or
// light mode.
func toastColor(level ToastLevel, mode theme.Mode) theme.Color {
	if mode == theme.ModeLight {
		switch level {
		case ToastSuccess:
			return theme.LightOK
		case ToastWarn:
			return theme.LightWarn
		case ToastError:
			return theme.LightDanger
		default:
			return theme.LightAccent
		}
	}
	switch level {
	case ToastSuccess:
		return theme.OK
	case ToastWarn:
		return theme.Warn
	case ToastError:
		return theme.Danger
	default:
		return theme.Accent
	}
}

func toastStyle(level ToastLevel, caps theme.Caps, mode theme.Mode) lipgloss.Style {
	if caps.NoColor {
		return lipgloss.NewStyle()
	}
	return lipgloss.NewStyle().Foreground(toastColor(level, mode).Lip()).Bold(true)
}
