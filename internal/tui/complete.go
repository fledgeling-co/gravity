package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/sandbox"
	"github.com/fledgeling-co/gravity/internal/theme"
	"github.com/fledgeling-co/gravity/internal/untrusted"
	"github.com/fledgeling-co/gravity/internal/workspace"
)

// Cursor-aware completion engine, scrollable popup with keyboard/mouse parity,
// `<invoked_skills>` user-turn formatter, and bounded secret-redacted `@file`
// attachment builder (TUI-20, TUI-21, TUI-24).

// TriggerKind identifies which completion trigger is active at the cursor.
type TriggerKind string

const (
	TriggerNone  TriggerKind = ""
	TriggerSlash TriggerKind = "/"
	TriggerFile  TriggerKind = "@"
)

// CompletionToken describes the active `/` or `@` token under the cursor.
type CompletionToken struct {
	Kind           TriggerKind // TriggerSlash or TriggerFile
	Raw            string      // raw slice up to cursor (e.g. "/des", "@internal/tui", "@@dist")
	Prefix         string      // query text after trigger ("/" or "@" / "@@")
	IncludeIgnored bool        // true when triggered with "@@" (TUI-21)
	StartRune      int         // inclusive rune index of the trigger character
	EndRune        int         // exclusive rune index at the cursor
	ReplaceEndRune int         // exclusive rune index of the full token to replace
	AtStart        bool        // true when only whitespace precedes StartRune
}

// ExtractCompletionToken inspects input at cursorRune (0..len([]rune(input)))
// and returns the active `/` or `@` completion token, if any (TUI-20, TUI-21).
//
// Rules:
//   - A trigger must begin at rune 0 or immediately after whitespace, so emails
//     ("user@example.com") and mid-path slashes ("internal/tui/app.go") never
//     false-trigger.
//   - `/` tokens disallow a second `/` (so filesystem paths like "/usr/local"
//     do not open the skill palette) and allow letters, digits, '-', '_', '.', ':'.
//   - `@` tokens allow workspace path characters; a `@@` prefix sets
//     IncludeIgnored=true so gitignored paths can be opted into explicitly.
func ExtractCompletionToken(input string, cursorRune int) (CompletionToken, bool) {
	runes := []rune(input)
	if cursorRune < 0 {
		cursorRune = 0
	}
	if cursorRune > len(runes) {
		cursorRune = len(runes)
	}

	// Walk back to the start of the current whitespace-delimited token.
	start := cursorRune
	for start > 0 && !unicode.IsSpace(runes[start-1]) {
		start--
	}
	if start == cursorRune {
		return CompletionToken{}, false
	}

	// Find the end of the full whitespace-delimited token for clean replacement.
	replaceEnd := cursorRune
	for replaceEnd < len(runes) && !unicode.IsSpace(runes[replaceEnd]) {
		replaceEnd++
	}

	raw := string(runes[start:cursorRune])
	atStart := strings.TrimSpace(string(runes[:start])) == ""

	switch runes[start] {
	case '/':
		prefix := raw[1:]
		if !validSlashPrefix(prefix) {
			return CompletionToken{}, false
		}
		return CompletionToken{
			Kind:           TriggerSlash,
			Raw:            raw,
			Prefix:         prefix,
			StartRune:      start,
			EndRune:        cursorRune,
			ReplaceEndRune: replaceEnd,
			AtStart:        atStart,
		}, true

	case '@':
		includeIgnored := false
		prefix := raw[1:]
		if strings.HasPrefix(raw, "@@") {
			includeIgnored = true
			prefix = raw[2:]
		}
		// Reject triple-at or non-path punctuation noise.
		if strings.HasPrefix(prefix, "@") {
			return CompletionToken{}, false
		}
		return CompletionToken{
			Kind:           TriggerFile,
			Raw:            raw,
			Prefix:         prefix,
			IncludeIgnored: includeIgnored,
			StartRune:      start,
			EndRune:        cursorRune,
			ReplaceEndRune: replaceEnd,
			AtStart:        atStart,
		}, true
	}

	return CompletionToken{}, false
}

func validSlashPrefix(prefix string) bool {
	for _, r := range prefix {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r), r == '-', r == '_', r == '.', r == ':':
		default:
			return false
		}
	}
	return true
}

// ApplyCompletion replaces tok in input with item's insertion text without
// clobbering surrounding text (TUI-20, TUI-21). For non-directory items, a
// trailing space is inserted when not already followed by whitespace so the
// user can keep typing immediately (e.g. "use /design-craft and /ux-craft").
// Directory completions keep their trailing "/" with no space so the user can
// keep drilling into subdirectories.
func ApplyCompletion(input string, tok CompletionToken, item CompletionItem) (string, int) {
	ins := item.InsertText
	if ins == "" {
		ins = item.Label
	}
	if item.Kind == CompletionDir && ins != "" && !strings.HasSuffix(ins, "/") {
		ins += "/"
	}

	runes := []rune(input)
	start := clampInt(tok.StartRune, 0, len(runes))
	end := clampInt(tok.ReplaceEndRune, start, len(runes))

	before := runes[:start]
	after := runes[end:]
	insRunes := []rune(ins)

	addSpace := item.Kind != CompletionDir && (len(after) == 0 || !unicode.IsSpace(after[0]))

	out := make([]rune, 0, len(before)+len(insRunes)+len(after)+1)
	out = append(out, before...)
	out = append(out, insRunes...)
	cursor := len(out)
	if addSpace {
		out = append(out, ' ')
		cursor = len(out)
	}
	out = append(out, after...)
	return string(out), cursor
}

// ApplyPrefix replaces only tok.StartRune..tok.EndRune with prefix (without
// appending a trailing space) for unambiguous Tab prefix extension.
func ApplyPrefix(input string, tok CompletionToken, prefix string) (string, int) {
	runes := []rune(input)
	start := clampInt(tok.StartRune, 0, len(runes))
	end := clampInt(tok.EndRune, start, len(runes))

	before := runes[:start]
	after := runes[end:]
	insRunes := []rune(prefix)

	out := make([]rune, 0, len(before)+len(insRunes)+len(after))
	out = append(out, before...)
	out = append(out, insRunes...)
	cursor := len(out)
	out = append(out, after...)
	return string(out), cursor
}

// CommonCompletionPrefix computes the longest shared insertion prefix across
// items (for Tab partial completion).
func CommonCompletionPrefix(items []CompletionItem) string {
	if len(items) == 0 {
		return ""
	}
	textOf := func(it CompletionItem) string {
		if it.InsertText != "" {
			return it.InsertText
		}
		return it.Label
	}
	p := []rune(textOf(items[0]))
	for _, it := range items[1:] {
		c := []rune(textOf(it))
		n := len(p)
		if len(c) < n {
			n = len(c)
		}
		i := 0
		for i < n && p[i] == c[i] {
			i++
		}
		p = p[:i]
		if len(p) == 0 {
			return ""
		}
	}
	return string(p)
}

// ASCIIBitmask builds a 64-bit presence mask over lowercased ASCII characters
// for fast O(1) fuzzy-match pre-filtering (PERF-10).
func ASCIIBitmask(s string) uint64 {
	var m uint64
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		switch {
		case c >= 'a' && c <= 'z':
			m |= 1 << (c - 'a')
		case c >= '0' && c <= '9':
			m |= 1 << (26 + (c - '0'))
		case c == '/':
			m |= 1 << 36
		case c == '.':
			m |= 1 << 37
		case c == '-':
			m |= 1 << 38
		case c == '_':
			m |= 1 << 39
		case c == ':':
			m |= 1 << 40
		}
	}
	return m
}

// FuzzyMatchScore scores query against candidate (case-insensitive) using
// exact, prefix, word-boundary, and contiguous-subsequence bonuses.
func FuzzyMatchScore(query, candidate string) (int, bool) {
	if query == "" {
		return 0, true
	}
	q := strings.ToLower(query)
	c := strings.ToLower(candidate)
	if len(q) > len(c) {
		return 0, false
	}
	if q == c {
		return 1000, true
	}
	if strings.HasPrefix(c, q) {
		return 700 - (len(c) - len(q)), true
	}
	if idx := strings.Index(c, q); idx >= 0 {
		score := 450 - idx - (len(c) - len(q))
		if idx == 0 || isTokenBoundary(c[idx-1]) {
			score += 80
		}
		return score, true
	}
	qi := 0
	score := 150
	prev := -2
	for ci := 0; ci < len(c) && qi < len(q); ci++ {
		if c[ci] == q[qi] {
			if ci == prev+1 {
				score += 18
			}
			if ci == 0 || isTokenBoundary(c[ci-1]) {
				score += 28
			}
			prev = ci
			qi++
		}
	}
	if qi != len(q) {
		return 0, false
	}
	return score - (len(c) - len(q)), true
}

func isTokenBoundary(b byte) bool {
	return b == '/' || b == ':' || b == '-' || b == '_' || b == '.' || b == ' '
}

// --- Scrollable completion popup (TUI-24) -----------------------------------

const defaultPopupWindow = 7

// PopupBounds describes the terminal cell rectangle occupied by a rendered
// CompletionPopup for mouse hit-testing (top border at Y, first item at Y+1).
type PopupBounds struct {
	X      int
	Y      int
	Width  int
	Height int
}

// PopupAction reports what happened when a key or mouse event hit the popup.
type PopupAction int

const (
	PopupActionNone PopupAction = iota
	PopupActionNavigate
	PopupActionAccept
	PopupActionDismiss
	PopupActionHover
)

// CompletionPopup is a scrollable keyboard- and mouse-interactive candidate
// list for `/` and `@` completions (TUI-20, TUI-21, TUI-24).
type CompletionPopup struct {
	open      bool
	token     CompletionToken
	items     []CompletionItem
	idx       int
	offset    int
	maxRows   int
	dismissed string // token Raw value dismissed via Esc until the token changes
}

// NewCompletionPopup creates a closed completion popup with the default window
// height (7 visible rows).
func NewCompletionPopup() *CompletionPopup {
	return &CompletionPopup{maxRows: defaultPopupWindow}
}

// Open displays items for tok. If tok matches a token the user just explicitly
// dismissed with Esc, Open stays closed until the token changes.
func (p *CompletionPopup) Open(tok CompletionToken, items []CompletionItem) {
	if p == nil {
		return
	}
	if len(items) == 0 {
		p.open = false
		p.token = tok
		p.items = nil
		p.idx = 0
		p.offset = 0
		return
	}
	if p.dismissed != "" && p.dismissed == tok.Raw {
		return
	}
	p.dismissed = ""

	prevLabel := ""
	if p.open && p.idx >= 0 && p.idx < len(p.items) {
		prevLabel = p.items[p.idx].Label
	}
	p.open = true
	p.token = tok
	p.items = make([]CompletionItem, len(items))
	copy(p.items, items)
	p.idx = 0
	p.offset = 0

	if prevLabel != "" {
		for i, it := range p.items {
			if it.Label == prevLabel {
				p.idx = i
				break
			}
		}
	}
	p.ensureVisible()
}

// Dismiss closes the popup and remembers the current token so it does not
// immediately re-open until the user modifies the token.
func (p *CompletionPopup) Dismiss() {
	if p == nil {
		return
	}
	if p.open {
		p.dismissed = p.token.Raw
	}
	p.open = false
	p.items = nil
	p.idx = 0
	p.offset = 0
}

// Close closes the popup and clears any Esc dismissal latch.
func (p *CompletionPopup) Close() {
	if p == nil {
		return
	}
	p.open = false
	p.dismissed = ""
	p.items = nil
	p.idx = 0
	p.offset = 0
}

// Active reports whether the popup is open with at least one item.
func (p *CompletionPopup) Active() bool {
	return p != nil && p.open && len(p.items) > 0
}

// Token returns the active completion token.
func (p *CompletionPopup) Token() CompletionToken {
	if p == nil {
		return CompletionToken{}
	}
	return p.token
}

// Items returns a copy of the current popup candidates.
func (p *CompletionPopup) Items() []CompletionItem {
	if p == nil || len(p.items) == 0 {
		return nil
	}
	out := make([]CompletionItem, len(p.items))
	copy(out, p.items)
	return out
}

// Index returns the highlighted candidate index.
func (p *CompletionPopup) Index() int {
	if p == nil {
		return 0
	}
	return p.idx
}

// Offset returns the first visible row index in the scroll window.
func (p *CompletionPopup) Offset() int {
	if p == nil {
		return 0
	}
	return p.offset
}

// Selected returns the currently highlighted item.
func (p *CompletionPopup) Selected() (CompletionItem, bool) {
	if !p.Active() || p.idx < 0 || p.idx >= len(p.items) {
		return CompletionItem{}, false
	}
	return p.items[p.idx], true
}

func (p *CompletionPopup) windowSize() int {
	if p == nil || p.maxRows <= 0 {
		return defaultPopupWindow
	}
	return p.maxRows
}

// VisibleCount returns how many item rows are currently visible.
func (p *CompletionPopup) VisibleCount() int {
	if !p.Active() {
		return 0
	}
	w := p.windowSize()
	if len(p.items) < w {
		return len(p.items)
	}
	return w
}

// Height returns the total rendered line height of the popup (rows + 2 borders),
// or 0 when closed.
func (p *CompletionPopup) Height() int {
	if !p.Active() {
		return 0
	}
	return p.VisibleCount() + 2
}

func (p *CompletionPopup) ensureVisible() {
	n := len(p.items)
	if n == 0 {
		p.idx = 0
		p.offset = 0
		return
	}
	p.idx = clampInt(p.idx, 0, n-1)
	win := p.windowSize()
	if p.idx < p.offset {
		p.offset = p.idx
	}
	if p.idx >= p.offset+win {
		p.offset = p.idx - win + 1
	}
	maxOff := n - win
	if maxOff < 0 {
		maxOff = 0
	}
	p.offset = clampInt(p.offset, 0, maxOff)
}

// MoveUp moves selection up by one row, wrapping to the bottom from row 0.
func (p *CompletionPopup) MoveUp() {
	if !p.Active() {
		return
	}
	n := len(p.items)
	p.idx = (p.idx - 1 + n) % n
	p.ensureVisible()
}

// MoveDown moves selection down by one row, wrapping to row 0 from the bottom.
func (p *CompletionPopup) MoveDown() {
	if !p.Active() {
		return
	}
	n := len(p.items)
	p.idx = (p.idx + 1) % n
	p.ensureVisible()
}

// PageUp moves selection up by one visible page, clamping at row 0.
func (p *CompletionPopup) PageUp() {
	if !p.Active() {
		return
	}
	p.idx -= p.windowSize()
	if p.idx < 0 {
		p.idx = 0
	}
	p.ensureVisible()
}

// PageDown moves selection down by one visible page, clamping at the last row.
func (p *CompletionPopup) PageDown() {
	if !p.Active() {
		return
	}
	p.idx += p.windowSize()
	if p.idx >= len(p.items) {
		p.idx = len(p.items) - 1
	}
	p.ensureVisible()
}

// Home jumps to the first candidate.
func (p *CompletionPopup) Home() {
	if !p.Active() {
		return
	}
	p.idx = 0
	p.ensureVisible()
}

// End jumps to the last candidate.
func (p *CompletionPopup) End() {
	if !p.Active() {
		return
	}
	p.idx = len(p.items) - 1
	p.ensureVisible()
}

// ScrollBy scrolls the popup viewport by delta rows (negative up, positive
// down) while keeping the selected row inside the visible window.
func (p *CompletionPopup) ScrollBy(delta int) {
	if !p.Active() || delta == 0 {
		return
	}
	n := len(p.items)
	win := p.windowSize()
	if n <= win {
		p.idx = clampInt(p.idx+delta, 0, n-1)
		p.ensureVisible()
		return
	}
	maxOff := n - win
	p.offset = clampInt(p.offset+delta, 0, maxOff)
	if p.idx < p.offset {
		p.idx = p.offset
	} else if p.idx >= p.offset+win {
		p.idx = p.offset + win - 1
	}
}

// HandleKey processes keyboard navigation and selection when the popup is open
// (TUI-18, TUI-24). Unhandled keys return PopupActionNone so typing continues.
func (p *CompletionPopup) HandleKey(msg tea.KeyMsg) (PopupAction, CompletionItem) {
	if !p.Active() {
		return PopupActionNone, CompletionItem{}
	}
	switch msg.Type {
	case tea.KeyUp, tea.KeyCtrlP:
		p.MoveUp()
		it, _ := p.Selected()
		return PopupActionNavigate, it
	case tea.KeyDown, tea.KeyCtrlN:
		p.MoveDown()
		it, _ := p.Selected()
		return PopupActionNavigate, it
	case tea.KeyPgUp:
		p.PageUp()
		it, _ := p.Selected()
		return PopupActionNavigate, it
	case tea.KeyPgDown:
		p.PageDown()
		it, _ := p.Selected()
		return PopupActionNavigate, it
	case tea.KeyHome:
		p.Home()
		it, _ := p.Selected()
		return PopupActionNavigate, it
	case tea.KeyEnd:
		p.End()
		it, _ := p.Selected()
		return PopupActionNavigate, it
	case tea.KeyEsc:
		p.Dismiss()
		return PopupActionDismiss, CompletionItem{}
	case tea.KeyEnter, tea.KeyTab:
		it, ok := p.Selected()
		if !ok {
			return PopupActionNone, CompletionItem{}
		}
		return PopupActionAccept, it
	}
	return PopupActionNone, CompletionItem{}
}

// HandleMouse performs scroll-wheel and click hit-testing against bounds
// (TUI-24). Clicking a visible item row selects and accepts it; wheel events
// scroll the window; clicking outside dismisses the popup.
func (p *CompletionPopup) HandleMouse(msg tea.MouseMsg, bounds PopupBounds) (PopupAction, CompletionItem) {
	if !p.Active() {
		return PopupActionNone, CompletionItem{}
	}
	inX := msg.X >= bounds.X && msg.X < bounds.X+bounds.Width
	inY := msg.Y >= bounds.Y && msg.Y < bounds.Y+bounds.Height
	inside := inX && inY

	// Wheel scrolling works while the pointer is inside the popup (or anywhere
	// when bounds are zero-sized).
	if msg.Action == tea.MouseActionPress && (msg.Button == tea.MouseButtonWheelUp || msg.Button == tea.MouseButtonWheelDown) {
		if !inside && bounds.Width > 0 && bounds.Height > 0 {
			return PopupActionNone, CompletionItem{}
		}
		if msg.Button == tea.MouseButtonWheelUp {
			p.ScrollBy(-1)
		} else {
			p.ScrollBy(1)
		}
		it, _ := p.Selected()
		return PopupActionNavigate, it
	}

	if msg.Action == tea.MouseActionPress && msg.Button == tea.MouseButtonLeft {
		if !inside {
			p.Dismiss()
			return PopupActionDismiss, CompletionItem{}
		}
		row := msg.Y - (bounds.Y + 1)
		vis := p.VisibleCount()
		if row >= 0 && row < vis {
			target := p.offset + row
			if target >= 0 && target < len(p.items) {
				p.idx = target
				p.ensureVisible()
				return PopupActionAccept, p.items[target]
			}
		}
		return PopupActionNone, CompletionItem{}
	}

	if msg.Action == tea.MouseActionMotion && inside {
		row := msg.Y - (bounds.Y + 1)
		vis := p.VisibleCount()
		if row >= 0 && row < vis {
			target := p.offset + row
			if target >= 0 && target < len(p.items) && target != p.idx {
				p.idx = target
				return PopupActionHover, p.items[target]
			}
		}
	}

	return PopupActionNone, CompletionItem{}
}

// View renders the scrollable popup fitted to width using Unicode chrome.
func (p *CompletionPopup) View(width int, caps theme.Caps, mode theme.Mode) string {
	return p.ViewWithASCII(width, caps, mode, false)
}

// ViewWithASCII renders the scrollable completion popup in the same rounded
// panel grammar as Gravity's pickers, with WCAG-AA light/dark palettes, full
// NO_COLOR support, and explicit kind tags so meaning never depends on colour
// alone (TUI-17, TUI-18, TUI-24).
func (p *CompletionPopup) ViewWithASCII(width int, caps theme.Caps, mode theme.Mode, ascii bool) string {
	if !p.Active() {
		return ""
	}
	if width < 24 {
		width = 80
	}
	resolved := theme.ResolveMode(mode)
	st := theme.NewStylesForMode(caps, resolved)

	title := "completions"
	switch p.token.Kind {
	case TriggerSlash:
		if p.token.AtStart {
			title = "commands and skills"
		} else {
			title = "skills"
		}
	case TriggerFile:
		if p.token.IncludeIgnored {
			title = "files (including ignored)"
		} else {
			title = "files"
		}
	}
	right := SanitizeToastText(p.token.Raw)
	if p.token.Kind == TriggerSlash && p.token.AtStart && p.token.Prefix == "" {
		right = "type to filter"
	}

	vis := p.VisibleCount()
	end := p.offset + vis
	if end > len(p.items) {
		end = len(p.items)
	}

	inner := width - 4
	labelCol := 24
	if width < narrowWidth {
		labelCol = 18
	}
	if labelCol > inner/2 {
		labelCol = maxInt(10, inner/2)
	}

	cursorGlyph := "❯ "
	if ascii {
		cursorGlyph = "> "
	}

	rows := make([]string, 0, end-p.offset)
	for i := p.offset; i < end; i++ {
		it := p.items[i]
		label := SanitizeToastText(it.Label)
		desc := SanitizeToastText(it.Description)
		badge := completionBadge(it.Kind, SanitizeToastText(it.Source))

		meta := badge
		if desc != "" {
			if meta != "" {
				meta += " " + desc
			} else {
				meta = desc
			}
		}

		paddedLabel := pad(label, labelCol)
		if lipgloss.Width(paddedLabel) > labelCol+1 {
			paddedLabel = ansi.Truncate(label, labelCol-1, "…") + " "
		}

		var row string
		if i == p.idx {
			row = st.Accent.Render(cursorGlyph) + st.Strong.Render(paddedLabel) + st.Text.Render(meta)
		} else {
			row = "  " + st.Accent.Render(paddedLabel) + st.Dim.Render(meta)
		}
		rows = append(rows, row)
	}

	bottom := "↑↓/pgup/pgdn · tab/enter accept · esc close"
	if width < narrowWidth {
		bottom = "↑↓ · tab accept · esc close"
	}
	if len(p.items) > vis {
		bottom = fmt.Sprintf("%d/%d · %s", p.idx+1, len(p.items), bottom)
	}
	return renderBox(width, title, right, bottom, rows, st, ascii)
}

func completionBadge(kind CompletionKind, source string) string {
	switch kind {
	case CompletionCommand:
		if source != "" && source != "built-in" {
			return "[cmd:" + source + "]"
		}
		return "[cmd]"
	case CompletionSkill:
		if source != "" && source != "skill" && source != "local" {
			return "[skill:" + source + "]"
		}
		return "[skill]"
	case CompletionDir:
		if source == "ignored" {
			return "[dir:ignored]"
		}
		return "[dir]"
	case CompletionFile:
		if source == "ignored" {
			return "[file:ignored]"
		}
		return "[file]"
	default:
		return ""
	}
}

// renderBox draws Gravity's bordered panel frame identically to Model.boxed
// without touching chrome.go.
func renderBox(width int, title, right, bottom string, body []string, st theme.Styles, ascii bool) string {
	if width < 24 {
		width = 80
	}
	inner := width - 4
	tl, tr, bl, br, hbar, vbar := "╭", "╮", "╰", "╯", "─", "│"
	if ascii {
		tl, tr, bl, br, hbar, vbar = "+", "+", "+", "+", "-", "|"
	}

	t := ""
	if title != "" {
		t = " " + title + " "
	}
	r := ""
	if right != "" {
		r = " " + right + " "
	}
	b := ""
	if bottom != "" {
		b = " " + bottom + " "
	}

	topFill := width - 3 - lipgloss.Width(t) - lipgloss.Width(r) - 1
	if topFill < 1 {
		r = ""
		topFill = width - 3 - lipgloss.Width(t) - 1
	}
	if topFill < 0 {
		t = ansi.Truncate(t, maxInt(0, width-4), "…")
		topFill = maxInt(0, width-3-lipgloss.Width(t)-1)
	}

	border := st.Accent
	out := make([]string, 0, len(body)+2)
	out = append(out,
		border.Render(tl+hbar)+
			st.Accent.Render(t)+
			border.Render(strings.Repeat(hbar, max0(topFill)))+
			st.Dim.Render(r)+
			border.Render(hbar+tr),
	)
	for _, line := range body {
		if lipgloss.Width(line) > inner {
			line = ansi.Truncate(line, inner, "…")
		}
		padW := max0(inner - lipgloss.Width(line))
		out = append(out, border.Render(vbar+" ")+line+strings.Repeat(" ", padW)+border.Render(" "+vbar))
	}

	botFill := width - 2 - lipgloss.Width(b) - 1
	if botFill < 0 {
		b = ansi.Truncate(b, maxInt(0, width-3), "…")
		botFill = max0(width - 2 - lipgloss.Width(b) - 1)
	}
	out = append(out, border.Render(bl+strings.Repeat(hbar, max0(botFill)))+st.Dim.Render(b)+border.Render(hbar+br))
	return strings.Join(out, "\n")
}

// --- <invoked_skills> user-turn formatter (TUI-20, CTX-1, SEC-3) ------------

// FormatInvokedSkillsBlock formats resolved InvokedSkill items into a clean
// `<invoked_skills>` user-turn block without mutating the cached system prompt
// (CTX-1). Every field is neutralised against control characters and framing
// tag angle brackets (SEC-3).
func FormatInvokedSkillsBlock(skills []InvokedSkill) string {
	if len(skills) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("<invoked_skills>\n")
	b.WriteString("The user explicitly invoked these skills for this turn. Read each SKILL.md with view_file and follow its instructions:\n")
	for _, sk := range skills {
		tok := neutraliseInlineField(sk.Token, 120)
		name := neutraliseInlineField(sk.Name, 80)
		ns := neutraliseInlineField(sk.Namespace, 80)
		desc := neutraliseInlineField(sk.Description, 200)
		path := neutraliseInlineField(sk.Path, 300)
		label := name
		if ns != "" {
			label = ns + ":" + name
		}
		if tok == "" {
			tok = "/" + label
		}
		switch {
		case desc != "" && path != "":
			fmt.Fprintf(&b, "- %s (%s) — %s [%s]\n", tok, label, desc, path)
		case path != "":
			fmt.Fprintf(&b, "- %s (%s) [%s]\n", tok, label, path)
		case desc != "":
			fmt.Fprintf(&b, "- %s (%s) — %s\n", tok, label, desc)
		default:
			fmt.Fprintf(&b, "- %s (%s)\n", tok, label)
		}
	}
	b.WriteString("</invoked_skills>")
	return b.String()
}

// AttachInvokedSkills prepends a `<invoked_skills>` user-turn block to prompt
// when skills is non-empty, preserving the byte-stable system prefix (CTX-1).
func AttachInvokedSkills(prompt string, skills []InvokedSkill) string {
	block := FormatInvokedSkillsBlock(skills)
	if block == "" {
		return prompt
	}
	return block + "\n\n" + prompt
}

func neutraliseInlineField(s string, maxBytes int) string {
	var b strings.Builder
	lastSpace := false
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			if !lastSpace {
				b.WriteByte(' ')
				lastSpace = true
			}
		case r == '<' || r == '>':
			// drop framing-tag delimiters
		case !unicode.IsPrint(r):
			// drop control, format, and Unicode separator runes
		default:
			b.WriteRune(r)
			lastSpace = false
		}
		if b.Len() >= maxBytes {
			break
		}
	}
	return strings.TrimSpace(b.String())
}

// --- @file / @dir mention extraction & bounded redacted attachments (TUI-21) -

const (
	// DefaultAttachmentFileBytes bounds a single attached @file's rendered text.
	DefaultAttachmentFileBytes = 32 << 10 // 32 KiB
	// DefaultAttachmentTotalBytes bounds the total size of all @file blocks per turn.
	DefaultAttachmentTotalBytes = 64 << 10 // 64 KiB
	// maxDirAttachmentEntries caps entries rendered for an @dir mention.
	maxDirAttachmentEntries = 200
)

// FileMention is one `@path` or `@@path` reference parsed from a prompt.
type FileMention struct {
	Raw            string // raw token as written (e.g. "@internal/tui/app.go")
	Path           string // workspace-relative or candidate path without leading "@" / "@@"
	IncludeIgnored bool   // true when written with "@@"
}

// FileAttachmentResult describes the outcome of attaching one FileMention.
type FileAttachmentResult struct {
	Path      string
	Kind      string // "file", "dir", "binary", "skipped"
	Bytes     int
	Truncated bool
	Redacted  bool
	Err       error
}

// ExtractFileMentions parses every `@path` and `@@path` mention at start-of-input
// or after whitespace, ignoring email addresses and deduplicating in order.
func ExtractFileMentions(prompt string) []FileMention {
	if prompt == "" {
		return nil
	}
	runes := []rune(prompt)
	n := len(runes)
	seen := map[string]bool{}
	var out []FileMention

	for i := 0; i < n; i++ {
		if runes[i] != '@' {
			continue
		}
		if i > 0 && !unicode.IsSpace(runes[i-1]) {
			continue
		}
		j := i + 1
		for j < n && !unicode.IsSpace(runes[j]) {
			j++
		}
		raw := string(runes[i:j])
		trimmed := strings.TrimRight(raw, ",;:!?)]}\"'")
		// Trim trailing sentence period unless the path itself ends in a dot segment.
		for strings.HasSuffix(trimmed, ".") && !strings.HasSuffix(trimmed, "..") && trimmed != "@." && trimmed != "@@." {
			trimmed = strings.TrimSuffix(trimmed, ".")
		}
		includeIgnored := false
		p := ""
		if strings.HasPrefix(trimmed, "@@") {
			includeIgnored = true
			p = trimmed[2:]
		} else if strings.HasPrefix(trimmed, "@") {
			p = trimmed[1:]
		}
		if p == "" || strings.HasPrefix(p, "@") {
			continue
		}
		cleanKey := filepath.ToSlash(filepath.Clean(p))
		if seen[cleanKey] {
			continue
		}
		seen[cleanKey] = true
		out = append(out, FileMention{
			Raw:            trimmed,
			Path:           p,
			IncludeIgnored: includeIgnored,
		})
	}
	return out
}

// FormatFileAttachments resolves each mention through ws.Resolve (refusing any
// path or symlink outside the workspace with PATH_OUTSIDE_WORKSPACE), enforces
// sandbox.ReadDenied, redacts secret files and secret patterns via internal/workspace
// and internal/redact, enforces per-file and total byte ceilings, and frames
// the output with untrusted.Wrap so file contents cannot forge prompt framing
// tags (TUI-21, WS-2, WS-3, WS-5, WS-6, SEC-2, SEC-3).
func FormatFileAttachments(
	ws *workspace.Workspace,
	redactor *redact.Redactor,
	mentions []FileMention,
	home string,
	maxFileBytes, maxTotalBytes int,
) (string, []FileAttachmentResult, error) {
	if len(mentions) == 0 {
		return "", nil, nil
	}
	if ws == nil {
		return "", nil, fmt.Errorf("workspace is required to resolve @file mentions")
	}
	if redactor == nil {
		redactor = redact.New()
	}
	if maxFileBytes <= 0 {
		maxFileBytes = DefaultAttachmentFileBytes
	}
	if maxTotalBytes <= 0 {
		maxTotalBytes = DefaultAttachmentTotalBytes
	}
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	realHome := ""
	if home != "" {
		h := home
		if abs, err := filepath.Abs(h); err == nil {
			h = abs
		}
		if resolved, err := filepath.EvalSymlinks(h); err == nil {
			realHome = resolved
		} else {
			realHome = h
		}
	}

	var sections []string
	results := make([]FileAttachmentResult, 0, len(mentions))
	remaining := maxTotalBytes

	for _, m := range mentions {
		realPath, err := ws.Resolve(m.Path)
		if err != nil {
			results = append(results, FileAttachmentResult{Path: m.Path, Kind: "skipped", Err: err})
			return "", results, err
		}
		if (home != "" && sandbox.ReadDenied(realPath, home)) ||
			(realHome != "" && sandbox.ReadDenied(realPath, realHome)) {
			denyErr := fmt.Errorf("reading %s is denied by sandbox read policy", m.Path)
			results = append(results, FileAttachmentResult{Path: m.Path, Kind: "skipped", Err: denyErr})
			return "", results, denyErr
		}

		fi, err := os.Stat(realPath)
		if err != nil {
			results = append(results, FileAttachmentResult{Path: m.Path, Kind: "skipped", Err: err})
			return "", results, err
		}

		relDisplay := m.Path
		if rel, rerr := filepath.Rel(ws.Root, realPath); rerr == nil {
			relDisplay = filepath.ToSlash(rel)
		}
		safeRel := neutraliseInlineField(relDisplay, 260)

		if remaining <= 0 {
			results = append(results, FileAttachmentResult{
				Path:      relDisplay,
				Kind:      "skipped",
				Truncated: true,
			})
			sections = append(sections, fmt.Sprintf("[attachment %s omitted: total attachment budget of %d bytes reached]", safeRel, maxTotalBytes))
			continue
		}

		if fi.IsDir() {
			body, truncated, derr := renderDirAttachment(ws.Root, realPath, m.IncludeIgnored, minInt(maxFileBytes, remaining))
			if derr != nil {
				results = append(results, FileAttachmentResult{Path: relDisplay, Kind: "dir", Err: derr})
				return "", results, derr
			}
			redactedBody := redactor.Redact(body)
			wasRedacted := redactedBody != body
			section := fmt.Sprintf("--- @%s/ (directory) ---\n%s", safeRel, redactedBody)
			remaining -= len(section)
			sections = append(sections, section)
			results = append(results, FileAttachmentResult{
				Path:      relDisplay,
				Kind:      "dir",
				Bytes:     len(redactedBody),
				Truncated: truncated,
				Redacted:  wasRedacted,
			})
			continue
		}

		fv, err := ws.View(m.Path)
		if err != nil {
			results = append(results, FileAttachmentResult{Path: relDisplay, Kind: "file", Err: err})
			return "", results, err
		}
		if fv.Binary {
			note := fmt.Sprintf("--- @%s (binary, %d bytes; not shown as text) ---", safeRel, fv.Size)
			remaining -= len(note)
			sections = append(sections, note)
			results = append(results, FileAttachmentResult{
				Path:  relDisplay,
				Kind:  "binary",
				Bytes: 0,
			})
			continue
		}

		var rawText string
		truncated := fv.Truncated
		if fv.Truncated {
			rawText = fv.Head + "\n... [file truncated; showing head and tail] ...\n" + fv.Tail
		} else {
			rawText = fv.Content
		}

		wasRedacted := false
		if workspace.IsSecretFile(realPath) {
			rawText = workspace.RedactSecretFile(realPath, rawText)
			wasRedacted = true
		}
		scrubbed := redactor.Redact(rawText)
		if scrubbed != rawText {
			wasRedacted = true
		}

		capBytes := minInt(maxFileBytes, remaining)
		if len(scrubbed) > capBytes {
			scrubbed = truncateUTF8(scrubbed, capBytes) + "\n... [attachment truncated to stay within context budget]"
			truncated = true
		}

		header := fmt.Sprintf("--- @%s (%d bytes) ---", safeRel, fv.Size)
		section := header + "\n" + scrubbed
		remaining -= len(section)
		sections = append(sections, section)
		results = append(results, FileAttachmentResult{
			Path:      relDisplay,
			Kind:      "file",
			Bytes:     len(scrubbed),
			Truncated: truncated,
			Redacted:  wasRedacted,
		})
	}

	if len(sections) == 0 {
		return "", results, nil
	}
	wrapped, err := untrusted.Wrap("untrusted_context", strings.Join(sections, "\n\n"))
	if err != nil {
		return "", results, err
	}
	return wrapped, results, nil
}

func renderDirAttachment(wsRoot, dirAbs string, includeIgnored bool, maxBytes int) (string, bool, error) {
	entries, err := os.ReadDir(dirAbs)
	if err != nil {
		return "", false, err
	}
	var ign *workspace.Ignorer
	if !includeIgnored {
		ign = loadWorkspaceIgnorer(wsRoot)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if name == ".git" {
			continue
		}
		if ign != nil {
			rel, rerr := filepath.Rel(wsRoot, filepath.Join(dirAbs, name))
			if rerr == nil && ign.Match(filepath.ToSlash(rel), e.IsDir()) {
				continue
			}
		}
		if e.IsDir() {
			name += "/"
		}
		names = append(names, name)
	}
	sort.Strings(names)
	total := len(names)
	truncated := false
	if total > maxDirAttachmentEntries {
		names = names[:maxDirAttachmentEntries]
		truncated = true
	}
	out := strings.Join(names, "\n")
	if truncated {
		out += fmt.Sprintf("\n... (%d more entries omitted)", total-maxDirAttachmentEntries)
	}
	if len(out) > maxBytes {
		out = truncateUTF8(out, maxBytes) + "\n... [directory listing truncated]"
		truncated = true
	}
	return out, truncated, nil
}

func loadWorkspaceIgnorer(root string) *workspace.Ignorer {
	lines := []string{".git/"}
	for _, fname := range []string{".gitignore", ".gravityignore"} {
		data, err := os.ReadFile(filepath.Join(root, fname))
		if err != nil {
			continue
		}
		lines = append(lines, strings.Split(string(data), "\n")...)
	}
	return workspace.NewIgnorer(lines...)
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	// Step back to a valid UTF-8 rune boundary.
	cut := maxBytes
	for cut > 0 && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut]
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
