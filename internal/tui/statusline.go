package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/sandbox"
	"github.com/fledgeling-co/gravity/internal/shell"
	"github.com/fledgeling-co/gravity/internal/theme"
)

// Persistent always-visible statusline and sandboxed custom statusline command
// runner (PRD v2 TUI-28).
//
// The built-in statusline keeps model, permission mode, git branch, active
// session title, working-view context %, session tokens, and session USD cost
// visible even when idle. An optional user-only `ui.statusline_command` runs
// strictly inside a read-only OS sandbox (refusing unsandboxed execution per
// SBX-5), receives JSON state on stdin, is bounded by a 200ms timeout with full
// process-group cleanup, and has its output secret-redacted and ANSI-sanitized.

// StatuslineTimeout is the hard execution timeout for ui.statusline_command (TUI-28).
const StatuslineTimeout = 200 * time.Millisecond

const (
	statuslineKillGrace = 100 * time.Millisecond
	statuslineMaxBytes  = 4096
	statuslineMaxChars  = 200
)

// StatuslineState holds the live session metrics rendered on the always-visible
// status bar and passed as JSON on stdin to ui.statusline_command (TUI-28).
type StatuslineState struct {
	Model         string  `json:"model"`
	Thinking      string  `json:"thinking,omitempty"`
	Mode          string  `json:"mode"`
	Branch        string  `json:"git_branch,omitempty"`
	SessionTitle  string  `json:"session_title,omitempty"`
	SessionID     string  `json:"session_id,omitempty"`
	WorkDir       string  `json:"cwd,omitempty"`
	ContextPct    int     `json:"context_pct"`
	SessionTokens int     `json:"session_tokens"`
	SessionCost   float64 `json:"session_cost_usd"`
	Priced        bool    `json:"priced"`
	Running       bool    `json:"running"`
	QueuedCount   int     `json:"queued_count,omitempty"`
}

// RenderStatusline renders the always-visible composer status bar (TUI-28),
// remaining visible even when idle and degrading cleanly at narrow widths.
// All dynamic fields and custom output are stripped of terminal escapes.
func RenderStatusline(st theme.Styles, width int, state StatuslineState, custom string) string {
	if width < 24 {
		width = 80
	}
	narrow := width < narrowWidth

	modelName := cleanLine(strings.TrimSpace(state.Model))
	if modelName == "" {
		modelName = "gemini"
	}
	if think := cleanLine(strings.TrimSpace(state.Thinking)); think != "" && !narrow {
		modelName += " · " + think
	}

	mode := modeChip(cleanLine(strings.TrimSpace(state.Mode)), narrow)

	var left []string
	left = append(left, st.Accent.Render(mode))
	left = append(left, st.Strong.Render(modelName))

	if branch := cleanLine(strings.TrimSpace(state.Branch)); branch != "" {
		left = append(left, st.Text.Render("git:"+truncate(branch, 24)))
	}
	if title := cleanLine(strings.TrimSpace(state.SessionTitle)); title != "" && !narrow {
		left = append(left, st.Dim.Render(truncate(title, 28)))
	}
	if state.QueuedCount > 0 {
		left = append(left, st.Accent.Render(fmt.Sprintf("+%d queued", state.QueuedCount)))
	}

	var right []string
	right = append(right, fmt.Sprintf("%d%% ctx", state.ContextPct))
	right = append(right, formatCompactTokens(state.SessionTokens))
	if state.Priced {
		right = append(right, fmt.Sprintf("$%.2f", state.SessionCost))
	} else {
		right = append(right, "$0.00")
	}

	sep := st.Dim.Render(" · ")
	line := strings.Join(left, sep) + sep + st.Dim.Render(strings.Join(right, " · "))

	if c := cleanLine(strings.TrimSpace(custom)); c != "" {
		line += sep + st.Text.Render(truncate(c, 60))
	}
	return ansiTruncate(line, width)
}

func formatCompactTokens(n int) string {
	if n < 0 {
		n = 0
	}
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM tok", float64(n)/1_000_000)
	case n >= 1000:
		return fmt.Sprintf("%.1fk tok", float64(n)/1000)
	default:
		return fmt.Sprintf("%d tok", n)
	}
}

// StatuslineExecConfig configures sandboxed execution of ui.statusline_command.
type StatuslineExecConfig struct {
	Command      string
	WorkDir      string
	Home         string
	SandboxState sandbox.State    // MUST be sandbox.StateBwrap (Seatbelt on macOS / bwrap on Linux)
	Timeout      time.Duration    // <=0 uses StatuslineTimeout (200ms); values > StatuslineTimeout are clamped
	Redactor     *redact.Redactor // optional; falls back to default built-in secret patterns
	GOOS         string           // OS override for sandbox arg generation in tests; "" uses runtime.GOOS
}

// RunStatuslineCommand executes ui.statusline_command inside a read-only OS
// sandbox with JSON state on stdin, a hard 200ms timeout, stripped Gravity env
// vars, secret redaction, and ANSI/control sanitization (TUI-28, SBX-5).
//
// Fail-closed: if no full OS sandbox is active (StateNone, StateHostDeclared,
// StatePartial, or empty), execution is refused with SANDBOX_UNAVAILABLE.
func RunStatuslineCommand(ctx context.Context, cfg StatuslineExecConfig, state StatuslineState) (string, error) {
	command := strings.TrimSpace(cfg.Command)
	if command == "" {
		return "", nil
	}
	if cfg.SandboxState != sandbox.StateBwrap {
		return "", errs.New(errs.ReasonSandboxUnavailable,
			"statusline command refused: a full OS sandbox is required (SBX-5)",
			map[string]string{"sandboxState": string(cfg.SandboxState)})
	}
	if strings.TrimSpace(cfg.WorkDir) == "" {
		return "", errs.New(errs.ReasonSandboxUnavailable,
			"statusline command refused: workspace directory is empty", nil)
	}
	timeout := cfg.Timeout
	if timeout <= 0 || timeout > StatuslineTimeout {
		timeout = StatuslineTimeout
	}
	goos := cfg.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	home := cfg.Home
	if home == "" {
		home, _ = os.UserHomeDir()
	}

	payload, err := json.Marshal(state)
	if err != nil {
		return "", fmt.Errorf("encode statusline state: %w", err)
	}

	argv, err := statuslineSandboxArgv(goos, cfg.WorkDir, home, []string{"sh", "-c", command})
	if err != nil {
		return "", err
	}

	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(cctx, argv[0], argv[1:]...)
	cmd.Dir = cfg.WorkDir
	cmd.Env = allowlistedStatuslineEnv()
	cmd.Stdin = bytes.NewReader(payload)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		}
		return nil
	}
	cmd.WaitDelay = statuslineKillGrace

	var stdout limitedBuffer
	stdout.limit = statuslineMaxBytes
	cmd.Stdout = &stdout
	cmd.Stderr = nil // drop stderr so noisy commands cannot pollute the chrome

	runErr := cmd.Run()
	if cctx.Err() != nil && cmd.Process != nil {
		// Ensure any grandchild ignoring SIGTERM is force-killed with the whole
		// process group (preserving PERF-3 1-process idle budget).
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	if cctx.Err() == context.DeadlineExceeded {
		return "", fmt.Errorf("statusline command timed out after %s", timeout)
	}
	if runErr != nil {
		return "", fmt.Errorf("statusline command failed: %w", runErr)
	}

	out := stdout.String()
	red := cfg.Redactor
	if red == nil {
		red = redact.New()
	}
	out = red.Redact(out)
	return sanitizeStatuslineOutput(out), nil
}

// statuslineSandboxArgv wraps argv in a strictly read-only, network-denied OS
// sandbox profile (Seatbelt on macOS, bubblewrap on Linux).
func statuslineSandboxArgv(goos, workDir, home string, argv []string) ([]string, error) {
	switch goos {
	case "darwin":
		if _, err := exec.LookPath("sandbox-exec"); err != nil {
			return nil, errs.New(errs.ReasonSandboxUnavailable,
				"statusline command refused: sandbox-exec not available", nil).Wrap(err)
		}
		prof := readOnlySeatbeltProfile(home)
		return append([]string{"sandbox-exec", "-p", prof}, argv...), nil
	case "linux":
		if _, err := exec.LookPath("bwrap"); err != nil {
			return nil, errs.New(errs.ReasonSandboxUnavailable,
				"statusline command refused: bwrap not available", nil).Wrap(err)
		}
		args := []string{
			"bwrap",
			"--ro-bind", "/usr", "/usr",
			"--ro-bind", "/bin", "/bin",
			"--ro-bind", "/lib", "/lib",
			"--ro-bind-try", "/lib64", "/lib64",
			"--ro-bind-try", "/etc", "/etc",
			"--proc", "/proc",
			"--dev", "/dev",
			"--ro-bind", workDir, workDir,
			"--chdir", workDir,
			"--die-with-parent",
			"--new-session",
			"--unshare-pid",
			"--unshare-ipc",
			"--unshare-uts",
			"--unshare-user-try",
			"--unshare-net",
			"--cap-drop", "ALL",
		}
		return append(args, argv...), nil
	default:
		return nil, errs.New(errs.ReasonSandboxUnavailable,
			"statusline command refused: no read-only OS sandbox for "+goos, nil)
	}
}

// readOnlySeatbeltProfile builds a macOS Seatbelt profile that denies all
// writes (except /dev/null), denies all network access, and denies all SBX-3
// credential paths.
func readOnlySeatbeltProfile(home string) string {
	var b strings.Builder
	b.WriteString("(version 1)\n(deny default)\n")
	b.WriteString("(allow process-exec)\n(allow process-fork)\n(allow sysctl-read)\n")
	b.WriteString("(allow file-read*)\n")
	for _, p := range sandbox.ReadDenyPaths(home) {
		b.WriteString(fmt.Sprintf("(deny file-read* (subpath %q))\n", p))
	}
	b.WriteString("(allow file-write* (literal \"/dev/null\"))\n")
	b.WriteString("(deny network*)\n")
	return b.String()
}

func allowlistedStatuslineEnv() []string {
	allow := make(map[string]bool, len(shell.DefaultEnvAllow))
	for _, k := range shell.DefaultEnvAllow {
		allow[k] = true
	}
	var out []string
	for _, kv := range os.Environ() {
		if i := strings.IndexByte(kv, '='); i > 0 && allow[kv[:i]] {
			out = append(out, kv)
		}
	}
	return out
}

// sanitizeStatuslineOutput strips ANSI CSI/OSC sequences and all remaining
// control characters, collapses to the first non-empty line, and caps length.
func sanitizeStatuslineOutput(raw string) string {
	// Strip complete CSI/OSC escape sequences before dropping stray controls so
	// parameter bytes like "31m" or "0;pwned" do not leak into visible text.
	stripped := stripTerminalSequences(raw)
	for _, line := range strings.Split(stripped, "\n") {
		if s := strings.TrimSpace(cleanLine(line)); s != "" {
			return truncate(s, statuslineMaxChars)
		}
	}
	return ""
}

// stripTerminalSequences removes ANSI CSI (\x1b[...), OSC (\x1b]...BEL/ST), and
// 2-byte ESC sequences without leaving trailing escape parameter text behind.
func stripTerminalSequences(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] != 0x1b {
			b.WriteByte(s[i])
			continue
		}
		if i+1 >= len(s) {
			break
		}
		switch s[i+1] {
		case '[': // CSI: ESC [ params finalByte(0x40..0x7E)
			j := i + 2
			for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
				j++
			}
			i = j
		case ']': // OSC: ESC ] payload (BEL or ESC \)
			j := i + 2
			for j < len(s) {
				if s[j] == 0x07 {
					break
				}
				if s[j] == 0x1b && j+1 < len(s) && s[j+1] == '\\' {
					j++
					break
				}
				j++
			}
			i = j
		default:
			i++ // skip 2-byte ESC sequence
		}
	}
	return b.String()
}

type limitedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	origLen := len(p)
	if l.limit > 0 {
		rem := l.limit - l.buf.Len()
		if rem <= 0 {
			return origLen, nil
		}
		if len(p) > rem {
			p = p[:rem]
		}
	}
	_, _ = l.buf.Write(p)
	return origLen, nil
}

func (l *limitedBuffer) String() string { return l.buf.String() }
