package tui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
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
// sandbox profile (Seatbelt on macOS, bubblewrap on Linux) enforcing SBX-3
// credential read-denies across symlinked HOME variants and HOME-containing
// workDirs.
func statuslineSandboxArgv(goos, workDir, home string, argv []string) ([]string, error) {
	switch goos {
	case "darwin":
		if _, err := exec.LookPath("sandbox-exec"); err != nil {
			return nil, errs.New(errs.ReasonSandboxUnavailable,
				"statusline command refused: sandbox-exec not available", nil).Wrap(err)
		}
		prof := readOnlySeatbeltProfile(home)
		return append([]string{"sandbox-exec", "-p", prof, "--"}, argv...), nil
	case "linux":
		if _, err := exec.LookPath("bwrap"); err != nil {
			return nil, errs.New(errs.ReasonSandboxUnavailable,
				"statusline command refused: bwrap not available", nil).Wrap(err)
		}
		return statuslineLinuxBwrapArgs(workDir, home, argv)
	default:
		return nil, errs.New(errs.ReasonSandboxUnavailable,
			"statusline command refused: no read-only OS sandbox for "+goos, nil)
	}
}

// statuslineCredentialDenyPaths expands home into both raw and symlink-resolved
// variants (matching mediaHomeVariants) and collects all deduplicated SBX-3
// credential paths plus any resolved symlink targets of those paths.
func statuslineCredentialDenyPaths(home string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		p = filepath.Clean(p)
		if p == "" || p == "." || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	homes := mediaHomeVariants(home)
	if len(homes) == 0 {
		for _, p := range sandbox.ReadDenyPaths("") {
			add(p)
		}
		return out
	}
	for _, h := range homes {
		for _, p := range sandbox.ReadDenyPaths(h) {
			add(p)
			if resolved, err := filepath.EvalSymlinks(p); err == nil {
				add(resolved)
			}
		}
	}
	return out
}

func statuslineCanonicalPath(p string) string {
	p = filepath.Clean(p)
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(resolved)
	}
	if canon := resolveDeepestAncestor(p); canon != "" {
		return filepath.Clean(canon)
	}
	return p
}

func statuslinePathWithin(target, root string) bool {
	t := filepath.Clean(target)
	r := filepath.Clean(root)
	sep := string(os.PathSeparator)
	if r == sep {
		return strings.HasPrefix(t, sep)
	}
	return t == r || strings.HasPrefix(t, r+sep)
}

// statuslineLinuxBwrapArgs builds read-only, network-denied bubblewrap args
// with an isolated /tmp and SBX-3 credential masking whenever workDir is $HOME
// or an ancestor of $HOME. Fails closed if workDir targets a protected
// credential path or if masking a present credential path cannot be verified.
func statuslineLinuxBwrapArgs(workDir, home string, argv []string) ([]string, error) {
	canonWork := statuslineCanonicalPath(workDir)
	absWork := filepath.Clean(workDir)
	if abs, err := filepath.Abs(absWork); err == nil {
		absWork = abs
	}
	denyPaths := statuslineCredentialDenyPaths(home)
	if strings.TrimSpace(home) == "" && (canonWork == string(os.PathSeparator) ||
		statuslinePathWithin(canonWork, "/home") || statuslinePathWithin(canonWork, "/root") ||
		statuslinePathWithin(canonWork, "/Users")) {
		return nil, errs.New(errs.ReasonSandboxUnavailable,
			"statusline command refused: cannot resolve HOME to mask credential paths under workspace (SBX-3)", nil)
	}
	for _, cred := range denyPaths {
		if statuslinePathWithin(canonWork, cred) || statuslinePathWithin(absWork, cred) {
			return nil, errs.New(errs.ReasonSandboxUnavailable,
				"statusline command refused: workspace targets a protected credential path (SBX-3)", nil)
		}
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
		"--tmpfs", "/tmp",
		"--ro-bind", canonWork, canonWork,
	}

	// SBX-3: overmount any existing credential path inside the bound workDir
	// with an empty tmpfs (dirs) or /dev/null (files), failing closed if an
	// entry cannot be inspected or masked.
	masked := map[string]bool{}
	maskOne := func(target string) error {
		target = filepath.Clean(target)
		if !statuslinePathWithin(target, canonWork) || masked[target] {
			return nil
		}
		fi, err := os.Lstat(target)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return errs.New(errs.ReasonSandboxUnavailable,
				"statusline command refused: cannot inspect credential path for masking (SBX-3)",
				map[string]string{"path": target}).Wrap(err)
		}
		masked[target] = true
		if fi.IsDir() {
			args = append(args, "--tmpfs", target)
			return nil
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			sfi, serr := os.Stat(target)
			if serr != nil {
				if errors.Is(serr, os.ErrNotExist) {
					// Broken symlink inside a read-only mount cannot be read.
					return nil
				}
				return errs.New(errs.ReasonSandboxUnavailable,
					"statusline command refused: cannot inspect credential symlink for masking (SBX-3)",
					map[string]string{"path": target}).Wrap(serr)
			}
			if sfi.IsDir() {
				args = append(args, "--tmpfs", target)
			} else {
				args = append(args, "--ro-bind", "/dev/null", target)
			}
			return nil
		}
		args = append(args, "--ro-bind", "/dev/null", target)
		return nil
	}

	for _, cred := range denyPaths {
		if err := maskOne(cred); err != nil {
			return nil, err
		}
		if canonCred := statuslineCanonicalPath(cred); canonCred != cred {
			if err := maskOne(canonCred); err != nil {
				return nil, err
			}
		}
	}

	args = append(args,
		"--chdir", canonWork,
		"--die-with-parent",
		"--new-session",
		"--unshare-pid",
		"--unshare-ipc",
		"--unshare-uts",
		"--unshare-user-try",
		"--unshare-net",
		"--cap-drop", "ALL",
		"--",
	)
	return append(args, argv...), nil
}

// readOnlySeatbeltProfile builds a macOS Seatbelt profile that denies all
// writes (except /dev/null), denies all network access, and denies all SBX-3
// credential paths across both raw and symlink-resolved HOME variants.
func readOnlySeatbeltProfile(home string) string {
	var b strings.Builder
	b.WriteString("(version 1)\n(deny default)\n")
	b.WriteString("(allow process-exec)\n(allow process-fork)\n(allow sysctl-read)\n")
	b.WriteString("(allow file-read*)\n")
	for _, p := range statuslineCredentialDenyPaths(home) {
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

// sanitizeStatuslineOutput strips every terminal escape sequence and control
// character, collapses to the first non-empty line, and caps length.
func sanitizeStatuslineOutput(raw string) string {
	// The shared scanner removes complete sequences (not just ESC) so
	// parameter bytes like "31m" or "0;pwned" do not leak into visible text.
	for _, line := range strings.Split(clean(raw), "\n") {
		if s := sanitizeInline(line); s != "" {
			return truncate(s, statuslineMaxChars)
		}
	}
	return ""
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
