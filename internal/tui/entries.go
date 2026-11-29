package tui

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/theme"
	tuistrings "github.com/fledgeling-co/gravity/internal/tui/strings"
)

// Transcript entries (TUI-6/8, design of record docs/design/tui/specs/main-*.json).
// The transcript is a list of structured entries rendered at the current width,
// so a tool call can expand and collapse, markdown reflows, and an entry is
// rendered the same way whether it is still live or printed to scrollback.

type entryKind int

const (
	entUser entryKind = iota
	entText
	entTool
	entTopic
	entNote
	entContext
	entOutcome
	entError
	entInterrupted
	entBtw
)

type entry struct {
	kind     entryKind
	text     string // user prompt, model markdown, note text, topic title
	sub      string // topic summary
	tool     *toolEntry
	out      *EvDone
	ctxStats *ContextStats
	errv     errView
	block    bool // a note that is a multi-line block (rendered dim, no bullet)
}

// toolEntry is one tool call's receipt.
type toolEntry struct {
	name     string
	args     map[string]any
	running  bool
	isErr    bool
	output   string
	dur      time.Duration
	diff     []DiffLine
	expanded bool
}

// errView is an error in the ERR-4 shape: what happened, what to do, the reason.
type errView struct {
	happened, detail, fix, reason string
}

// errViewOf maps an error to the ERR-4 shape, using the catalogue's structured
// fields when the error carries them.
func errViewOf(err error) errView {
	var ae *errs.Error
	if errors.As(err, &ae) {
		happened, fix, reason := ae.Render()
		return errView{happened: happened, fix: fix, reason: string(reason)}
	}
	return errView{happened: err.Error()}
}

// displayName is the tool's receipt name, following the design frames.
func displayName(name string) string {
	switch name {
	case "view_file":
		return "Read"
	case "view_file_outline":
		return "Outline"
	case "grep_search":
		return "Grep"
	case "find_by_name":
		return "Find"
	case "list_dir":
		return "List"
	case "edit":
		return "Update"
	case "write_to_file":
		return "Write"
	case "run_command":
		return "Bash"
	case "command_status":
		return "Job"
	case "update_plan":
		return "Update Todos"
	case "delegate":
		return "Agent"
	case "tool_search":
		return "Tool search"
	case "mcp_invoke":
		return "MCP"
	}
	// Unknown names come from MCP servers, plugins and extensions; strip any
	// escape sequence before it reaches the terminal (SEC-3).
	return sanitizeInline(name)
}

func argStr(args map[string]any, k string) string {
	if args == nil {
		return ""
	}
	s, _ := args[k].(string)
	return s
}

// keyArg is the argument shown in the receipt: the path, query, command or kind.
func keyArg(name string, args map[string]any) string {
	return cleanLine(rawKeyArg(name, args))
}

func rawKeyArg(name string, args map[string]any) string {
	switch name {
	case "view_file", "view_file_outline", "edit", "write_to_file":
		return argStr(args, "path")
	case "grep_search":
		return fmt.Sprintf("%q", argStr(args, "query"))
	case "find_by_name":
		return argStr(args, "pattern")
	case "list_dir":
		if p := argStr(args, "path"); p != "" {
			return p
		}
		return "."
	case "run_command":
		return argStr(args, "command")
	case "command_status":
		return argStr(args, "job_id")
	case "delegate":
		return argStr(args, "kind")
	case "mcp_invoke":
		return argStr(args, "name")
	case "tool_search":
		return fmt.Sprintf("%q", argStr(args, "query"))
	case "update_plan":
		return ""
	}
	for _, v := range args {
		if s, ok := v.(string); ok && s != "" {
			return s
		}
	}
	return ""
}

func countLines(s string) int {
	s = strings.TrimRight(s, "\n")
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}

// fmtDur renders a duration the way the receipts show it: 0.4s, 3.1s, 1m04s.
func fmtDur(d time.Duration) string {
	switch {
	case d < 100*time.Millisecond:
		return ""
	case d < time.Minute:
		return fmt.Sprintf("%.1fs", d.Seconds())
	default:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
}

// commandOutput splits a run_command result ("exit N\n--- output ---\n…") into
// its status line and output lines.
func commandOutput(out string) (status string, lines []string) {
	head, body, _ := strings.Cut(out, "\n--- output ---\n")
	status = strings.TrimSpace(head)
	body = strings.TrimRight(body, "\n")
	if body != "" {
		lines = strings.Split(body, "\n")
	}
	return
}

// summary is the receipt's result line (TUI-8: the result size and duration).
func (t *toolEntry) summary() string {
	return cleanLine(t.rawSummary())
}

func (t *toolEntry) rawSummary() string {
	if t.running {
		return "running…"
	}
	first := strings.TrimSpace(strings.SplitN(t.output, "\n", 2)[0])
	dur := fmtDur(t.dur)
	with := func(s string) string {
		if dur != "" {
			return s + " · " + dur
		}
		return s
	}
	switch t.name {
	case "edit", "write_to_file":
		if t.isErr {
			return first
		}
		a, r := DiffStats(t.diff)
		return fmt.Sprintf("+%d −%d", a, r)
	case "run_command":
		status, lines := commandOutput(t.output)
		if strings.HasPrefix(status, "started background job") {
			return status
		}
		last := ""
		for i := len(lines) - 1; i >= 0; i-- {
			if s := strings.TrimSpace(lines[i]); s != "" {
				last = s
				break
			}
		}
		if t.isErr {
			if last != "" {
				return with(status + " — " + last)
			}
			return with(status)
		}
		if last == "" {
			last = "done"
		}
		return with(last)
	}
	if t.isErr {
		return first
	}
	switch t.name {
	case "view_file", "view_file_outline":
		return with(fmt.Sprintf("%d lines", countLines(t.output)))
	case "grep_search":
		if strings.HasPrefix(first, "no matches") {
			return "no matches"
		}
		n := countLines(t.output)
		if strings.Contains(t.output, "… stopped at") {
			n--
		}
		return with(fmt.Sprintf("%d matches", n))
	case "find_by_name":
		if strings.HasPrefix(first, "no files") {
			return "no files"
		}
		return fmt.Sprintf("%d files", countLines(t.output))
	case "list_dir":
		return fmt.Sprintf("%d entries", countLines(t.output))
	}
	if first == "" {
		return with("done")
	}
	return with(first)
}

// expandable reports whether the receipt has more to show on ctrl+o.
func (t *toolEntry) expandable() bool {
	if t.running {
		return false
	}
	if len(t.diff) > 0 {
		return true
	}
	if t.name == "run_command" {
		_, lines := commandOutput(t.output)
		return len(lines) > 1
	}
	return countLines(t.output) > 1 && t.name != "update_plan"
}

// todoRows renders update_plan's items as ☒ ◐ ☐ rows (TUI-6).
func (m Model) todoRows(args map[string]any) []string {
	items, _ := args["items"].([]any)
	var rows []string
	for _, it := range items {
		mm, _ := it.(map[string]any)
		text := cleanLine(argStr(mm, "text"))
		switch argStr(mm, "status") {
		case "done":
			rows = append(rows, m.st.Dim.Render("☒ "+text))
		case "in_progress":
			rows = append(rows, m.st.Strong.Render("◐ "+text))
		case "blocked":
			rows = append(rows, m.st.Dim.Render("⊘ "+text+" (blocked)"))
		default:
			rows = append(rows, m.st.Dim.Render("☐ "+text))
		}
	}
	return rows
}

// lightTheme reports whether the session's resolved palette is light (TUI-3).
func (m Model) lightTheme() bool {
	return theme.ResolveMode(m.themeMode) == theme.ModeLight
}

func (m Model) okStyle() lipgloss.Style {
	if m.caps.NoColor {
		return lipgloss.NewStyle()
	}
	if m.lightTheme() {
		return lipgloss.NewStyle().Foreground(theme.LightOK.Lip())
	}
	return lipgloss.NewStyle().Foreground(theme.OK.Lip())
}

func (m Model) errStyle() lipgloss.Style {
	if m.caps.NoColor {
		return lipgloss.NewStyle()
	}
	if m.lightTheme() {
		return lipgloss.NewStyle().Foreground(theme.LightDanger.Lip())
	}
	return lipgloss.NewStyle().Foreground(theme.Danger.Lip())
}

func (m Model) warnStyle() lipgloss.Style {
	if m.caps.NoColor {
		return lipgloss.NewStyle()
	}
	if m.lightTheme() {
		return lipgloss.NewStyle().Foreground(theme.LightWarn.Lip())
	}
	return lipgloss.NewStyle().Foreground(theme.Warn.Lip())
}

// connect prefixes a receipt's body lines with the ⎿ connector on the first.
func (m Model) connect(lines []string) []string {
	for i := range lines {
		if i == 0 {
			lines[i] = m.st.Dim.Render("  ⎿  ") + lines[i]
		} else {
			lines[i] = "     " + lines[i]
		}
	}
	return lines
}

// renderTool renders one receipt: the call line and its result (or the
// expanded diff / output).
func (m Model) renderTool(t *toolEntry, w int) []string {
	arg := keyArg(t.name, t.args)
	head := displayName(t.name)
	if arg != "" {
		head += "(" + arg + ")"
	}
	bullet := m.st.Accent.Render("● ")
	if t.isErr {
		bullet = m.errStyle().Render("✗ ")
	}
	headLine := bullet + m.st.Accent.Render(ansi.Truncate(head, max(8, w-14), "…"))
	if t.expandable() && t.expanded {
		headLine += m.st.Dim.Render("   ctrl+o to collapse")
	}
	lines := []string{headLine}

	switch {
	case t.name == "update_plan" && !t.isErr:
		return append(lines, m.connect(m.todoRows(t.args))...)
	case t.expanded && len(t.diff) > 0:
		return append(lines, m.renderDiff(t.diff, w, 40)...)
	case t.expanded:
		var body []string
		if t.name == "run_command" {
			// Plain status: every body line is cleaned and styled exactly
			// once below, so pre-rendered SGR never reaches cleanLine.
			status, out := commandOutput(t.output)
			body = append(body, status)
			body = append(body, out...)
		} else {
			body = strings.Split(strings.TrimRight(t.output, "\n"), "\n")
		}
		if len(body) > 40 {
			body = append(body[:40], fmt.Sprintf("… %d more lines", len(body)-40))
		}
		for i := range body {
			body[i] = m.st.Dim.Render(ansi.Truncate(cleanLine(body[i]), max(8, w-6), "…"))
		}
		return append(lines, m.connect(body)...)
	}

	sum := ansi.Truncate(t.summary(), max(8, w-24), "…")
	var res string
	switch {
	case t.isErr:
		res = m.errStyle().Render(sum)
	case len(t.diff) > 0:
		res = m.okStyle().Render(sum)
	case t.running:
		res = m.st.Dim.Render(sum)
	default:
		res = m.st.Dim.Render(sum)
	}
	if t.expandable() {
		res += m.st.Dim.Render("   ctrl+o to expand")
	}
	return append(lines, m.connect([]string{res})...)
}

// renderOutcome renders the turn's §7.2 outcome line (design main-done).
func (m Model) renderOutcome(src *EvDone) []string {
	// Outcome, reason and the verifying command come from the runtime and the
	// model (a run_command argument); sanitize before styling (SEC-3).
	d := *src
	d.Outcome, d.Reason, d.Verified = sanitizeInline(d.Outcome), sanitizeInline(d.Reason), sanitizeInline(d.Verified)
	var head string
	switch d.Outcome {
	case "done":
		head = m.okStyle().Render("✓ ") + m.st.Strong.Render("Done")
	case "done_unverified":
		head = m.warnStyle().Render("● ") + m.st.Strong.Render("Done, not verified") +
			m.st.Dim.Render(" — no build or test ran after the last edit")
	case "needs_approval":
		head = m.warnStyle().Render("● ") + m.st.Strong.Render("Stopped") +
			m.st.Dim.Render(" — the action was not approved; tell gravity what to do instead")
	case "budget_exhausted":
		head = m.warnStyle().Render("● ") + m.st.Strong.Render("Stopped") +
			m.st.Dim.Render(" — the "+d.Reason+" budget ran out; ask it to continue")
	case "stalled":
		head = m.errStyle().Render("✗ ") + m.st.Strong.Render("Stopped") +
			m.st.Dim.Render(" — "+d.Reason)
	default:
		head = m.errStyle().Render("✗ ") + m.st.Strong.Render(d.Outcome)
		if d.Reason != "" {
			head += m.st.Dim.Render(" — " + d.Reason)
		}
	}
	lines := []string{head}
	var facts []string
	if d.Verified != "" {
		facts = append(facts, "verified by  "+d.Verified)
	}
	if d.Files > 0 {
		s := "files"
		if d.Files == 1 {
			s = "file"
		}
		facts = append(facts, fmt.Sprintf("%d %s · +%d −%d", d.Files, s, d.Added, d.Removed))
	}
	if len(facts) > 0 {
		lines = append(lines, m.st.Dim.Render("  "+strings.Join(facts, "   ·   ")))
	}
	if d.Files > 0 {
		lines = append(lines, m.st.Dim.Render("  /rewind to undo   ·   /cost for the breakdown"))
	}
	return lines
}

// renderError renders an error in the ERR-4 shape (design main-error): what
// happened, then what to do, then the reason code dimmed.
func (m Model) renderError(e errView, w int) []string {
	e = errView{happened: cleanLine(e.happened), detail: cleanLine(e.detail), fix: cleanLine(e.fix), reason: cleanLine(e.reason)}
	lines := []string{m.errStyle().Render("✗ " + ansi.Wrap(e.happened, w-2, ""))}
	if e.detail != "" {
		lines = append(lines, m.st.Dim.Render("  "+e.detail))
	}
	if e.fix != "" {
		lines = append(lines, "", m.st.Strong.Render("  fix     ")+m.st.Text.Render(e.fix))
	}
	if e.reason != "" {
		lines = append(lines, m.st.Dim.Render("  reason  "+e.reason))
	}
	return lines
}

// renderEntry renders one entry to display lines at width w.
func (m Model) renderEntry(e entry, w int) []string {
	switch e.kind {
	case entUser:
		return wrapTo(m.st.Accent.Render("› ")+m.st.Strong.Render(clean(e.text)), w)
	case entText:
		return strings.Split(m.md.renderMode(e.text, w, m.caps.NoColor, m.lightTheme()), "\n")
	case entTool:
		return m.renderTool(e.tool, w)
	case entTopic:
		lines := []string{m.st.Strong.Render("▸ " + cleanLine(e.text))}
		if e.sub != "" {
			lines = append(lines, m.st.Dim.Render("  "+cleanLine(e.sub)))
		}
		return lines
	case entOutcome:
		return m.renderOutcome(e.out)
	case entError:
		return m.renderError(e.errv, w)
	case entInterrupted:
		return []string{m.st.Dim.Render(tuistrings.InterruptedNote)}
	case entBtw:
		lines := []string{m.st.Accent.Render("▸ btw: ") + m.st.Strong.Render(cleanLine(e.sub))}
		body := strings.TrimSpace(e.text)
		if body != "" {
			for _, l := range strings.Split(m.md.renderMode(body, max(16, w-4), m.caps.NoColor, m.lightTheme()), "\n") {
				lines = append(lines, m.st.Dim.Render("  │ ")+l)
			}
		}
		return lines
	case entContext:
		if e.ctxStats == nil {
			return nil
		}
		return strings.Split(RenderContextBreakdown(m.st, *e.ctxStats, w), "\n")
	default: // note
		if e.block {
			var out []string
			for _, l := range strings.Split(clean(e.text), "\n") {
				out = append(out, wrapTo(m.st.Dim.Render(l), w)...)
			}
			return out
		}
		return wrapTo(m.st.Dim.Render("· "+cleanLine(e.text)), w)
	}
}

// spaced reports whether a blank line separates this entry from the previous
// one: a new prompt, model text, an outcome or an error stand apart; a run of
// tool receipts stays together.
func spaced(prev, cur entry) bool {
	if cur.kind == entTool && prev.kind == entTool {
		return false
	}
	if cur.kind == entNote && prev.kind == entNote {
		return false
	}
	return true
}

func wrapTo(s string, w int) []string {
	if w < 10 {
		w = 10
	}
	return strings.Split(ansi.Wrap(s, w, ""), "\n")
}

// renderEntries renders a run of entries with the spacing rule; prev is the
// entry before the run (for the first separator), nil at the very start.
func (m Model) renderEntries(es []entry, prev *entry, w int) []string {
	var out []string
	for i, e := range es {
		var p *entry
		if i > 0 {
			p = &es[i-1]
		} else {
			p = prev
		}
		if p != nil && spaced(*p, e) {
			out = append(out, "")
		}
		out = append(out, m.renderEntry(e, w)...)
	}
	return out
}
