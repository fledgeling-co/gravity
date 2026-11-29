package tui

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fledgeling-co/gravity/internal/theme"
	tuistrings "github.com/fledgeling-co/gravity/internal/tui/strings"
)

// Wave 1C /context breakdown, /copy clipboard helper, and live /theme switcher
// (PRD v2 TUI-29 subset).

const maxOSC52Bytes = 100 * 1024 // safe terminal OSC 52 payload cap

// RenderContextBreakdown renders a visual token breakdown of ContextStats for
// /context, fitting cleanly at 80 and 160 columns in dark, light, and NO_COLOR
// themes (TUI-29, CTX-11).
func RenderContextBreakdown(st theme.Styles, stats ContextStats, width int) string {
	if width < 40 {
		width = 80
	}
	estTotal := stats.TotalTokens
	if estTotal <= 0 {
		estTotal = stats.SystemTokens + stats.CoreToolTokens + stats.MCPToolTokens +
			stats.SkillTokens + stats.InstructionTokens + stats.HistoryTokens
	}
	displayTotal := estTotal
	hasMeasured := stats.ActualPromptTokens > 0
	if hasMeasured {
		displayTotal = stats.ActualPromptTokens
	}
	budget := stats.BudgetTokens
	pct := 0
	if budget > 0 {
		pct = displayTotal * 100 / budget
	}

	barWidth := 24
	if width >= 100 {
		barWidth = 32
	}
	filled := 0
	if budget > 0 {
		filled = displayTotal * barWidth / budget
		if filled > barWidth {
			filled = barWidth
		}
		if filled < 0 {
			filled = 0
		}
	}
	bar := strings.Repeat("█", filled) + strings.Repeat("░", barWidth-filled)

	var lines []string
	header := fmt.Sprintf("context breakdown · %s / %s tokens (%d%%)",
		formatIntComma(displayTotal), formatIntComma(budget), pct)
	lines = append(lines, st.Strong.Render(header))
	lines = append(lines, fmt.Sprintf("  %s  %d%%  ·  cached %d%%",
		st.Accent.Render(bar), pct, stats.CachedPct))

	autoState := "off"
	if stats.AutoCompact {
		thresh := stats.CompactThresholdPct
		if thresh <= 0 {
			thresh = 80
		}
		autoState = fmt.Sprintf("on at %d%%", thresh)
	}
	lines = append(lines, st.Dim.Render("  auto-compact: "+autoState))
	if hasMeasured && estTotal > 0 {
		lines = append(lines, st.Dim.Render(fmt.Sprintf("  measured: %s tok (last request) · local estimate: %s tok",
			formatIntComma(stats.ActualPromptTokens), formatIntComma(estTotal))))
	}
	lines = append(lines, "")

	type bucket struct {
		label  string
		tokens int
	}
	buckets := []bucket{
		{"system prompt", stats.SystemTokens},
		{"core tools", stats.CoreToolTokens},
		{"mcp schemas", stats.MCPToolTokens},
		{"skills", stats.SkillTokens},
		{"instructions", stats.InstructionTokens},
		{"conversation", stats.HistoryTokens},
	}
	for _, b := range buckets {
		share := 0
		if estTotal > 0 {
			share = b.tokens * 100 / estTotal
		}
		row := fmt.Sprintf("  %-15s %9s tok  (%2d%%)", b.label, formatIntComma(b.tokens), share)
		lines = append(lines, st.Text.Render(row))
	}

	for i := range lines {
		lines[i] = ansiTruncate(lines[i], width)
	}
	return strings.Join(lines, "\n")
}

func formatIntComma(n int) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := fmt.Sprintf("%d", n)
	if len(s) <= 3 {
		if neg {
			return "-" + s
		}
		return s
	}
	var out []byte
	rem := len(s) % 3
	if rem > 0 {
		out = append(out, s[:rem]...)
	}
	for i := rem; i < len(s); i += 3 {
		if len(out) > 0 {
			out = append(out, ',')
		}
		out = append(out, s[i:i+3]...)
	}
	if neg {
		return "-" + string(out)
	}
	return string(out)
}

// LastAssistantText returns the concatenated markdown text of the most recent
// assistant reply in the transcript, or ("", false) if none exists (TUI-29 /copy).
func (m Model) LastAssistantText() (string, bool) {
	// Only the current conversation: entries before clearBoundary belong to a
	// cleared or switched-away session.
	start := clampInt(m.clearBoundary, 0, len(m.entries))
	return lastAssistantEntryText(m.entries[start:])
}

func lastAssistantEntryText(entries []entry) (string, bool) {
	var parts []string
	for i := len(entries) - 1; i >= 0; i-- {
		switch entries[i].kind {
		case entText:
			parts = append(parts, entries[i].text)
		case entUser:
			if len(parts) > 0 {
				return joinReversed(parts), true
			}
			return "", false
		}
	}
	if len(parts) == 0 {
		return "", false
	}
	return joinReversed(parts), true
}

func joinReversed(parts []string) string {
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return strings.Join(parts, "\n\n")
}

// copyTimeout bounds the OS clipboard helper (pbcopy, wl-copy, xclip, xsel).
const copyTimeout = 5 * time.Second

// copyDoneMsg reports the outcome of an asynchronous /copy.
type copyDoneMsg struct {
	bytes  int
	method string
	err    error
}

// copyCmd copies text off the Bubble Tea event loop: the clipboard helper is
// an external process that can hang, and Update must stay responsive.
func copyCmd(text string, opts CopyOptions) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), copyTimeout)
		defer cancel()
		method, err := CopyToClipboard(ctx, text, opts)
		return copyDoneMsg{bytes: len(text), method: method, err: err}
	}
}

// FormatOSC52 encodes text into a standard OSC 52 clipboard write sequence.
func FormatOSC52(text string) (string, error) {
	if text == "" {
		return "", errors.New("nothing to copy")
	}
	if len(text) > maxOSC52Bytes {
		return "", fmt.Errorf("reply is %d bytes, exceeding OSC 52 cap of %d bytes", len(text), maxOSC52Bytes)
	}
	return "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(text)) + "\x07", nil
}

// CopyOptions configures CopyToClipboard.
type CopyOptions struct {
	TermWriter io.Writer // optional terminal writer for OSC 52
	GOOS       string    // OS override for tests; "" uses runtime.GOOS
	// RunClipboard pipes text into a platform clipboard command; nil uses OS defaults.
	RunClipboard func(ctx context.Context, name string, args []string, input string) error
	// LookPath resolves clipboard binaries; nil uses exec.LookPath.
	LookPath func(file string) (string, error)
}

// CopyToClipboard copies text using OSC 52 (when TermWriter is provided) and/or
// the host OS clipboard tool (pbcopy on macOS; wl-copy, xclip, or xsel on Linux).
// It returns the method(s) that succeeded or an error when neither path succeeded.
func CopyToClipboard(ctx context.Context, text string, opts CopyOptions) (string, error) {
	if text == "" {
		return "", errors.New(tuistrings.CopyEmptyNote)
	}
	var methods []string
	var errsList []string

	if opts.TermWriter != nil {
		seq, err := FormatOSC52(text)
		if err != nil {
			errsList = append(errsList, "osc52: "+err.Error())
		} else if _, werr := io.WriteString(opts.TermWriter, seq); werr != nil {
			errsList = append(errsList, "osc52: "+werr.Error())
		} else {
			methods = append(methods, "osc52")
		}
	}

	clipMethod, clipErr := copyOSClipboard(ctx, text, opts)
	if clipErr == nil && clipMethod != "" {
		methods = append(methods, clipMethod)
	} else if clipErr != nil {
		errsList = append(errsList, clipErr.Error())
	}

	if len(methods) == 0 {
		if len(errsList) == 0 {
			return "", errors.New("no clipboard transport available")
		}
		return "", fmt.Errorf("copy failed (%s)", strings.Join(errsList, "; "))
	}
	return strings.Join(methods, "+"), nil
}

func copyOSClipboard(ctx context.Context, text string, opts CopyOptions) (string, error) {
	goos := opts.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	lookPath := opts.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	runClip := opts.RunClipboard
	if runClip == nil {
		runClip = defaultRunClipboard
	}

	type candidate struct {
		name string
		args []string
	}
	var cands []candidate
	switch goos {
	case "darwin":
		cands = []candidate{{name: "pbcopy"}}
	case "linux":
		cands = []candidate{
			{name: "wl-copy"},
			{name: "xclip", args: []string{"-selection", "clipboard"}},
			{name: "xsel", args: []string{"--clipboard", "--input"}},
		}
	default:
		return "", fmt.Errorf("no OS clipboard tool configured for %s", goos)
	}

	var lastErr error
	for _, c := range cands {
		if _, err := lookPath(c.name); err != nil {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		err := runClip(cctx, c.name, c.args, text)
		cancel()
		if err == nil {
			return c.name, nil
		}
		lastErr = fmt.Errorf("%s: %w", c.name, err)
	}
	if lastErr != nil {
		return "", lastErr
	}
	return "", fmt.Errorf("no clipboard binary found on PATH for %s", goos)
}

func defaultRunClipboard(ctx context.Context, name string, args []string, input string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = strings.NewReader(input)
	return cmd.Run()
}

// ParseThemeMode validates a /theme argument ("auto", "light", or "dark").
func ParseThemeMode(arg string) (theme.Mode, error) {
	switch strings.ToLower(strings.TrimSpace(arg)) {
	case "", "auto":
		return theme.ModeAuto, nil
	case "light":
		return theme.ModeLight, nil
	case "dark":
		return theme.ModeDark, nil
	default:
		return "", fmt.Errorf("unknown theme %q — use auto, light or dark", arg)
	}
}

// ContrastCheck records one foreground/surface WCAG-AA check result.
type ContrastCheck struct {
	Role     string
	Ratio    float64
	MinRatio float64
	Pass     bool
}

// ThemeContrastReport summarizes WCAG-AA contrast checks for a resolved theme mode.
type ThemeContrastReport struct {
	Mode   theme.Mode
	Checks []ContrastCheck
	AllOK  bool
}

// CheckThemeWCAG verifies that every foreground role in mode meets WCAG AA
// contrast ratios (>=4.5:1 for body/accent/status text, >=3.0:1 for dim/outline
// UI glyphs) against the mode's surface color (TUI-17, TUI-29).
func CheckThemeWCAG(mode theme.Mode) ThemeContrastReport {
	resolved := theme.ResolveMode(mode)
	var surface theme.Color
	type pair struct {
		name string
		fg   theme.Color
		min  float64
	}
	var roles []pair
	if resolved == theme.ModeLight {
		surface = theme.LightSurface
		roles = []pair{
			{"text", theme.LightText, theme.ContrastBodyText},
			{"strong", theme.LightTextStrong, theme.ContrastBodyText},
			{"dim", theme.LightTextDim, theme.ContrastLarge},
			{"outline", theme.LightOutline, theme.ContrastLarge},
			{"accent", theme.LightAccent, theme.ContrastBodyText},
			{"ok", theme.LightOK, theme.ContrastBodyText},
			{"warn", theme.LightWarn, theme.ContrastBodyText},
			{"danger", theme.LightDanger, theme.ContrastBodyText},
		}
	} else {
		surface = theme.Surface
		roles = []pair{
			{"text", theme.Text, theme.ContrastBodyText},
			{"strong", theme.TextStrong, theme.ContrastBodyText},
			{"dim", theme.TextDim, theme.ContrastLarge},
			{"outline", theme.Outline, theme.ContrastLarge},
			{"accent", theme.Accent, theme.ContrastBodyText},
			{"ok", theme.OK, theme.ContrastBodyText},
			{"warn", theme.Warn, theme.ContrastBodyText},
			{"danger", theme.Danger, theme.ContrastBodyText},
		}
	}
	rep := ThemeContrastReport{Mode: resolved, AllOK: true}
	for _, r := range roles {
		ratio := theme.ContrastRatio(r.fg, surface)
		ok := ratio >= r.min
		if !ok {
			rep.AllOK = false
		}
		rep.Checks = append(rep.Checks, ContrastCheck{
			Role:     r.name,
			Ratio:    ratio,
			MinRatio: r.min,
			Pass:     ok,
		})
	}
	return rep
}

// SwitchTheme resolves mode, rebuilds theme.Styles for caps, updates lipgloss
// background polarity, and returns the WCAG-AA contrast audit report (TUI-29).
func SwitchTheme(caps theme.Caps, mode theme.Mode) (theme.Mode, theme.Styles, ThemeContrastReport) {
	resolved := theme.ResolveMode(mode)
	lipgloss.SetHasDarkBackground(resolved != theme.ModeLight)
	styles := theme.NewStylesForMode(caps, resolved)
	report := CheckThemeWCAG(resolved)
	return resolved, styles, report
}

// ApplyTheme switches the live TUI model's theme in place while preserving any
// in-progress composer draft text (TUI-29).
func (m *Model) ApplyTheme(arg string) (theme.Mode, error) {
	mode, err := ParseThemeMode(arg)
	if err != nil {
		return "", err
	}
	resolved, styles, _ := SwitchTheme(m.caps, mode)
	draft := m.ta.Value()
	m.st = styles
	m.ta = newInput(m.st)
	if draft != "" {
		m.ta.SetValue(draft)
		m.ta.CursorEnd()
	}
	m.layoutInput()
	return resolved, nil
}
