package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/fledgeling-co/gravity/internal/theme"
)

func newTestVimTA(initial string) textarea.Model {
	ta := newInput(theme.NewStylesForMode(theme.Caps{NoColor: true}, theme.ModeDark))
	ta.SetWidth(80)
	ta.SetHeight(6)
	taSetValueAndCursor(&ta, initial, 0)
	return ta
}

func sendVimKeys(v *VimController, ta *textarea.Model, seq string) {
	for _, r := range seq {
		res := v.HandleKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}, ta)
		if res.PassToTA {
			*ta, _ = ta.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
		}
	}
}

func TestVimController_ParseCommandAndBadges(t *testing.T) {
	v := NewVimController(false)
	if v.Enabled() || v.KeyMode() != "default" || v.BadgeText() != "" {
		t.Fatalf("default state unexpected: enabled=%v keyMode=%q badge=%q", v.Enabled(), v.KeyMode(), v.BadgeText())
	}

	km, note, err := v.ApplyCommand("on")
	if err != nil || !v.Enabled() || km != "vim" || !strings.Contains(note, "enabled") {
		t.Fatalf("ApplyCommand(on) = (%q, %q, %v)", km, note, err)
	}
	if v.Mode() != VimModeInsert {
		t.Fatalf("expected initial Vim mode INSERT, got %q", v.Mode())
	}

	// Verify WCAG-AA contrast >= 4.5 for every mode badge in both dark and light themes.
	for _, vm := range []VimMode{VimModeNormal, VimModeInsert, VimModeVisual, VimModeVisualLine} {
		v.SetMode(vm)
		darkRatio := theme.ContrastRatio(vimModeColor(vm, theme.ModeDark), theme.Surface)
		if darkRatio < theme.ContrastBodyText {
			t.Errorf("dark mode %s contrast = %.2f < %.1f", vm, darkRatio, theme.ContrastBodyText)
		}
		lightRatio := theme.ContrastRatio(vimModeColor(vm, theme.ModeLight), theme.LightSurface)
		if lightRatio < theme.ContrastBodyText {
			t.Errorf("light mode %s contrast = %.2f < %.1f", vm, lightRatio, theme.ContrastBodyText)
		}
		nc := v.Badge(theme.Caps{NoColor: true}, theme.ModeDark)
		if strings.Contains(nc, "\x1b") || !strings.Contains(nc, string(vm)) {
			t.Fatalf("NO_COLOR badge unexpected: %q", nc)
		}
	}

	// Toggle disables cleanly; invalid arg errors cleanly.
	km2, _, err := v.ApplyCommand("toggle")
	if err != nil || v.Enabled() || km2 != "default" {
		t.Fatalf("toggle off failed: km=%q enabled=%v err=%v", km2, v.Enabled(), err)
	}
	if _, _, err := v.ApplyCommand("bogus"); err == nil {
		t.Fatal("expected error for unknown /vim argument")
	}
}

func TestVimController_EscCooperationWithHost(t *testing.T) {
	v := NewVimController(true)
	ta := newTestVimTA("hello")
	taSetValueAndCursor(&ta, "hello", 5)

	// 1. Esc in INSERT transitions to NORMAL and consumes Esc (steps left 1).
	res := v.HandleKey(tea.KeyMsg{Type: tea.KeyEsc}, &ta)
	if !res.Consumed || v.Mode() != VimModeNormal || taCursorRune(ta) != 4 {
		t.Fatalf("INSERT Esc = (%+v, mode=%q, cur=%d)", res, v.Mode(), taCursorRune(ta))
	}

	// 2. Esc in idle NORMAL bubbles out (Consumed=false) for turn-interrupt / double-Esc.
	res2 := v.HandleKey(tea.KeyMsg{Type: tea.KeyEsc}, &ta)
	if res2.Consumed || v.Mode() != VimModeNormal {
		t.Fatalf("idle NORMAL Esc must bubble out, got %+v", res2)
	}

	// 3. Esc during pending operator cancels operator and consumes Esc.
	sendVimKeys(v, &ta, "d")
	res3 := v.HandleKey(tea.KeyMsg{Type: tea.KeyEsc}, &ta)
	if !res3.Consumed || v.hasPending() {
		t.Fatalf("pending-op Esc = %+v pending=%v", res3, v.hasPending())
	}

	// 4. Esc in VISUAL returns to NORMAL and consumes Esc.
	sendVimKeys(v, &ta, "v")
	if v.Mode() != VimModeVisual {
		t.Fatalf("expected VISUAL mode, got %q", v.Mode())
	}
	res4 := v.HandleKey(tea.KeyMsg{Type: tea.KeyEsc}, &ta)
	if !res4.Consumed || v.Mode() != VimModeNormal {
		t.Fatalf("VISUAL Esc = (%+v, mode=%q)", res4, v.Mode())
	}
}

func TestVimController_MotionsAndCounts(t *testing.T) {
	v := NewVimController(true)
	v.SetMode(VimModeNormal)
	ta := newTestVimTA("  one two three four\nsecond line here\nthird line")

	// ^ jumps to first non-blank ('o' at col 2).
	sendVimKeys(v, &ta, "^")
	if got := taCursorRune(ta); got != 2 {
		t.Fatalf("after ^ cursor = %d, want 2", got)
	}

	// 3w jumps 3 words forward ('o'->'t'->'t'->'f' at index 16).
	sendVimKeys(v, &ta, "3w")
	if got := taCursorRune(ta); got != 16 {
		t.Fatalf("after 3w cursor = %d, want 16 (%q)", got, string([]rune(ta.Value())[got]))
	}

	// b steps back one word to "three" (index 10), e jumps to end of "three" (index 14).
	sendVimKeys(v, &ta, "b")
	if got := taCursorRune(ta); got != 10 {
		t.Fatalf("after b cursor = %d, want 10", got)
	}
	sendVimKeys(v, &ta, "e")
	if got := taCursorRune(ta); got != 14 {
		t.Fatalf("after e cursor = %d, want 14", got)
	}

	// 0 jumps to col 0, $ jumps to end of line (index 19).
	sendVimKeys(v, &ta, "0")
	if got := taCursorRune(ta); got != 0 {
		t.Fatalf("after 0 cursor = %d, want 0", got)
	}
	sendVimKeys(v, &ta, "$")
	if got := taCursorRune(ta); got != 19 {
		t.Fatalf("after $ cursor = %d, want 19", got)
	}

	// 2j moves down 2 lines to line 2 ("third line").
	sendVimKeys(v, &ta, "02j")
	if ta.Line() != 2 {
		t.Fatalf("after 02j line = %d, want 2", ta.Line())
	}

	// gg jumps to line 0, G jumps to last line.
	sendVimKeys(v, &ta, "gg")
	if ta.Line() != 0 {
		t.Fatalf("after gg line = %d, want 0", ta.Line())
	}
	sendVimKeys(v, &ta, "G")
	if ta.Line() != 2 {
		t.Fatalf("after G line = %d, want 2", ta.Line())
	}

	// f<ch> and t<ch> on current line ("third line").
	sendVimKeys(v, &ta, "0fl")
	runes := []rune(ta.Value())
	if runes[taCursorRune(ta)] != 'l' {
		t.Fatalf("after 0fl rune = %q, want 'l'", runes[taCursorRune(ta)])
	}
	sendVimKeys(v, &ta, "0tn")
	if runes[taCursorRune(ta)] != 'i' {
		t.Fatalf("after 0tn rune = %q, want 'i' (before 'n')", runes[taCursorRune(ta)])
	}
}

func TestVimController_OperatorsPasteVisualAndUndoRedo(t *testing.T) {
	v := NewVimController(true)
	v.SetMode(VimModeNormal)
	ta := newTestVimTA("alpha beta gamma\nsecond row\nthird row")

	// dw deletes "alpha ".
	sendVimKeys(v, &ta, "dw")
	if ta.Value() != "beta gamma\nsecond row\nthird row" {
		t.Fatalf("after dw: %q", ta.Value())
	}

	// u undoes dw; Ctrl+R redoes dw.
	sendVimKeys(v, &ta, "u")
	if ta.Value() != "alpha beta gamma\nsecond row\nthird row" {
		t.Fatalf("after u: %q", ta.Value())
	}
	v.HandleKey(tea.KeyMsg{Type: tea.KeyCtrlR}, &ta)
	if ta.Value() != "beta gamma\nsecond row\nthird row" {
		t.Fatalf("after Ctrl+R: %q", ta.Value())
	}

	// yy + p duplicates first line below.
	sendVimKeys(v, &ta, "yyp")
	if ta.Value() != "beta gamma\nbeta gamma\nsecond row\nthird row" {
		t.Fatalf("after yyp: %q", ta.Value())
	}

	// dd deletes duplicated line.
	sendVimKeys(v, &ta, "dd")
	if ta.Value() != "beta gamma\nsecond row\nthird row" {
		t.Fatalf("after dd: %q", ta.Value())
	}

	// D deletes to end of line ("second row" -> "").
	sendVimKeys(v, &ta, "0D")
	if ta.Value() != "beta gamma\n\nthird row" {
		t.Fatalf("after 0D on line 1: %q", ta.Value())
	}

	// c$ on line 2 replaces to end of line and enters INSERT mode.
	sendVimKeys(v, &ta, "jwc$")
	if v.Mode() != VimModeInsert {
		t.Fatalf("expected INSERT after c$, got %q", v.Mode())
	}
	sendVimKeys(v, &ta, "line")
	v.HandleKey(tea.KeyMsg{Type: tea.KeyEsc}, &ta)
	if v.Mode() != VimModeNormal || ta.Value() != "beta gamma\n\nthird line" {
		t.Fatalf("after c$ + insert + Esc: mode=%q val=%q", v.Mode(), ta.Value())
	}

	// Visual mode selection + y/d + p.
	sendVimKeys(v, &ta, "gg0vely")
	reg, lw := v.Register()
	if lw || reg != "beta " {
		t.Fatalf("visual yank reg=(%q, linewise=%v), want ('beta ', false)", reg, lw)
	}

	// x deletes single char and P pastes before cursor.
	sendVimKeys(v, &ta, "0x")
	if !strings.HasPrefix(ta.Value(), "eta gamma") {
		t.Fatalf("after 0x: %q", ta.Value())
	}
	sendVimKeys(v, &ta, "P")
	if !strings.HasPrefix(ta.Value(), "beta gamma") {
		t.Fatalf("after P: %q", ta.Value())
	}

	// o opens line below in INSERT mode; single u reverts BOTH openLine and typed text atomically!
	sendVimKeys(v, &ta, "ggoNEW")
	v.HandleKey(tea.KeyMsg{Type: tea.KeyEsc}, &ta)
	if !strings.HasPrefix(ta.Value(), "beta gamma\nNEW\n") {
		t.Fatalf("after ggoNEW: %q", ta.Value())
	}
	sendVimKeys(v, &ta, "u")
	if strings.Contains(ta.Value(), "NEW") || !strings.HasPrefix(ta.Value(), "beta gamma\n\n") {
		t.Fatalf("single u after ggoNEW<Esc> should revert entire open+insert atomically, got %q", ta.Value())
	}

	// Visual line mode (V) deletes multiple lines cleanly.
	taSetValueAndCursor(&ta, "line1\nline2\nline3", 0)
	sendVimKeys(v, &ta, "Vjd")
	if ta.Value() != "line3" {
		t.Fatalf("after Vjd: %q, want 'line3'", ta.Value())
	}
}
