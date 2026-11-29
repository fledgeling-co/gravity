package tui

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/sandbox"
	"github.com/fledgeling-co/gravity/internal/shell"
	"github.com/fledgeling-co/gravity/internal/theme"
	"github.com/fledgeling-co/gravity/internal/untrusted"
)

// Composer v2 (TUI-20, TUI-21, TUI-22, TUI-23, TUI-24):
//   - Direct `!command` and `!!command` sandboxed shell escape (zero model tokens).
//   - Persisted, secret-redacted prompt history (`0600`, atomic write, 1,000 cap).
//   - `Ctrl+R` incremental reverse search over prompt history.
//   - `Ctrl+G` `$VISUAL`/`$EDITOR` temp-file round-trip with guaranteed `0600` cleanup.
//   - Unified `Composer` component combining cursor-aware `/` and `@` completion,
//     scrollable mouse/keyboard popup, history, reverse search, and toast stack.

// --- TUI-22: !command / !!command direct shell escape -----------------------

// DefaultShellEscapeTimeout bounds direct `!command` execution.
const DefaultShellEscapeTimeout = 30 * time.Second

// ShellEscape is a parsed `!command` or `!!command` input.
type ShellEscape struct {
	Raw           string // original trimmed input
	Command       string // shell command to execute
	InjectContext bool   // true for `!!command` (inject redacted output into next turn)
}

// ParseShellEscape parses `!command` and `!!command` prefixes (TUI-22).
// Bare "!" or "!!" with no command returns false.
func ParseShellEscape(input string) (ShellEscape, bool) {
	trimmed := strings.TrimSpace(input)
	if !strings.HasPrefix(trimmed, "!") {
		return ShellEscape{}, false
	}
	inject := false
	rest := trimmed[1:]
	if strings.HasPrefix(rest, "!") {
		inject = true
		rest = rest[1:]
	}
	cmd := strings.TrimSpace(rest)
	if cmd == "" {
		return ShellEscape{}, false
	}
	return ShellEscape{
		Raw:           trimmed,
		Command:       cmd,
		InjectContext: inject,
	}, true
}

// ShellEscapeConfig configures sandboxed execution for `!command` / `!!command`.
type ShellEscapeConfig struct {
	WorkspaceRoot  string
	Home           string
	Sandbox        sandbox.Outcome
	SandboxRefusal *errs.Error
	Network        sandbox.NetworkPolicy
	Timeout        time.Duration
	MaxOutputLines int
	Runner         *shell.Runner
	Redactor       *redact.Redactor
}

// ShellEscapeResult holds the redacted receipt and optional next-turn context
// note produced by RunShellEscape (zero model tokens spent).
type ShellEscapeResult struct {
	Command     string
	ExitCode    int
	TimedOut    bool
	Duration    time.Duration
	Output      string
	Receipt     string
	ContextNote string // non-empty only when esc.InjectContext is true
	TokensUsed  int    // always 0 (no model call)
}

// RunShellEscape runs a `!command` or `!!command` through Gravity's internal/shell
// runner inside the active OS sandbox (TUI-22, SBX-5, SBX-6, SEC-2).
//
// It fails closed with SANDBOX_UNAVAILABLE when no sandbox boundary is allowed
// or when sandbox wrapping fails. Output and command text are redacted via
// internal/redact; zero model tokens are spent.
func RunShellEscape(ctx context.Context, esc ShellEscape, cfg ShellEscapeConfig) (ShellEscapeResult, error) {
	if strings.TrimSpace(esc.Command) == "" {
		return ShellEscapeResult{}, fmt.Errorf("shell escape requires a command")
	}

	// Fail closed whenever no sandbox boundary is permitted (SBX-5 / SBX-6).
	if cfg.SandboxRefusal != nil {
		return ShellEscapeResult{}, cfg.SandboxRefusal
	}
	if !cfg.Sandbox.CommandsAllowed || cfg.Sandbox.State == "" {
		return ShellEscapeResult{}, errs.New(
			errs.ReasonSandboxUnavailable,
			"no sandbox is available, so the shell escape command did not run",
			map[string]string{"fix": "install bubblewrap (Linux) or allow Seatbelt (macOS), or pass --no-sandbox explicitly"},
		)
	}

	wsRoot := cfg.WorkspaceRoot
	if wsRoot == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return ShellEscapeResult{}, fmt.Errorf("resolve workspace root: %w", err)
		}
		wsRoot = cwd
	}
	if abs, err := filepath.Abs(wsRoot); err == nil {
		wsRoot = abs
	}
	if real, err := filepath.EvalSymlinks(wsRoot); err == nil {
		wsRoot = real
	}

	home := cfg.Home
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	if home != "" {
		if abs, err := filepath.Abs(home); err == nil {
			home = abs
		}
		if real, err := filepath.EvalSymlinks(home); err == nil {
			home = real
		}
	}

	runner := cfg.Runner
	if runner == nil {
		runner = shell.New()
	}
	redactor := cfg.Redactor
	if redactor == nil {
		redactor = redact.New()
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultShellEscapeTimeout
	}
	maxLines := cfg.MaxOutputLines
	if maxLines <= 0 {
		maxLines = shell.DefaultMaxOutputLines
	}

	opts := shell.Options{
		Dir:     wsRoot,
		Timeout: timeout,
	}

	var wrapErr error
	if cfg.Sandbox.State == sandbox.StateBwrap || cfg.Sandbox.State == sandbox.StatePartial {
		state, root, h, netPol := cfg.Sandbox.State, wsRoot, home, cfg.Network
		opts.Env = append(opts.Env, netPol.ProxyEnv()...)
		cacheBase := filepath.Join(os.TempDir(), "gravity-sandbox-cache")
		if goruntime.GOOS == "linux" {
			cacheBase = "/tmp/gravity-sandbox-cache"
		}
		opts.Env = append(opts.Env,
			"GOCACHE="+filepath.Join(cacheBase, "go-build"),
			"XDG_CACHE_HOME="+cacheBase,
		)
		// Validate wrapping eagerly so StatePartial / missing sandbox returns a
		// typed SANDBOX_UNAVAILABLE error without spawning a process.
		if _, inProc, err := sandbox.WrapCommand(state, root, h, netPol, []string{"sh", "-c", esc.Command}); err != nil {
			return ShellEscapeResult{}, errs.New(
				errs.ReasonSandboxUnavailable,
				"could not build sandbox wrapper for shell escape: "+err.Error(),
				map[string]string{"state": string(state)},
			)
		} else if inProc {
			return ShellEscapeResult{}, errs.New(
				errs.ReasonSandboxUnavailable,
				"in-process Landlock sandbox (partial) is not implemented on this build; refusing to run unwrapped",
				map[string]string{"state": string(state)},
			)
		}
		opts.Wrap = func(argv []string) ([]string, error) {
			wrapped, inProc, err := sandbox.WrapCommand(state, root, h, netPol, argv)
			if err != nil {
				wrapErr = errs.New(errs.ReasonSandboxUnavailable, err.Error(), nil)
				return nil, err
			}
			if inProc {
				wrapErr = errs.New(errs.ReasonSandboxUnavailable, "partial sandbox is unavailable on this build", nil)
				return nil, wrapErr
			}
			return wrapped, nil
		}
	} else if cfg.Sandbox.State != sandbox.StateHostDeclared && cfg.Sandbox.State != sandbox.StateNone {
		return ShellEscapeResult{}, errs.New(
			errs.ReasonSandboxUnavailable,
			fmt.Sprintf("unsupported sandbox state %q; refusing to run command", cfg.Sandbox.State),
			nil,
		)
	}

	res := runner.Run(ctx, esc.Command, opts)
	if wrapErr != nil {
		return ShellEscapeResult{}, wrapErr
	}

	redactedCmd := redactor.Redact(esc.Command)
	shaped := shell.ShapeOutput(res.Output, maxLines)
	redactedOut := redactor.Redact(shaped)

	status := fmt.Sprintf("exit %d", res.ExitCode)
	if res.TimedOut {
		status = "timed out"
	}

	// Sanitize receipt for safe terminal display (SEC-3).
	safeCmd := SanitizeToastText(redactedCmd)
	safeOut := clean(redactedOut)

	var receipt strings.Builder
	prefix := "!"
	if esc.InjectContext {
		prefix = "!!"
	}
	fmt.Fprintf(&receipt, "%s%s (%s, %s)", prefix, safeCmd, status, res.Duration.Round(time.Millisecond))
	if strings.TrimSpace(safeOut) != "" {
		receipt.WriteByte('\n')
		receipt.WriteString(strings.TrimRight(safeOut, "\n"))
	}

	contextNote := ""
	if esc.InjectContext {
		rawNote := fmt.Sprintf("User ran local sandboxed command: %s\nStatus: %s\nOutput:\n%s",
			redactedCmd, status, strings.TrimRight(redactedOut, "\n"))
		wrapped, err := untrusted.Wrap("untrusted_context", rawNote)
		if err != nil {
			return ShellEscapeResult{}, fmt.Errorf("frame shell escape context: %w", err)
		}
		contextNote = wrapped
	}

	return ShellEscapeResult{
		Command:     redactedCmd,
		ExitCode:    res.ExitCode,
		TimedOut:    res.TimedOut,
		Duration:    res.Duration,
		Output:      redactedOut,
		Receipt:     receipt.String(),
		ContextNote: contextNote,
		TokensUsed:  0,
	}, nil
}

// --- TUI-23: Persisted redacted prompt history ------------------------------

// MaxPromptHistoryEntries caps persisted prompt history size (TUI-23).
const MaxPromptHistoryEntries = 1000

// DefaultHistoryPath returns $XDG_STATE_HOME/gravity/prompt_history.jsonl
// (falling back to ~/.local/state/gravity/prompt_history.jsonl, CLI-8, TUI-23).
func DefaultHistoryPath() string {
	if x := os.Getenv("XDG_STATE_HOME"); x != "" {
		return filepath.Join(x, "gravity", "prompt_history.jsonl")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "gravity", "prompt_history.jsonl")
}

// HistoryEntry is one persisted JSONL record in prompt_history.jsonl.
type HistoryEntry struct {
	Prompt    string    `json:"prompt"`
	Timestamp time.Time `json:"ts"`
	WorkDir   string    `json:"cwd,omitempty"`
}

// HistoryMatch is a reverse-search result pointing to an entry in PromptHistory.
type HistoryMatch struct {
	Entry HistoryEntry
	Index int
}

// PromptHistory stores redacted user prompts on disk (`0600`, atomic rename,
// capped at 1,000 entries) and drives ↑/↓ recall and Ctrl+R reverse search.
type PromptHistory struct {
	path     string
	max      int
	redactor *redact.Redactor
	now      func() time.Time

	entries []HistoryEntry
	cursor  int
	draft   string
}

// NewPromptHistory builds an in-memory history backed by path (may be empty for
// non-persisted tests).
func NewPromptHistory(path string, redactor *redact.Redactor) *PromptHistory {
	if redactor == nil {
		redactor = redact.New()
	}
	return &PromptHistory{
		path:     path,
		max:      MaxPromptHistoryEntries,
		redactor: redactor,
		now:      time.Now,
	}
}

// LoadPromptHistory reads an existing prompt_history.jsonl from path. A missing
// file yields an empty history with nil error; a torn final line is tolerated.
func LoadPromptHistory(path string, redactor *redact.Redactor) (*PromptHistory, error) {
	h := NewPromptHistory(path, redactor)
	if path == "" {
		return h, nil
	}
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return h, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 2<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var e HistoryEntry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			// Skip corrupt/torn JSONL record rather than losing valid history.
			continue
		}
		if strings.TrimSpace(e.Prompt) == "" {
			continue
		}
		h.entries = append(h.entries, e)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(h.entries) > h.max {
		h.entries = h.entries[len(h.entries)-h.max:]
	}
	h.cursor = len(h.entries)
	return h, nil
}

// Path returns the configured JSONL file path.
func (h *PromptHistory) Path() string {
	if h == nil {
		return ""
	}
	return h.path
}

// Len returns the number of stored entries.
func (h *PromptHistory) Len() int {
	if h == nil {
		return 0
	}
	return len(h.entries)
}

// Entries returns a copy of stored entries, oldest first.
func (h *PromptHistory) Entries() []HistoryEntry {
	if h == nil || len(h.entries) == 0 {
		return nil
	}
	out := make([]HistoryEntry, len(h.entries))
	copy(out, h.entries)
	return out
}

// Add redacts prompt via internal/redact, appends it (skipping blank inputs and
// consecutive duplicates), enforces the 1,000-entry cap, and atomically writes
// prompt_history.jsonl with 0600 permissions (TUI-23, SEC-2).
func (h *PromptHistory) Add(prompt, cwd string) error {
	if h == nil {
		return nil
	}
	trimmed := strings.TrimSpace(prompt)
	if trimmed == "" {
		return nil
	}
	red := h.redactor
	if red == nil {
		red = redact.New()
	}
	cleanPrompt := red.Redact(prompt)
	cleanCWD := red.Redact(cwd)

	nowFn := h.now
	if nowFn == nil {
		nowFn = time.Now
	}

	if n := len(h.entries); n == 0 || h.entries[n-1].Prompt != cleanPrompt {
		h.entries = append(h.entries, HistoryEntry{
			Prompt:    cleanPrompt,
			Timestamp: nowFn().UTC(),
			WorkDir:   cleanCWD,
		})
	} else {
		h.entries[n-1].Timestamp = nowFn().UTC()
	}

	limit := h.max
	if limit <= 0 {
		limit = MaxPromptHistoryEntries
	}
	if len(h.entries) > limit {
		h.entries = append([]HistoryEntry(nil), h.entries[len(h.entries)-limit:]...)
	}
	h.cursor = len(h.entries)
	h.draft = ""

	if h.path == "" {
		return nil
	}
	return h.saveAtomic()
}

func (h *PromptHistory) saveAtomic() error {
	dir := filepath.Dir(h.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	_ = os.Chmod(dir, 0o700)

	tmp, err := os.CreateTemp(dir, ".prompt_history.*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}

	bw := bufio.NewWriter(tmp)
	enc := json.NewEncoder(bw)
	enc.SetEscapeHTML(false)
	for _, e := range h.entries {
		if err := enc.Encode(e); err != nil {
			_ = tmp.Close()
			return err
		}
	}
	if err := bw.Flush(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, h.path); err != nil {
		return err
	}
	cleanup = false
	return os.Chmod(h.path, 0o600)
}

// Prev steps one entry older, saving currentDraft when stepping away from the
// newest slot.
func (h *PromptHistory) Prev(currentDraft string) (string, bool) {
	if h == nil || len(h.entries) == 0 {
		return "", false
	}
	if h.cursor == len(h.entries) {
		h.draft = currentDraft
	}
	if h.cursor <= 0 {
		return "", false
	}
	h.cursor--
	return h.entries[h.cursor].Prompt, true
}

// Next steps one entry newer, restoring the saved draft past the newest entry.
func (h *PromptHistory) Next() (string, bool) {
	if h == nil || len(h.entries) == 0 || h.cursor >= len(h.entries) {
		return "", false
	}
	h.cursor++
	if h.cursor == len(h.entries) {
		return h.draft, true
	}
	return h.entries[h.cursor].Prompt, true
}

// ResetCursor resets recall navigation back to the live draft position.
func (h *PromptHistory) ResetCursor() {
	if h == nil {
		return
	}
	h.cursor = len(h.entries)
	h.draft = ""
}

// SearchReverse returns matching history entries in most-recent-first order,
// deduplicated by prompt text. Multi-word queries require every word to appear
// case-insensitively.
func (h *PromptHistory) SearchReverse(query string) []HistoryMatch {
	if h == nil || len(h.entries) == 0 {
		return nil
	}
	words := strings.Fields(strings.ToLower(query))
	seen := map[string]bool{}
	var out []HistoryMatch

	for i := len(h.entries) - 1; i >= 0; i-- {
		e := h.entries[i]
		if seen[e.Prompt] {
			continue
		}
		if len(words) > 0 {
			low := strings.ToLower(e.Prompt)
			ok := true
			for _, w := range words {
				if !strings.Contains(low, w) {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
		}
		seen[e.Prompt] = true
		out = append(out, HistoryMatch{Entry: e, Index: i})
	}
	return out
}

// --- TUI-23: Ctrl+R incremental reverse search component --------------------

// ReverseSearchAction reports the result of handling a key in ReverseSearch.
type ReverseSearchAction int

const (
	ReverseSearchNone ReverseSearchAction = iota
	ReverseSearchUpdated
	ReverseSearchAccept
	ReverseSearchCancel
)

const reverseSearchWindow = 5

// ReverseSearch implements interactive `Ctrl+R` incremental reverse search over
// PromptHistory (TUI-23).
type ReverseSearch struct {
	open         bool
	history      *PromptHistory
	initialDraft string
	query        string
	matches      []HistoryMatch
	idx          int
}

// NewReverseSearch creates a closed ReverseSearch component.
func NewReverseSearch() *ReverseSearch {
	return &ReverseSearch{}
}

// Open activates reverse search against history, remembering initialDraft to
// restore if the user cancels with Esc.
func (r *ReverseSearch) Open(history *PromptHistory, initialDraft string) {
	if r == nil {
		return
	}
	r.open = true
	r.history = history
	r.initialDraft = initialDraft
	r.query = ""
	r.idx = 0
	r.refresh()
}

// Close deactivates reverse search.
func (r *ReverseSearch) Close() {
	if r == nil {
		return
	}
	r.open = false
	r.query = ""
	r.matches = nil
	r.idx = 0
}

// Active reports whether reverse search mode is currently open.
func (r *ReverseSearch) Active() bool { return r != nil && r.open }

// Query returns the current search string.
func (r *ReverseSearch) Query() string {
	if r == nil {
		return ""
	}
	return r.query
}

// Matches returns the current most-recent-first matches.
func (r *ReverseSearch) Matches() []HistoryMatch {
	if r == nil || len(r.matches) == 0 {
		return nil
	}
	out := make([]HistoryMatch, len(r.matches))
	copy(out, r.matches)
	return out
}

// Index returns the highlighted match index.
func (r *ReverseSearch) Index() int {
	if r == nil {
		return 0
	}
	return r.idx
}

// Selected returns the currently highlighted HistoryMatch.
func (r *ReverseSearch) Selected() (HistoryMatch, bool) {
	if r == nil || !r.open || len(r.matches) == 0 || r.idx < 0 || r.idx >= len(r.matches) {
		return HistoryMatch{}, false
	}
	return r.matches[r.idx], true
}

func (r *ReverseSearch) refresh() {
	if r.history == nil {
		r.matches = nil
		r.idx = 0
		return
	}
	r.matches = r.history.SearchReverse(r.query)
	if r.idx >= len(r.matches) {
		r.idx = 0
	}
}

// HandleKey drives interactive Ctrl+R reverse search. Pressing Ctrl+R or ↑
// steps to older matches; Ctrl+S or ↓ steps to newer matches; Enter/Tab accepts
// the highlighted prompt; Esc/Ctrl+C cancels and returns initialDraft.
func (r *ReverseSearch) HandleKey(msg tea.KeyMsg) (ReverseSearchAction, string) {
	if !r.Active() {
		return ReverseSearchNone, ""
	}
	switch msg.Type {
	case tea.KeyEsc, tea.KeyCtrlC, tea.KeyCtrlG:
		draft := r.initialDraft
		r.Close()
		return ReverseSearchCancel, draft
	case tea.KeyEnter, tea.KeyTab:
		if m, ok := r.Selected(); ok {
			r.Close()
			return ReverseSearchAccept, m.Entry.Prompt
		}
		draft := r.initialDraft
		r.Close()
		return ReverseSearchCancel, draft
	case tea.KeyCtrlR, tea.KeyUp:
		if n := len(r.matches); n > 0 {
			r.idx = (r.idx + 1) % n
		}
		return ReverseSearchUpdated, ""
	case tea.KeyCtrlS, tea.KeyDown:
		if n := len(r.matches); n > 0 {
			r.idx = (r.idx - 1 + n) % n
		}
		return ReverseSearchUpdated, ""
	case tea.KeyBackspace, tea.KeyDelete:
		if runes := []rune(r.query); len(runes) > 0 {
			r.query = string(runes[:len(runes)-1])
			r.idx = 0
			r.refresh()
		}
		return ReverseSearchUpdated, ""
	case tea.KeyCtrlU:
		r.query = ""
		r.idx = 0
		r.refresh()
		return ReverseSearchUpdated, ""
	case tea.KeySpace:
		r.query += " "
		r.idx = 0
		r.refresh()
		return ReverseSearchUpdated, ""
	case tea.KeyRunes:
		if len(msg.Runes) > 0 {
			r.query += string(msg.Runes)
			r.idx = 0
			r.refresh()
		}
		return ReverseSearchUpdated, ""
	}
	return ReverseSearchNone, ""
}

// View renders the Ctrl+R reverse search panel using Unicode chrome.
func (r *ReverseSearch) View(width int, caps theme.Caps, mode theme.Mode) string {
	return r.ViewWithASCII(width, caps, mode, false)
}

// ViewWithASCII renders the Ctrl+R panel with WCAG-AA light/dark palettes and
// NO_COLOR support.
func (r *ReverseSearch) ViewWithASCII(width int, caps theme.Caps, mode theme.Mode, ascii bool) string {
	if !r.Active() {
		return ""
	}
	if width < 24 {
		width = 80
	}
	resolved := theme.ResolveMode(mode)
	st := theme.NewStylesForMode(caps, resolved)

	right := "type to search"
	if r.query != "" {
		right = "query: " + SanitizeToastText(r.query)
	}

	if len(r.matches) == 0 {
		rows := []string{st.Dim.Render("no matching prompts — backspace to widen search")}
		return renderBox(width, "reverse search", right, "esc cancel", rows, st, ascii)
	}

	start := 0
	if r.idx >= reverseSearchWindow {
		start = r.idx - reverseSearchWindow + 1
	}
	end := start + reverseSearchWindow
	if end > len(r.matches) {
		end = len(r.matches)
	}

	cursorGlyph := "❯ "
	if ascii {
		cursorGlyph = "> "
	}

	rows := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		preview := SanitizeToastText(r.matches[i].Entry.Prompt)
		if i == r.idx {
			rows = append(rows, st.Accent.Render(cursorGlyph)+st.Strong.Render(preview))
		} else {
			rows = append(rows, "  "+st.Text.Render(preview))
		}
	}

	bottom := "ctrl+r/↑↓ next · enter accept · esc cancel"
	if width < narrowWidth {
		bottom = "ctrl+r next · enter accept · esc cancel"
	}
	if len(r.matches) > reverseSearchWindow {
		bottom = fmt.Sprintf("%d/%d · %s", r.idx+1, len(r.matches), bottom)
	}
	return renderBox(width, "reverse search", right, bottom, rows, st, ascii)
}

// --- TUI-23: Ctrl+G $VISUAL / $EDITOR temp-file round-trip ------------------

// EditorFinishedMsg is returned to Bubble Tea after the external editor closes.
type EditorFinishedMsg struct {
	Content string
	Changed bool
	Err     error
}

// EditorSession holds a prepared 0600 temporary draft file and its *exec.Cmd.
type EditorSession struct {
	TempPath string
	Cmd      *exec.Cmd
}

// ResolveEditor parses $VISUAL (preferred) or $EDITOR into an argv slice
// without spawning a shell. Returns an explicit error when neither is set.
func ResolveEditor() ([]string, error) {
	raw := strings.TrimSpace(os.Getenv("VISUAL"))
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv("EDITOR"))
	}
	if raw == "" {
		return nil, errors.New("no editor configured — set VISUAL or EDITOR to edit drafts externally")
	}
	argv, err := splitEditorArgs(raw)
	if err != nil || len(argv) == 0 {
		if err != nil {
			return nil, fmt.Errorf("invalid VISUAL/EDITOR command: %w", err)
		}
		return nil, errors.New("no editor configured — set VISUAL or EDITOR to edit drafts externally")
	}
	return argv, nil
}

// splitEditorArgs splits an editor command line supporting single/double quotes
// and backslash escapes without invoking sh -c.
func splitEditorArgs(s string) ([]string, error) {
	var args []string
	var cur strings.Builder
	inSingle := false
	inDouble := false
	escaped := false
	hasToken := false

	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			cur.WriteByte(c)
			escaped = false
			hasToken = true
			continue
		}
		if c == '\\' && !inSingle {
			escaped = true
			continue
		}
		if c == '\'' && !inDouble {
			inSingle = !inSingle
			hasToken = true
			continue
		}
		if c == '"' && !inSingle {
			inDouble = !inDouble
			hasToken = true
			continue
		}
		if !inSingle && !inDouble && (c == ' ' || c == '\t') {
			if hasToken {
				args = append(args, cur.String())
				cur.Reset()
				hasToken = false
			}
			continue
		}
		cur.WriteByte(c)
		hasToken = true
	}
	if escaped || inSingle || inDouble {
		return nil, errors.New("unterminated quote or escape")
	}
	if hasToken {
		args = append(args, cur.String())
	}
	return args, nil
}

// PrepareEditor creates a 0600 temporary draft file seeded with initialDraft
// and constructs the external editor *exec.Cmd (TUI-23). The caller must invoke
// ReadAndCleanup (or remove TempPath) when the editor exits.
func PrepareEditor(initialDraft string) (*EditorSession, error) {
	argv, err := ResolveEditor()
	if err != nil {
		return nil, err
	}
	f, err := os.CreateTemp("", "gravity-draft-*.md")
	if err != nil {
		return nil, fmt.Errorf("create editor draft file: %w", err)
	}
	tempPath := f.Name()
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		_ = os.Remove(tempPath)
		return nil, fmt.Errorf("secure editor draft permissions: %w", err)
	}
	if _, err := f.WriteString(initialDraft); err != nil {
		_ = f.Close()
		_ = os.Remove(tempPath)
		return nil, fmt.Errorf("write editor draft file: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tempPath)
		return nil, fmt.Errorf("close editor draft file: %w", err)
	}

	cmdArgs := append(append([]string(nil), argv[1:]...), tempPath)
	cmd := exec.Command(argv[0], cmdArgs...)
	return &EditorSession{
		TempPath: tempPath,
		Cmd:      cmd,
	}, nil
}

// ReadAndCleanup reads the edited draft and unconditionally removes the 0600
// temp file.
func (s *EditorSession) ReadAndCleanup(initialDraft string) (string, bool, error) {
	if s == nil || s.TempPath == "" {
		return initialDraft, false, errors.New("editor session has no temp file")
	}
	defer func() {
		_ = os.Remove(s.TempPath)
	}()
	data, err := os.ReadFile(s.TempPath)
	if err != nil {
		return initialDraft, false, fmt.Errorf("read edited draft: %w", err)
	}
	content := strings.TrimRight(string(data), "\r\n")
	origTrimmed := strings.TrimRight(initialDraft, "\r\n")
	if content == origTrimmed {
		return initialDraft, false, nil
	}
	return content, true, nil
}

// OpenInEditorCmd builds a Bubble Tea tea.ExecProcess command for Ctrl+G that
// suspends the TUI, launches $VISUAL/$EDITOR on a 0600 temp file, reads the
// edited prompt, removes the temp file, and delivers EditorFinishedMsg (TUI-23).
func OpenInEditorCmd(initialDraft string) (tea.Cmd, error) {
	sess, err := PrepareEditor(initialDraft)
	if err != nil {
		return nil, err
	}
	return tea.ExecProcess(sess.Cmd, func(execErr error) tea.Msg {
		content, changed, readErr := sess.ReadAndCleanup(initialDraft)
		if execErr != nil {
			return EditorFinishedMsg{Content: initialDraft, Err: fmt.Errorf("editor exited with error: %w", execErr)}
		}
		if readErr != nil {
			return EditorFinishedMsg{Content: initialDraft, Err: readErr}
		}
		return EditorFinishedMsg{Content: content, Changed: changed}
	}), nil
}

// RunEditorSync runs a prepared editor session synchronously (useful outside a
// full tea.Program or in integration tests) and guarantees temp-file cleanup.
func RunEditorSync(ctx context.Context, initialDraft string) (string, bool, error) {
	sess, err := PrepareEditor(initialDraft)
	if err != nil {
		return initialDraft, false, err
	}
	cmd := exec.CommandContext(ctx, sess.Cmd.Path, sess.Cmd.Args[1:]...)
	runErr := cmd.Run()
	content, changed, readErr := sess.ReadAndCleanup(initialDraft)
	if runErr != nil {
		return initialDraft, false, fmt.Errorf("editor exited with error: %w", runErr)
	}
	if readErr != nil {
		return initialDraft, false, readErr
	}
	return content, changed, nil
}
