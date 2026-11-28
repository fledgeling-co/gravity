package tui

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/fledgeling-co/gravity/internal/theme"
)

// Vim modal editing layer for the composer (TUI-32, ui.key_mode=default|vim).
//
// Operates directly over Bubble Tea's textarea.Model with NORMAL, INSERT,
// VISUAL, and VISUAL_LINE modes, counts, motions, operators, registers, and a
// multi-step undo/redo stack. Esc cooperates cleanly with the host model:
//   - INSERT / VISUAL / VISUAL_LINE -> NORMAL consumes Esc.
//   - Pending operator/count/find in NORMAL cancels the sequence and consumes Esc.
//   - Idle NORMAL bubbles Esc out (Consumed=false) so Gravity's turn-interrupt
//     and double-Esc clear-input continue to work unmodified.

// VimMode is the active modal editing state when Vim mode is enabled.
type VimMode string

const (
	VimModeNormal     VimMode = "NORMAL"
	VimModeInsert     VimMode = "INSERT"
	VimModeVisual     VimMode = "VISUAL"
	VimModeVisualLine VimMode = "VISUAL LINE"
)

const (
	maxVimCount = 10000
	maxVimUndo  = 200
)

type vimSnapshot struct {
	text   string
	cursor int
}

type vimFindKind int

const (
	vimFindNone vimFindKind = iota
	vimFindForward
	vimFindTillForward
	vimFindBackward
	vimFindTillBackward
)

// VimKeyResult reports how VimController handled a key event.
type VimKeyResult struct {
	Consumed bool // true when Vim handled the key; false lets host handle it
	PassToTA bool // true in INSERT mode when the key should proceed to textarea
}

// VimController is the modal Vim state machine for the TUI composer (TUI-32).
type VimController struct {
	enabled bool
	mode    VimMode

	// Pending operator / count / multi-key command state.
	count       int
	hasCount    bool
	pendingOp   rune // 'd', 'c', 'y', or 0
	opCount     int
	pendingG    bool
	pendingFind vimFindKind

	// Last f/t/F/T search for ';' and ',' repeat.
	lastFindKind vimFindKind
	lastFindChar rune

	// Visual selection anchor (rune offset in buffer).
	visualAnchor int

	// Unnamed yank/delete register.
	regText     string
	regLinewise bool

	// Multi-step undo / redo stacks.
	undoStack     []vimSnapshot
	redoStack     []vimSnapshot
	insertEntry   *vimSnapshot
	insertChanged bool
}

// NewVimController constructs a VimController. When enabled is true it starts
// in INSERT mode so users can type immediately and press Esc for NORMAL mode.
func NewVimController(enabled bool) *VimController {
	return &VimController{
		enabled: enabled,
		mode:    VimModeInsert,
	}
}

// Enabled reports whether Vim modal keybindings are active.
func (v *VimController) Enabled() bool { return v != nil && v.enabled }

// SetEnabled toggles Vim modal editing and resets any pending sequence.
func (v *VimController) SetEnabled(on bool) {
	if v == nil {
		return
	}
	v.enabled = on
	v.clearPending()
	v.insertEntry = nil
	v.insertChanged = false
	if on {
		v.mode = VimModeInsert
	}
}

// KeyMode returns the config value ("vim" or "default") matching ui.key_mode.
func (v *VimController) KeyMode() string {
	if v.Enabled() {
		return "vim"
	}
	return "default"
}

// Mode returns the current Vim mode (or "" when disabled).
func (v *VimController) Mode() VimMode {
	if !v.Enabled() {
		return ""
	}
	return v.mode
}

// SetMode switches explicitly to mode (useful for tests or host hooks).
func (v *VimController) SetMode(mode VimMode) {
	if v == nil {
		return
	}
	v.clearPending()
	v.mode = mode
}

// ResetForNewPrompt resets transient edit state between submitted prompts while
// keeping the user's enabled preference and register intact.
func (v *VimController) ResetForNewPrompt() {
	if v == nil {
		return
	}
	v.clearPending()
	v.undoStack = nil
	v.redoStack = nil
	v.insertEntry = nil
	v.insertChanged = false
	if v.enabled {
		v.mode = VimModeInsert
	}
}

// Register returns the unnamed register contents and whether it is linewise.
func (v *VimController) Register() (string, bool) {
	if v == nil {
		return "", false
	}
	return v.regText, v.regLinewise
}

// SelectionRange returns the inclusive-start, exclusive-end rune offsets of the
// active visual selection, or ok=false outside VISUAL/VISUAL_LINE mode.
func (v *VimController) SelectionRange(val string, cursor int) (start, end int, ok bool) {
	if !v.Enabled() || (v.mode != VimModeVisual && v.mode != VimModeVisualLine) {
		return 0, 0, false
	}
	runes := []rune(val)
	if len(runes) == 0 {
		return 0, 0, false
	}
	if v.mode == VimModeVisualLine {
		lines := splitRuneLines(runes)
		a := clampInt(v.visualAnchor, 0, len(runes))
		b := clampInt(cursor, 0, len(runes))
		if a > b {
			a, b = b, a
		}
		r1, _ := posToRowCol(runes, a)
		r2, _ := posToRowCol(runes, b)
		s := rowColToPos(lines, r1, 0)
		e := rowColToPos(lines, r2, len(lines[r2]))
		if r2 < len(lines)-1 {
			e++ // include trailing newline of last selected line
		}
		return s, e, true
	}
	a := clampInt(v.visualAnchor, 0, len(runes)-1)
	b := clampInt(cursor, 0, len(runes)-1)
	if a > b {
		a, b = b, a
	}
	return a, b + 1, true
}

// ParseVimCommand parses `/vim [on|off|toggle]` arguments (TUI-32) and returns
// the resulting enabled state, ui.key_mode value, and status note.
func ParseVimCommand(arg string, currentEnabled bool) (nextEnabled bool, keyMode string, note string, err error) {
	tok := strings.ToLower(strings.TrimSpace(arg))
	switch tok {
	case "", "toggle":
		nextEnabled = !currentEnabled
	case "on", "true", "enable", "enabled", "vim":
		nextEnabled = true
	case "off", "false", "disable", "disabled", "default":
		nextEnabled = false
	default:
		return currentEnabled, "", "", fmt.Errorf("unknown /vim argument %q — use on, off, or toggle", arg)
	}
	if nextEnabled {
		return true, "vim", "vim mode enabled (press esc for NORMAL mode)", nil
	}
	return false, "default", "vim mode disabled (default keybindings active)", nil
}

// ApplyCommand executes `/vim [on|off|toggle]` directly against v.
func (v *VimController) ApplyCommand(arg string) (keyMode, note string, err error) {
	next, km, n, err := ParseVimCommand(arg, v.Enabled())
	if err != nil {
		return v.KeyMode(), "", err
	}
	v.SetEnabled(next)
	return km, n, nil
}

// BadgeText returns the plain-text mode indicator (including pending count or
// operator), or "" when Vim mode is disabled.
func (v *VimController) BadgeText() string {
	if !v.Enabled() {
		return ""
	}
	base := string(v.mode)
	pend := v.pendingDisplay()
	if pend != "" {
		return base + " " + pend
	}
	return base
}

// Badge renders the WCAG-AA light/dark or NO_COLOR mode badge (TUI-17, TUI-18,
// TUI-32). Under NO_COLOR it emits plain bracketed text with zero ANSI escapes.
func (v *VimController) Badge(caps theme.Caps, mode theme.Mode) string {
	text := v.BadgeText()
	if text == "" {
		return ""
	}
	if caps.NoColor {
		return "[" + text + "]"
	}
	resolved := theme.ResolveMode(mode)
	c := vimModeColor(v.mode, resolved)
	return lipgloss.NewStyle().Foreground(c.Lip()).Bold(true).Render(text)
}

func vimModeColor(vm VimMode, mode theme.Mode) theme.Color {
	if mode == theme.ModeLight {
		switch vm {
		case VimModeInsert:
			return theme.LightOK
		case VimModeVisual, VimModeVisualLine:
			return theme.LightWarn
		default:
			return theme.LightAccent
		}
	}
	switch vm {
	case VimModeInsert:
		return theme.OK
	case VimModeVisual, VimModeVisualLine:
		return theme.Warn
	default:
		return theme.Accent
	}
}

func (v *VimController) pendingDisplay() string {
	var b strings.Builder
	if v.opCount > 0 {
		fmt.Fprintf(&b, "%d", v.opCount)
	}
	if v.pendingOp != 0 {
		b.WriteRune(v.pendingOp)
	}
	if v.hasCount {
		fmt.Fprintf(&b, "%d", v.count)
	}
	if v.pendingG {
		b.WriteByte('g')
	}
	switch v.pendingFind {
	case vimFindForward:
		b.WriteByte('f')
	case vimFindTillForward:
		b.WriteByte('t')
	case vimFindBackward:
		b.WriteByte('F')
	case vimFindTillBackward:
		b.WriteByte('T')
	}
	return b.String()
}

func (v *VimController) hasPending() bool {
	return v.hasCount || v.pendingOp != 0 || v.pendingG || v.pendingFind != vimFindNone
}

func (v *VimController) clearPending() {
	v.count = 0
	v.hasCount = false
	v.pendingOp = 0
	v.opCount = 0
	v.pendingG = false
	v.pendingFind = vimFindNone
}

// HandleKey processes a Bubble Tea key event against ta (TUI-32).
func (v *VimController) HandleKey(msg tea.KeyMsg, ta *textarea.Model) VimKeyResult {
	if !v.Enabled() || ta == nil {
		return VimKeyResult{Consumed: false}
	}

	switch v.mode {
	case VimModeInsert:
		return v.handleInsertKey(msg, ta)
	case VimModeVisual, VimModeVisualLine:
		return v.handleVisualKey(msg, ta)
	default:
		return v.handleNormalKey(msg, ta)
	}
}

func (v *VimController) handleInsertKey(msg tea.KeyMsg, ta *textarea.Model) VimKeyResult {
	if msg.Type == tea.KeyEsc {
		// Commit insert session as one undoable edit if text changed.
		curText := ta.Value()
		if v.insertEntry != nil && curText != v.insertEntry.text {
			v.pushUndo(*v.insertEntry)
		}
		v.insertEntry = nil
		v.insertChanged = false

		// Vim moves cursor one column left when leaving INSERT if col > 0.
		pos := taCursorRune(*ta)
		runes := []rune(curText)
		lines := splitRuneLines(runes)
		row, col := posToRowCol(runes, pos)
		if col > 0 {
			col--
		}
		col = clampNormalCol(len(lines[row]), col)
		taSetValueAndCursor(ta, curText, rowColToPos(lines, row, col))
		v.mode = VimModeNormal
		v.clearPending()
		return VimKeyResult{Consumed: true}
	}

	// Host-level control keys bubble out cleanly in INSERT mode.
	switch msg.Type {
	case tea.KeyEnter, tea.KeyCtrlC, tea.KeyShiftTab, tea.KeyTab, tea.KeyCtrlR, tea.KeyCtrlG, tea.KeyCtrlO:
		return VimKeyResult{Consumed: false}
	}

	// Capture undo baseline before first edit in this INSERT session.
	if v.insertEntry == nil {
		snap := vimSnapshot{text: ta.Value(), cursor: taCursorRune(*ta)}
		v.insertEntry = &snap
	}
	v.insertChanged = true
	return VimKeyResult{Consumed: false, PassToTA: true}
}

func (v *VimController) enterInsert(ta *textarea.Model, targetPos int) {
	v.enterInsertWithSnapshot(ta, targetPos, vimSnapshot{text: ta.Value(), cursor: taCursorRune(*ta)})
}

func (v *VimController) enterInsertWithSnapshot(ta *textarea.Model, targetPos int, base vimSnapshot) {
	snap := base
	v.insertEntry = &snap
	v.insertChanged = false
	v.clearPending()
	v.mode = VimModeInsert
	taSetValueAndCursor(ta, ta.Value(), targetPos)
}

func (v *VimController) handleNormalKey(msg tea.KeyMsg, ta *textarea.Model) VimKeyResult {
	// Esc cancels any pending operator/count/find; otherwise bubbles out to host
	// for Gravity's turn-interrupt / double-Esc behaviors.
	if msg.Type == tea.KeyEsc {
		if v.hasPending() {
			v.clearPending()
			return VimKeyResult{Consumed: true}
		}
		return VimKeyResult{Consumed: false}
	}

	// Redo: Ctrl+R in NORMAL mode.
	if msg.Type == tea.KeyCtrlR {
		n := v.takeCount()
		v.clearPending()
		for i := 0; i < n; i++ {
			v.redo(ta)
		}
		return VimKeyResult{Consumed: true}
	}

	// Host-owned keys bubble out cleanly in NORMAL mode when no pending sequence.
	switch msg.Type {
	case tea.KeyCtrlC, tea.KeyShiftTab, tea.KeyTab, tea.KeyCtrlO, tea.KeyCtrlG:
		v.clearPending()
		return VimKeyResult{Consumed: false}
	case tea.KeyEnter:
		v.clearPending()
		return VimKeyResult{Consumed: false}
	case tea.KeyLeft:
		return v.execMotion('h', false, 0, ta)
	case tea.KeyRight:
		return v.execMotion('l', false, 0, ta)
	case tea.KeyDown:
		return v.execMotion('j', false, 0, ta)
	case tea.KeyUp:
		return v.execMotion('k', false, 0, ta)
	}

	if msg.Type == tea.KeySpace {
		return v.execMotion('l', false, 0, ta)
	}
	if msg.Type != tea.KeyRunes || len(msg.Runes) != 1 || msg.Paste {
		return VimKeyResult{Consumed: true}
	}

	ch := msg.Runes[0]

	// 1. Completing pending f/t/F/T character search.
	if v.pendingFind != vimFindNone {
		fk := v.pendingFind
		v.pendingFind = vimFindNone
		v.lastFindKind = fk
		v.lastFindChar = ch
		return v.execFind(fk, ch, ta)
	}

	// 2. Completing pending 'g' prefix (`gg`).
	if v.pendingG {
		v.pendingG = false
		if ch == 'g' {
			return v.execMotion('g', true, 0, ta)
		}
		v.clearPending()
		return VimKeyResult{Consumed: true}
	}

	// 3. Count digits (1-9 always; 0 only when already accumulating count).
	if (ch >= '1' && ch <= '9') || (ch == '0' && v.hasCount) {
		v.count = v.count*10 + int(ch-'0')
		if v.count > maxVimCount {
			v.count = maxVimCount
		}
		v.hasCount = true
		return VimKeyResult{Consumed: true}
	}

	// 4. Doubled linewise operators: dd, cc, yy.
	if v.pendingOp != 0 && ch == v.pendingOp {
		op := v.pendingOp
		n := v.effectiveCount()
		v.clearPending()
		v.applyLinewiseOp(op, n, ta)
		return VimKeyResult{Consumed: true}
	}

	// 5. Motions (standalone or completing pending operator d/c/y).
	switch ch {
	case 'h', 'j', 'k', 'l', 'w', 'b', 'e', '0', '^', '$', 'G':
		return v.execMotion(ch, false, 0, ta)
	case 'g':
		v.pendingG = true
		return VimKeyResult{Consumed: true}
	case 'f':
		v.pendingFind = vimFindForward
		return VimKeyResult{Consumed: true}
	case 't':
		v.pendingFind = vimFindTillForward
		return VimKeyResult{Consumed: true}
	case 'F':
		v.pendingFind = vimFindBackward
		return VimKeyResult{Consumed: true}
	case 'T':
		v.pendingFind = vimFindTillBackward
		return VimKeyResult{Consumed: true}
	case ';':
		if v.lastFindKind != vimFindNone {
			return v.execFind(v.lastFindKind, v.lastFindChar, ta)
		}
		v.clearPending()
		return VimKeyResult{Consumed: true}
	case ',':
		if v.lastFindKind != vimFindNone {
			return v.execFind(invertFindKind(v.lastFindKind), v.lastFindChar, ta)
		}
		v.clearPending()
		return VimKeyResult{Consumed: true}
	}

	// If an operator was pending and the next key wasn't a valid motion, cancel.
	if v.pendingOp != 0 {
		v.clearPending()
		return VimKeyResult{Consumed: true}
	}

	// 6. Start an operator: d, c, y.
	switch ch {
	case 'd', 'c', 'y':
		v.pendingOp = ch
		if v.hasCount {
			v.opCount = v.count
			v.count = 0
			v.hasCount = false
		}
		return VimKeyResult{Consumed: true}
	}

	// 7. Single-key normal-mode commands.
	n := v.takeCount()
	v.clearPending()
	switch ch {
	case 'i':
		v.enterInsert(ta, taCursorRune(*ta))
	case 'I':
		runes := []rune(ta.Value())
		lines := splitRuneLines(runes)
		row, _ := posToRowCol(runes, taCursorRune(*ta))
		col := firstNonBlankCol(lines[row])
		v.enterInsert(ta, rowColToPos(lines, row, col))
	case 'a':
		runes := []rune(ta.Value())
		lines := splitRuneLines(runes)
		row, col := posToRowCol(runes, taCursorRune(*ta))
		if len(lines[row]) > 0 && col < len(lines[row]) {
			col++
		}
		v.enterInsert(ta, rowColToPos(lines, row, col))
	case 'A':
		runes := []rune(ta.Value())
		lines := splitRuneLines(runes)
		row, _ := posToRowCol(runes, taCursorRune(*ta))
		v.enterInsert(ta, rowColToPos(lines, row, len(lines[row])))
	case 'o':
		v.openLine(ta, true)
	case 'O':
		v.openLine(ta, false)
	case 'x':
		v.deleteChars(ta, n, false)
	case 'X':
		v.deleteChars(ta, n, true)
	case 'D':
		v.pendingOp = 'd'
		return v.execMotion('$', false, 0, ta)
	case 'C':
		v.pendingOp = 'c'
		return v.execMotion('$', false, 0, ta)
	case 'p':
		v.paste(ta, false, n)
	case 'P':
		v.paste(ta, true, n)
	case 'u':
		for i := 0; i < n; i++ {
			v.undo(ta)
		}
	case 'v':
		v.visualAnchor = taCursorRune(*ta)
		v.mode = VimModeVisual
	case 'V':
		v.visualAnchor = taCursorRune(*ta)
		v.mode = VimModeVisualLine
	}
	return VimKeyResult{Consumed: true}
}

func (v *VimController) handleVisualKey(msg tea.KeyMsg, ta *textarea.Model) VimKeyResult {
	if msg.Type == tea.KeyEsc {
		v.clearPending()
		v.mode = VimModeNormal
		return VimKeyResult{Consumed: true}
	}
	switch msg.Type {
	case tea.KeyCtrlC:
		v.clearPending()
		v.mode = VimModeNormal
		return VimKeyResult{Consumed: false}
	case tea.KeyLeft:
		return v.execMotion('h', false, 0, ta)
	case tea.KeyRight:
		return v.execMotion('l', false, 0, ta)
	case tea.KeyDown:
		return v.execMotion('j', false, 0, ta)
	case tea.KeyUp:
		return v.execMotion('k', false, 0, ta)
	}
	if msg.Type != tea.KeyRunes || len(msg.Runes) != 1 || msg.Paste {
		return VimKeyResult{Consumed: true}
	}
	ch := msg.Runes[0]

	if v.pendingFind != vimFindNone {
		fk := v.pendingFind
		v.pendingFind = vimFindNone
		v.lastFindKind = fk
		v.lastFindChar = ch
		return v.execFind(fk, ch, ta)
	}
	if v.pendingG {
		v.pendingG = false
		if ch == 'g' {
			return v.execMotion('g', true, 0, ta)
		}
		v.clearPending()
		return VimKeyResult{Consumed: true}
	}
	if (ch >= '1' && ch <= '9') || (ch == '0' && v.hasCount) {
		v.count = v.count*10 + int(ch-'0')
		if v.count > maxVimCount {
			v.count = maxVimCount
		}
		v.hasCount = true
		return VimKeyResult{Consumed: true}
	}

	switch ch {
	case 'h', 'j', 'k', 'l', 'w', 'b', 'e', '0', '^', '$', 'G':
		return v.execMotion(ch, false, 0, ta)
	case 'g':
		v.pendingG = true
		return VimKeyResult{Consumed: true}
	case 'f':
		v.pendingFind = vimFindForward
		return VimKeyResult{Consumed: true}
	case 't':
		v.pendingFind = vimFindTillForward
		return VimKeyResult{Consumed: true}
	case 'F':
		v.pendingFind = vimFindBackward
		return VimKeyResult{Consumed: true}
	case 'T':
		v.pendingFind = vimFindTillBackward
		return VimKeyResult{Consumed: true}
	case ';':
		if v.lastFindKind != vimFindNone {
			return v.execFind(v.lastFindKind, v.lastFindChar, ta)
		}
		return VimKeyResult{Consumed: true}
	case ',':
		if v.lastFindKind != vimFindNone {
			return v.execFind(invertFindKind(v.lastFindKind), v.lastFindChar, ta)
		}
		return VimKeyResult{Consumed: true}
	case 'v':
		v.clearPending()
		if v.mode == VimModeVisual {
			v.mode = VimModeNormal
		} else {
			v.mode = VimModeVisual
		}
		return VimKeyResult{Consumed: true}
	case 'V':
		v.clearPending()
		if v.mode == VimModeVisualLine {
			v.mode = VimModeNormal
		} else {
			v.mode = VimModeVisualLine
		}
		return VimKeyResult{Consumed: true}
	case 'd', 'x', 'c', 's', 'y':
		v.applyVisualOp(ch, ta)
		return VimKeyResult{Consumed: true}
	}
	return VimKeyResult{Consumed: true}
}

// --- Motion & operator execution --------------------------------------------

func (v *VimController) takeCount() int {
	if !v.hasCount || v.count <= 0 {
		return 1
	}
	return v.count
}

func (v *VimController) effectiveCount() int {
	a := v.opCount
	if a <= 0 {
		a = 1
	}
	b := v.count
	if !v.hasCount || b <= 0 {
		b = 1
	}
	tot := a * b
	if tot > maxVimCount {
		return maxVimCount
	}
	return tot
}

func (v *VimController) execMotion(motion rune, isGG bool, _ rune, ta *textarea.Model) VimKeyResult {
	explicitCount := v.hasCount || v.opCount > 0
	n := v.effectiveCount()
	op := v.pendingOp
	v.clearPending()

	val := ta.Value()
	runes := []rune(val)
	cur := taCursorRune(*ta)

	target, inclusive, linewise := computeMotion(runes, cur, motion, isGG, n, explicitCount, op)

	if op != 0 && v.mode == VimModeNormal {
		v.applyMotionOp(op, runes, cur, target, inclusive, linewise, ta)
		return VimKeyResult{Consumed: true}
	}

	// Pure cursor movement in NORMAL or VISUAL mode.
	lines := splitRuneLines(runes)
	row, col := posToRowCol(runes, target)
	col = clampNormalCol(len(lines[row]), col)
	taSetValueAndCursor(ta, val, rowColToPos(lines, row, col))
	return VimKeyResult{Consumed: true}
}

func (v *VimController) execFind(fk vimFindKind, ch rune, ta *textarea.Model) VimKeyResult {
	n := v.effectiveCount()
	op := v.pendingOp
	v.clearPending()

	val := ta.Value()
	runes := []rune(val)
	cur := taCursorRune(*ta)

	target, found := computeFindMotion(runes, cur, fk, ch, n)
	if !found {
		return VimKeyResult{Consumed: true}
	}
	if op != 0 && v.mode == VimModeNormal {
		inclusive := (fk == vimFindForward || fk == vimFindTillForward)
		v.applyMotionOp(op, runes, cur, target, inclusive, false, ta)
		return VimKeyResult{Consumed: true}
	}
	taSetValueAndCursor(ta, val, target)
	return VimKeyResult{Consumed: true}
}

func computeMotion(runes []rune, cur int, motion rune, isGG bool, count int, explicitCount bool, op rune) (target int, inclusive, linewise bool) {
	if len(runes) == 0 {
		return 0, false, false
	}
	cur = clampInt(cur, 0, len(runes)-1)
	lines := splitRuneLines(runes)
	row, col := posToRowCol(runes, cur)

	switch {
	case isGG:
		targetRow := 0
		if explicitCount {
			targetRow = clampInt(count-1, 0, len(lines)-1)
		}
		return rowColToPos(lines, targetRow, firstNonBlankCol(lines[targetRow])), false, true

	case motion == 'G':
		targetRow := len(lines) - 1
		if explicitCount {
			targetRow = clampInt(count-1, 0, len(lines)-1)
		}
		return rowColToPos(lines, targetRow, firstNonBlankCol(lines[targetRow])), false, true

	case motion == 'h':
		nc := clampInt(col-count, 0, maxInt(0, len(lines[row])-1))
		return rowColToPos(lines, row, nc), false, false

	case motion == 'l':
		maxC := maxInt(0, len(lines[row])-1)
		if op != 0 {
			// dl deletes count characters forward including cursor.
			nc := clampInt(col+count, 0, len(lines[row]))
			return rowColToPos(lines, row, nc), false, false
		}
		nc := clampInt(col+count, 0, maxC)
		return rowColToPos(lines, row, nc), false, false

	case motion == 'j':
		nr := clampInt(row+count, 0, len(lines)-1)
		nc := clampNormalCol(len(lines[nr]), col)
		return rowColToPos(lines, nr, nc), false, true

	case motion == 'k':
		nr := clampInt(row-count, 0, len(lines)-1)
		nc := clampNormalCol(len(lines[nr]), col)
		return rowColToPos(lines, nr, nc), false, true

	case motion == '0':
		return rowColToPos(lines, row, 0), false, false

	case motion == '^':
		return rowColToPos(lines, row, firstNonBlankCol(lines[row])), false, false

	case motion == '$':
		if len(lines[row]) == 0 {
			return rowColToPos(lines, row, 0), false, false
		}
		return rowColToPos(lines, row, len(lines[row])-1), true, false

	case motion == 'w':
		if op == 'c' {
			// Vim special-case: cw stays within the current word (or whitespace
			// run) instead of eating trailing spaces or jumping into the next
			// word when already at word-end / on a single-char word.
			return changeWordEnd(runes, cur, count)
		}
		pos := cur
		for i := 0; i < count; i++ {
			pos = wordForward(runes, pos, op != 0)
		}
		return pos, false, false

	case motion == 'b':
		pos := cur
		for i := 0; i < count; i++ {
			pos = wordBackward(runes, pos)
		}
		return pos, false, false

	case motion == 'e':
		pos := cur
		for i := 0; i < count; i++ {
			pos = wordEndForward(runes, pos)
		}
		return pos, true, false
	}
	return cur, false, false
}

func computeFindMotion(runes []rune, cur int, fk vimFindKind, ch rune, count int) (int, bool) {
	if len(runes) == 0 {
		return 0, false
	}
	cur = clampInt(cur, 0, len(runes)-1)
	lines := splitRuneLines(runes)
	row, col := posToRowCol(runes, cur)
	line := lines[row]

	found := 0
	switch fk {
	case vimFindForward, vimFindTillForward:
		for c := col + 1; c < len(line); c++ {
			if line[c] == ch {
				found++
				if found == count {
					targetCol := c
					if fk == vimFindTillForward {
						targetCol = c - 1
					}
					return rowColToPos(lines, row, targetCol), true
				}
			}
		}
	case vimFindBackward, vimFindTillBackward:
		for c := col - 1; c >= 0; c-- {
			if line[c] == ch {
				found++
				if found == count {
					targetCol := c
					if fk == vimFindTillBackward {
						targetCol = c + 1
					}
					return rowColToPos(lines, row, targetCol), true
				}
			}
		}
	}
	return cur, false
}

func invertFindKind(fk vimFindKind) vimFindKind {
	switch fk {
	case vimFindForward:
		return vimFindBackward
	case vimFindBackward:
		return vimFindForward
	case vimFindTillForward:
		return vimFindTillBackward
	case vimFindTillBackward:
		return vimFindTillForward
	default:
		return vimFindNone
	}
}

func (v *VimController) applyMotionOp(op rune, runes []rune, cur, target int, inclusive, linewise bool, ta *textarea.Model) {
	if len(runes) == 0 {
		if op == 'c' {
			v.enterInsert(ta, 0)
		}
		return
	}

	if linewise {
		lines := splitRuneLines(runes)
		r1, _ := posToRowCol(runes, cur)
		r2, _ := posToRowCol(runes, target)
		if r1 > r2 {
			r1, r2 = r2, r1
		}
		v.applyLineRangeOp(op, lines, r1, r2, ta)
		return
	}

	start, end := cur, target
	if start > end {
		start, end = end, start
	} else if inclusive && end < len(runes) {
		end++
	}
	start = clampInt(start, 0, len(runes))
	end = clampInt(end, start, len(runes))
	if start == end {
		if op == 'c' {
			v.enterInsert(ta, start)
		}
		return
	}

	v.regText = string(runes[start:end])
	v.regLinewise = false

	if op == 'y' {
		taSetValueAndCursor(ta, string(runes), start)
		return
	}

	nextRunes := make([]rune, 0, len(runes)-(end-start))
	nextRunes = append(nextRunes, runes[:start]...)
	nextRunes = append(nextRunes, runes[end:]...)
	nextVal := string(nextRunes)

	if op == 'c' {
		// Record pre-change snapshot as the insert-session undo base so
		// `c<motion><text><Esc>u` reverts the entire change in one undo step.
		pre := vimSnapshot{text: string(runes), cursor: cur}
		taSetValueAndCursor(ta, nextVal, start)
		v.enterInsertWithSnapshot(ta, start, pre)
		return
	}
	v.pushUndo(vimSnapshot{text: string(runes), cursor: cur})
	nextLines := splitRuneLines(nextRunes)
	nr, nc := posToRowCol(nextRunes, clampInt(start, 0, maxInt(0, len(nextRunes)-1)))
	nc = clampNormalCol(len(nextLines[nr]), nc)
	taSetValueAndCursor(ta, nextVal, rowColToPos(nextLines, nr, nc))
}

func (v *VimController) applyLinewiseOp(op rune, count int, ta *textarea.Model) {
	runes := []rune(ta.Value())
	lines := splitRuneLines(runes)
	row, _ := posToRowCol(runes, taCursorRune(*ta))
	endRow := clampInt(row+count-1, row, len(lines)-1)
	v.applyLineRangeOp(op, lines, row, endRow, ta)
}

func (v *VimController) applyLineRangeOp(op rune, lines [][]rune, r1, r2 int, ta *textarea.Model) {
	oldVal := joinRuneLines(lines)
	oldCur := taCursorRune(*ta)

	var yanked []string
	for r := r1; r <= r2; r++ {
		yanked = append(yanked, string(lines[r]))
	}
	v.regText = strings.Join(yanked, "\n")
	v.regLinewise = true

	if op == 'y' {
		return
	}

	if op == 'c' {
		// Replace lines[r1..r2] with a single empty line and enter INSERT with
		// oldVal as the single atomic undo base.
		next := make([][]rune, 0, len(lines)-(r2-r1))
		next = append(next, lines[:r1]...)
		next = append(next, []rune{})
		next = append(next, lines[r2+1:]...)
		nextVal := joinRuneLines(next)
		pos := rowColToPos(next, r1, 0)
		taSetValueAndCursor(ta, nextVal, pos)
		v.enterInsertWithSnapshot(ta, pos, vimSnapshot{text: oldVal, cursor: oldCur})
		return
	}

	v.pushUndo(vimSnapshot{text: oldVal, cursor: oldCur})

	// Delete lines[r1..r2].
	next := make([][]rune, 0, len(lines)-(r2-r1+1))
	next = append(next, lines[:r1]...)
	next = append(next, lines[r2+1:]...)
	if len(next) == 0 {
		taSetValueAndCursor(ta, "", 0)
		return
	}
	targetRow := clampInt(r1, 0, len(next)-1)
	targetCol := firstNonBlankCol(next[targetRow])
	nextVal := joinRuneLines(next)
	taSetValueAndCursor(ta, nextVal, rowColToPos(next, targetRow, targetCol))
}

func (v *VimController) applyVisualOp(op rune, ta *textarea.Model) {
	val := ta.Value()
	runes := []rune(val)
	cur := taCursorRune(*ta)
	start, end, ok := v.SelectionRange(val, cur)
	linewise := (v.mode == VimModeVisualLine)
	v.clearPending()
	if !ok {
		v.mode = VimModeNormal
		return
	}

	if linewise {
		lines := splitRuneLines(runes)
		r1, _ := posToRowCol(runes, start)
		r2, _ := posToRowCol(runes, maxInt(start, end-1))
		v.mode = VimModeNormal
		mapped := op
		if op == 'x' {
			mapped = 'd'
		} else if op == 's' {
			mapped = 'c'
		}
		v.applyLineRangeOp(mapped, lines, r1, r2, ta)
		return
	}

	v.regText = string(runes[start:end])
	v.regLinewise = false
	v.mode = VimModeNormal
	if op == 'y' {
		taSetValueAndCursor(ta, val, start)
		return
	}

	nextRunes := make([]rune, 0, len(runes)-(end-start))
	nextRunes = append(nextRunes, runes[:start]...)
	nextRunes = append(nextRunes, runes[end:]...)
	nextVal := string(nextRunes)

	if op == 'c' || op == 's' {
		taSetValueAndCursor(ta, nextVal, start)
		v.enterInsertWithSnapshot(ta, start, vimSnapshot{text: val, cursor: cur})
		return
	}
	v.pushUndo(vimSnapshot{text: val, cursor: cur})
	nextLines := splitRuneLines(nextRunes)
	nr, nc := posToRowCol(nextRunes, clampInt(start, 0, maxInt(0, len(nextRunes)-1)))
	nc = clampNormalCol(len(nextLines[nr]), nc)
	taSetValueAndCursor(ta, nextVal, rowColToPos(nextLines, nr, nc))
}

func (v *VimController) openLine(ta *textarea.Model, below bool) {
	val := ta.Value()
	cur := taCursorRune(*ta)
	runes := []rune(val)
	lines := splitRuneLines(runes)
	row, _ := posToRowCol(runes, cur)

	insertAt := row
	if below {
		insertAt = row + 1
	}
	next := make([][]rune, 0, len(lines)+1)
	next = append(next, lines[:insertAt]...)
	next = append(next, []rune{})
	next = append(next, lines[insertAt:]...)

	nextVal := joinRuneLines(next)
	pos := rowColToPos(next, insertAt, 0)
	taSetValueAndCursor(ta, nextVal, pos)
	v.enterInsertWithSnapshot(ta, pos, vimSnapshot{text: val, cursor: cur})
}

func (v *VimController) deleteChars(ta *textarea.Model, count int, before bool) {
	val := ta.Value()
	runes := []rune(val)
	if len(runes) == 0 {
		return
	}
	cur := taCursorRune(*ta)
	lines := splitRuneLines(runes)
	row, col := posToRowCol(runes, cur)
	line := lines[row]
	if len(line) == 0 {
		return
	}

	var startCol, endCol int
	if before {
		if col == 0 {
			return
		}
		endCol = col
		startCol = maxInt(0, col-count)
	} else {
		startCol = clampInt(col, 0, len(line)-1)
		endCol = minInt(len(line), startCol+count)
	}
	if startCol >= endCol {
		return
	}

	v.pushUndo(vimSnapshot{text: val, cursor: cur})
	v.regText = string(line[startCol:endCol])
	v.regLinewise = false

	newLine := make([]rune, 0, len(line)-(endCol-startCol))
	newLine = append(newLine, line[:startCol]...)
	newLine = append(newLine, line[endCol:]...)
	lines[row] = newLine
	nextVal := joinRuneLines(lines)
	nextCol := clampNormalCol(len(newLine), startCol)
	taSetValueAndCursor(ta, nextVal, rowColToPos(lines, row, nextCol))
}

func (v *VimController) paste(ta *textarea.Model, before bool, count int) {
	if v.regText == "" {
		return
	}
	val := ta.Value()
	cur := taCursorRune(*ta)
	v.pushUndo(vimSnapshot{text: val, cursor: cur})

	runes := []rune(val)
	lines := splitRuneLines(runes)
	row, col := posToRowCol(runes, cur)

	if v.regLinewise {
		regLines := splitRuneLines([]rune(v.regText))
		var repeated [][]rune
		for i := 0; i < count; i++ {
			for _, rl := range regLines {
				cp := append([]rune(nil), rl...)
				repeated = append(repeated, cp)
			}
		}
		insertAt := row + 1
		if before {
			insertAt = row
		}
		next := make([][]rune, 0, len(lines)+len(repeated))
		next = append(next, lines[:insertAt]...)
		next = append(next, repeated...)
		next = append(next, lines[insertAt:]...)
		nextVal := joinRuneLines(next)
		targetCol := firstNonBlankCol(next[insertAt])
		taSetValueAndCursor(ta, nextVal, rowColToPos(next, insertAt, targetCol))
		return
	}

	ins := []rune(strings.Repeat(v.regText, count))
	insertPos := cur
	if !before && len(runes) > 0 && len(lines[row]) > 0 {
		insertPos = rowColToPos(lines, row, minInt(len(lines[row]), col+1))
	}
	nextRunes := make([]rune, 0, len(runes)+len(ins))
	nextRunes = append(nextRunes, runes[:insertPos]...)
	nextRunes = append(nextRunes, ins...)
	nextRunes = append(nextRunes, runes[insertPos:]...)
	nextVal := string(nextRunes)
	endPos := maxInt(0, insertPos+len(ins)-1)
	taSetValueAndCursor(ta, nextVal, endPos)
}

// --- Undo / Redo stack ------------------------------------------------------

func (v *VimController) pushUndo(snap vimSnapshot) {
	if n := len(v.undoStack); n > 0 && v.undoStack[n-1].text == snap.text {
		return
	}
	v.undoStack = append(v.undoStack, snap)
	if len(v.undoStack) > maxVimUndo {
		v.undoStack = append([]vimSnapshot(nil), v.undoStack[len(v.undoStack)-maxVimUndo:]...)
	}
	v.redoStack = nil
}

func (v *VimController) undo(ta *textarea.Model) {
	if len(v.undoStack) == 0 {
		return
	}
	cur := vimSnapshot{text: ta.Value(), cursor: taCursorRune(*ta)}
	v.redoStack = append(v.redoStack, cur)
	prev := v.undoStack[len(v.undoStack)-1]
	v.undoStack = v.undoStack[:len(v.undoStack)-1]
	taSetValueAndCursor(ta, prev.text, prev.cursor)
}

func (v *VimController) redo(ta *textarea.Model) {
	if len(v.redoStack) == 0 {
		return
	}
	cur := vimSnapshot{text: ta.Value(), cursor: taCursorRune(*ta)}
	v.undoStack = append(v.undoStack, cur)
	next := v.redoStack[len(v.redoStack)-1]
	v.redoStack = v.redoStack[:len(v.redoStack)-1]
	taSetValueAndCursor(ta, next.text, next.cursor)
}

// --- Rune-buffer & word-motion helpers --------------------------------------

type vimCharClass int

const (
	vimClassSpace vimCharClass = iota
	vimClassWord
	vimClassPunct
)

func classifyVimRune(r rune) vimCharClass {
	if unicode.IsSpace(r) {
		return vimClassSpace
	}
	if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
		return vimClassWord
	}
	return vimClassPunct
}

func wordForward(runes []rune, pos int, forOperator bool) int {
	n := len(runes)
	if pos >= n-1 {
		if forOperator {
			return n
		}
		return maxInt(0, n-1)
	}
	c0 := classifyVimRune(runes[pos])
	i := pos
	if c0 != vimClassSpace {
		for i < n && classifyVimRune(runes[i]) == c0 {
			i++
		}
	}
	for i < n && classifyVimRune(runes[i]) == vimClassSpace {
		// In operator mode (dw), stop before a newline rather than eating the next line.
		if forOperator && runes[i] == '\n' {
			return i
		}
		i++
	}
	if i >= n {
		if forOperator {
			return n
		}
		return n - 1
	}
	return i
}

func wordBackward(runes []rune, pos int) int {
	if pos <= 0 {
		return 0
	}
	i := pos - 1
	for i > 0 && classifyVimRune(runes[i]) == vimClassSpace {
		i--
	}
	c := classifyVimRune(runes[i])
	for i > 0 && classifyVimRune(runes[i-1]) == c {
		i--
	}
	return i
}

func wordEndForward(runes []rune, pos int) int {
	n := len(runes)
	if pos >= n-1 {
		return maxInt(0, n-1)
	}
	i := pos + 1
	for i < n && classifyVimRune(runes[i]) == vimClassSpace {
		i++
	}
	if i >= n {
		return n - 1
	}
	c := classifyVimRune(runes[i])
	for i+1 < n && classifyVimRune(runes[i+1]) == c {
		i++
	}
	return i
}

func splitRuneLines(runes []rune) [][]rune {
	var lines [][]rune
	start := 0
	for i, r := range runes {
		if r == '\n' {
			lines = append(lines, runes[start:i])
			start = i + 1
		}
	}
	lines = append(lines, runes[start:])
	return lines
}

func joinRuneLines(lines [][]rune) string {
	parts := make([]string, len(lines))
	for i, l := range lines {
		parts[i] = string(l)
	}
	return strings.Join(parts, "\n")
}

func posToRowCol(runes []rune, pos int) (row, col int) {
	pos = clampInt(pos, 0, len(runes))
	for i := 0; i < pos; i++ {
		if runes[i] == '\n' {
			row++
			col = 0
		} else {
			col++
		}
	}
	return row, col
}

func rowColToPos(lines [][]rune, row, col int) int {
	if len(lines) == 0 {
		return 0
	}
	row = clampInt(row, 0, len(lines)-1)
	pos := 0
	for i := 0; i < row; i++ {
		pos += len(lines[i]) + 1
	}
	pos += clampInt(col, 0, len(lines[row]))
	return pos
}

func firstNonBlankCol(line []rune) int {
	for i, r := range line {
		if !unicode.IsSpace(r) {
			return i
		}
	}
	return 0
}

func clampNormalCol(lineLen, col int) int {
	if lineLen <= 0 {
		return 0
	}
	return clampInt(col, 0, lineLen-1)
}

// changeWordEnd implements Vim's `cw` / `<N>cw` target computation: on an
// empty line it is a zero-width change (preserving '\n'); on whitespace it
// spans only horizontal whitespace without eating the following word; on a
// word/punctuation rune it stops at the end of that word even for 1-char words
// or when the cursor is already on the last rune of the word.
func changeWordEnd(runes []rune, cur, count int) (target int, inclusive, linewise bool) {
	n := len(runes)
	if n == 0 || cur >= n || runes[cur] == '\n' {
		return cur, false, false
	}
	pos := cur
	for i := 0; i < count-1; i++ {
		next := wordForward(runes, pos, true)
		if next >= n {
			return n - 1, true, false
		}
		if runes[next] == '\n' {
			if next > cur {
				return next - 1, true, false
			}
			return cur, false, false
		}
		pos = next
	}
	if runes[pos] == '\n' {
		if pos > cur {
			return pos - 1, true, false
		}
		return cur, false, false
	}
	c0 := classifyVimRune(runes[pos])
	if c0 == vimClassSpace {
		for pos+1 < n && runes[pos+1] != '\n' && classifyVimRune(runes[pos+1]) == vimClassSpace {
			pos++
		}
		return pos, true, false
	}
	for pos+1 < n && classifyVimRune(runes[pos+1]) == c0 {
		pos++
	}
	return pos, true, false
}

func taCursorRune(ta textarea.Model) int {
	val := ta.Value()
	if val == "" {
		return 0
	}
	lines := strings.Split(val, "\n")
	lineIdx := clampInt(ta.Line(), 0, len(lines)-1)
	li := ta.LineInfo()
	// LineInfo.ColumnOffset is the rune offset from StartColumn (CharOffset is
	// display cell width and overcounts wide emoji/CJK runes).
	col := li.StartColumn + li.ColumnOffset
	offset := 0
	for i := 0; i < lineIdx; i++ {
		offset += len([]rune(lines[i])) + 1
	}
	return offset + clampInt(col, 0, len([]rune(lines[lineIdx])))
}

func taSetValueAndCursor(ta *textarea.Model, v string, targetRune int) {
	runes := []rune(v)
	targetRune = clampInt(targetRune, 0, len(runes))
	ta.SetValue(v)

	lines := strings.Split(v, "\n")
	targetLine, targetCol := posToRowCol(runes, targetRune)
	maxSteps := len(runes) + len(lines) + 16
	for steps := 0; steps < maxSteps && ta.Line() > targetLine; steps++ {
		prevLine := ta.Line()
		prevRowOff := ta.LineInfo().RowOffset
		ta.CursorUp()
		if ta.Line() == prevLine && ta.LineInfo().RowOffset == prevRowOff {
			break
		}
	}
	for steps := 0; steps < maxSteps && ta.Line() < targetLine; steps++ {
		prevLine := ta.Line()
		prevRowOff := ta.LineInfo().RowOffset
		ta.CursorDown()
		if ta.Line() == prevLine && ta.LineInfo().RowOffset == prevRowOff {
			break
		}
	}
	ta.SetCursor(targetCol)
}
