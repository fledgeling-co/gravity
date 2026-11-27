package theme

import "testing"

// TUI-17: the working palette meets WCAG AA against the surface.
func TestPaletteContrast(t *testing.T) {
	// body and emphasis text must clear 4.5:1
	for name, c := range map[string]Color{"text": Text, "text-strong": TextStrong} {
		if r := ContrastRatio(c, Surface); r < ContrastBodyText {
			t.Errorf("%s contrast %.2f < %.1f", name, r, ContrastBodyText)
		}
	}
	// glyph/secondary roles must clear 3:1 (large-text/UI floor)
	for name, c := range map[string]Color{
		"text-dim": TextDim, "accent": Accent, "ok": OK, "warn": Warn, "danger": Danger, "outline": Outline,
	} {
		if r := ContrastRatio(c, Surface); r < ContrastLarge {
			t.Errorf("%s contrast %.2f < %.1f", name, r, ContrastLarge)
		}
	}
	// the role ladder: dim is quieter than text, text quieter than strong
	if ContrastRatio(TextDim, Surface) >= ContrastRatio(Text, Surface) {
		t.Error("dim should be quieter than text")
	}
	if ContrastRatio(Text, Surface) >= ContrastRatio(TextStrong, Surface) {
		t.Error("text should be quieter than strong")
	}
}

func TestContrastRatioKnown(t *testing.T) {
	// black on white is 21:1
	if r := ContrastRatio(Color{0, 0, 0}, Color{255, 255, 255}); r < 20.9 || r > 21.1 {
		t.Errorf("black/white contrast = %.2f, want ~21", r)
	}
	// identical colours are 1:1
	if r := ContrastRatio(Accent, Accent); r != 1 {
		t.Errorf("same colour contrast = %.2f, want 1", r)
	}
}

func TestDetectDepth(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	if DetectDepth() != DepthNone {
		t.Error("NO_COLOR should give DepthNone")
	}
	t.Setenv("NO_COLOR", "")
	t.Setenv("COLORTERM", "truecolor")
	if DetectDepth() != DepthTrueColor {
		t.Error("COLORTERM=truecolor should give DepthTrueColor")
	}
	t.Setenv("COLORTERM", "")
	t.Setenv("TERM", "xterm-256color")
	if DetectDepth() != Depth256 {
		t.Error("256color TERM should give Depth256")
	}
}

func TestResolveMode(t *testing.T) {
	t.Setenv("COLORFGBG", "")
	if ResolveMode(ModeLight) != ModeLight {
		t.Error("explicit light should win")
	}
	if ResolveMode(ModeAuto) != ModeDark {
		t.Error("auto defaults to dark when COLORFGBG is unset")
	}
	t.Setenv("COLORFGBG", "0;15")
	if ResolveMode(ModeAuto) != ModeLight {
		t.Error("COLORFGBG=0;15 should detect light mode")
	}
	if ResolveMode(ModeDark) != ModeDark {
		t.Error("explicit dark should override COLORFGBG")
	}
	t.Setenv("COLORFGBG", "15;0")
	if ResolveMode(ModeAuto) != ModeDark {
		t.Error("COLORFGBG=15;0 should detect dark mode")
	}
}

func TestLightPaletteContrast(t *testing.T) {
	for name, c := range map[string]Color{
		"light-text": LightText, "light-text-strong": LightTextStrong,
		"light-dim": LightTextDim, "light-accent": LightAccent,
		"light-ok": LightOK, "light-warn": LightWarn, "light-danger": LightDanger,
	} {
		if r := ContrastRatio(c, LightSurface); r < ContrastBodyText {
			t.Errorf("%s contrast %.2f < %.1f", name, r, ContrastBodyText)
		}
	}
	if r := ContrastRatio(LightOutline, LightSurface); r < ContrastLarge {
		t.Errorf("light-outline contrast %.2f < %.1f", r, ContrastLarge)
	}
	if r := ContrastRatio(LightDiffAdd, LightDiffAddBG); r < ContrastLarge {
		t.Errorf("light diff-add contrast %.2f < %.1f", r, ContrastLarge)
	}
	if r := ContrastRatio(LightDiffRemove, LightDiffRemoveBG); r < ContrastLarge {
		t.Errorf("light diff-remove contrast %.2f < %.1f", r, ContrastLarge)
	}
	// Light styles must differ from dark styles when NO_COLOR is off.
	stLight := NewStylesForMode(Caps{TrueColor: true}, ModeLight)
	stDark := NewStylesForMode(Caps{TrueColor: true}, ModeDark)
	if stLight.Accent.GetForeground() == stDark.Accent.GetForeground() {
		t.Error("light and dark accent styles should differ")
	}
}

// TUI-4: diff text reads on its own tinted band.
func TestDiffColours(t *testing.T) {
	if r := ContrastRatio(DiffAdd, DiffAddBG); r < ContrastLarge {
		t.Errorf("diff-add contrast %.2f < %.1f", r, ContrastLarge)
	}
	if r := ContrastRatio(DiffRemove, DiffRemoveBG); r < ContrastLarge {
		t.Errorf("diff-remove contrast %.2f < %.1f", r, ContrastLarge)
	}
}
