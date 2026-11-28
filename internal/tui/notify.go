package tui

import (
	"context"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Completion and approval notifications (PRD v2 TUI-27).
//
// Emits configurable terminal (BEL / OSC 9 / OSC 777) and OS desktop alerts
// (macOS osascript / Linux notify-send) when a long turn completes or a turn
// blocks on approval, while suppressing desktop popups whenever the terminal
// reports focus via DECSET 1004. All text is sanitized and passed via argv
// (never shell-interpolated) to prevent terminal-escape or command injection.

// NotifyMode controls which notification transports are enabled.
type NotifyMode string

const (
	NotifyAuto    NotifyMode = "auto"
	NotifyBell    NotifyMode = "bell"
	NotifyDesktop NotifyMode = "desktop"
	NotifyOff     NotifyMode = "off"
)

// DefaultNotifyMinSeconds is the default minimum turn duration before emitting
// a completion alert (TUI-27).
const DefaultNotifyMinSeconds = 15

// DECSET 1004 terminal focus reporting control sequences (TUI-27).
const (
	EnableFocusReportingSeq  = "\x1b[?1004h"
	DisableFocusReportingSeq = "\x1b[?1004l"
)

// ParseFocusEvent decodes a DECSET 1004 focus sequence (\x1b[I focused, \x1b[O unfocused).
func ParseFocusEvent(seq string) (focused bool, ok bool) {
	switch seq {
	case "\x1b[I":
		return true, true
	case "\x1b[O":
		return false, true
	default:
		return false, false
	}
}

// ParseNotifyMode normalizes a notifications.mode config string, defaulting to NotifyAuto.
func ParseNotifyMode(s string) NotifyMode {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "bell":
		return NotifyBell
	case "desktop":
		return NotifyDesktop
	case "off":
		return NotifyOff
	default:
		return NotifyAuto
	}
}

// NotifyConfig configures AlertNotifier.
type NotifyConfig struct {
	Mode       NotifyMode
	Sound      bool
	MinSeconds int       // <0 defaults to DefaultNotifyMinSeconds (15); 0 means always alert
	Writer     io.Writer // terminal stream for BEL / OSC 9 / OSC 777; nil disables terminal writes
	Term       string    // TERM env value
	TermProg   string    // TERM_PROGRAM env value
	GOOS       string    // target OS override for tests; "" uses runtime.GOOS
	// ExecCmd runs desktop alert binaries (osascript / notify-send); nil uses exec.CommandContext.
	ExecCmd func(ctx context.Context, name string, args ...string) error
}

// AlertNotifier implements Notifier with BEL, OSC 9/777, macOS/Linux desktop
// alerts, minimum-duration gating, and DECSET 1004 focus suppression (TUI-27).
type AlertNotifier struct {
	mu       sync.Mutex
	cfg      NotifyConfig
	focused  bool
	lastErr  error
	execFunc func(ctx context.Context, name string, args ...string) error
}

var _ Notifier = (*AlertNotifier)(nil)

// NewAlertNotifier builds a production Notifier from cfg.
func NewAlertNotifier(cfg NotifyConfig) *AlertNotifier {
	if cfg.Mode == "" {
		cfg.Mode = NotifyAuto
	}
	if cfg.MinSeconds < 0 {
		cfg.MinSeconds = DefaultNotifyMinSeconds
	}
	if cfg.GOOS == "" {
		cfg.GOOS = runtime.GOOS
	}
	execFn := cfg.ExecCmd
	if execFn == nil {
		execFn = defaultNotifyExec
	}
	return &AlertNotifier{cfg: cfg, execFunc: execFn}
}

func defaultNotifyExec(ctx context.Context, name string, args ...string) error {
	path, err := exec.LookPath(name)
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, path, args...)
	return cmd.Run()
}

// SetFocused records DECSET 1004 focus state. When focused is true, desktop
// popups are suppressed so notifications do not interrupt active work.
func (n *AlertNotifier) SetFocused(focused bool) {
	n.mu.Lock()
	n.focused = focused
	n.mu.Unlock()
}

// Focused reports the current tracked terminal focus state.
func (n *AlertNotifier) Focused() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.focused
}

// NotifyIfElapsed applies the notifications.min_seconds threshold to turn
// completions while always delivering immediate approval and error alerts.
func (n *AlertNotifier) NotifyIfElapsed(kind NotifyKind, elapsed time.Duration, title, body string) bool {
	n.mu.Lock()
	minSec := n.cfg.MinSeconds
	mode := n.cfg.Mode
	n.mu.Unlock()
	if mode == NotifyOff {
		return false
	}
	if kind == NotifyTurnComplete && minSec > 0 && elapsed < time.Duration(minSec)*time.Second {
		return false
	}
	n.Notify(kind, title, body)
	return true
}

// Notify dispatches an alert of kind using the configured transport and focus rules.
func (n *AlertNotifier) Notify(kind NotifyKind, title, body string) {
	n.mu.Lock()
	cfg := n.cfg
	focused := n.focused
	execFn := n.execFunc
	n.mu.Unlock()

	if cfg.Mode == NotifyOff {
		return
	}

	safeTitle := SanitizeNotificationText(title, 120)
	if safeTitle == "" {
		safeTitle = defaultNotifyTitle(kind)
	}
	safeBody := SanitizeNotificationText(body, 240)

	switch cfg.Mode {
	case NotifyBell:
		n.writeTerm("\a")
	case NotifyDesktop:
		if !focused {
			n.sendDesktop(cfg, execFn, safeTitle, safeBody)
		}
	case NotifyAuto:
		n.writeTerm(formatTerminalAlert(cfg.Term, cfg.TermProg, safeTitle, safeBody))
		if !focused {
			n.sendDesktop(cfg, execFn, safeTitle, safeBody)
		}
	}
}

// LastError returns the most recent transport error (for diagnostics/tests).
func (n *AlertNotifier) LastError() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.lastErr
}

func (n *AlertNotifier) writeTerm(seq string) {
	n.mu.Lock()
	w := n.cfg.Writer
	if w != nil && seq != "" {
		_, n.lastErr = io.WriteString(w, seq)
	}
	n.mu.Unlock()
}

func (n *AlertNotifier) sendDesktop(cfg NotifyConfig, execFn func(context.Context, string, ...string) error, title, body string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	var err error
	switch cfg.GOOS {
	case "darwin":
		// Pass title and body strictly via argv into `on run argv` so quotes,
		// backslashes, or shell metacharacters can never inject AppleScript or shell commands.
		script := `display notification (item 2 of argv) with title (item 1 of argv)`
		if cfg.Sound {
			script += ` sound name "Glass"`
		}
		err = execFn(ctx, "osascript",
			"-e", "on run argv",
			"-e", script,
			"-e", "end run",
			"--", title, body,
		)
	case "linux":
		// Use `--` end-of-options sentinel so a leading `-` in title/body cannot inject flags.
		err = execFn(ctx, "notify-send", "--app-name=Gravity", "--", title, body)
	default:
		return
	}
	if err != nil {
		n.mu.Lock()
		n.lastErr = err
		n.mu.Unlock()
	}
}

// formatTerminalAlert chooses OSC 9, OSC 777, or plain BEL based on terminal identity.
func formatTerminalAlert(term, termProg, title, body string) string {
	tp := strings.ToLower(strings.TrimSpace(termProg))
	tm := strings.ToLower(strings.TrimSpace(term))

	// Strip semicolons before embedding in OSC payloads so a crafted string
	// cannot inject extra OSC parameters.
	oscTitle := strings.ReplaceAll(title, ";", " ")
	oscBody := strings.ReplaceAll(body, ";", " ")

	switch {
	case strings.Contains(tp, "iterm"), strings.Contains(tp, "wezterm"), strings.Contains(tp, "ghostty"):
		msg := oscTitle
		if oscBody != "" {
			msg = oscTitle + ": " + oscBody
		}
		return fmt.Sprintf("\x1b]9;%s\x07", msg)
	case strings.Contains(tm, "rxvt"), strings.Contains(tm, "foot"), strings.Contains(tm, "kitty"), strings.Contains(tp, "vte"):
		return fmt.Sprintf("\x1b]777;notify;%s;%s\x07", oscTitle, oscBody)
	default:
		return "\a"
	}
}

func defaultNotifyTitle(kind NotifyKind) string {
	switch kind {
	case NotifyApproval:
		return "Gravity needs approval"
	case NotifyError:
		return "Gravity turn failed"
	default:
		return "Gravity finished"
	}
}

// SanitizeNotificationText strips ANSI CSI/OSC sequences and all remaining
// C0/C1 control characters (including ESC, BEL, and NUL), collapses whitespace
// and newlines to single spaces, and caps length.
func SanitizeNotificationText(s string, max int) string {
	s = stripTerminalSequences(s)
	var b strings.Builder
	prevSpace := false
	for _, r := range s {
		switch {
		case r == '\n' || r == '\r' || r == '\t' || r == ' ':
			if !prevSpace && b.Len() > 0 {
				b.WriteByte(' ')
				prevSpace = true
			}
		case r < 0x20 || (r >= 0x7f && r <= 0x9f):
			// drop C0, DEL, and C1 controls including ESC (0x1b) and BEL (0x07)
		default:
			b.WriteRune(r)
			prevSpace = false
		}
		if max > 0 && b.Len() >= max {
			break
		}
	}
	return strings.TrimSpace(b.String())
}
