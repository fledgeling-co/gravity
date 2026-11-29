package splash

import (
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/theme"
)

func TestSplashFramesAndNoColor(t *testing.T) {
	a := New(10, 4) // exercises minimum clamp
	if a.Frames() != totalFrames {
		t.Fatalf("Frames() = %d, want %d", a.Frames(), totalFrames)
	}
	if a.Done(0) || !a.Done(a.Frames()-1) {
		t.Fatalf("Done() boundary mismatch")
	}
	// Render every frame in both NO_COLOR and truecolor modes to catch any out-of-bounds panic.
	for f := 0; f < a.Frames(); f++ {
		plain := a.RenderANSI(f, theme.Caps{NoColor: true})
		if strings.Contains(plain, "\x1b[") {
			t.Fatalf("frame %d NO_COLOR leaked ANSI escape", f)
		}
		color := a.RenderANSI(f, theme.Caps{TrueColor: true})
		if !strings.Contains(color, "\x1b[38;2;") || !strings.Contains(color, "\x1b[0m") {
			t.Fatalf("frame %d truecolor missing SGR escapes", f)
		}
	}
	// Settled final frame spells out "g r a v i t y" cleanly in NO_COLOR.
	last := a.RenderANSI(a.Frames()-1, theme.Caps{NoColor: true})
	if !strings.Contains(last, "g r a v i t y") {
		t.Errorf("final frame missing settled wordmark:\n%s", last)
	}
}

func TestSplashDeterministic(t *testing.T) {
	a1, a2 := New(72, 16), New(72, 16)
	for _, f := range []int{0, 12, 24, 29, 43} {
		if a1.RenderANSI(f, theme.Caps{TrueColor: true}) != a2.RenderANSI(f, theme.Caps{TrueColor: true}) {
			t.Fatalf("frame %d was not deterministic across instances", f)
		}
	}
}

// Regression b6-007: particle glyphs must be indexed by rune (not raw UTF-8
// byte) so RenderANSI never emits Latin-1 mojibake or 8-bit C1 control runes.
func TestSplashParticleGlyphsAreValidRunesNoMojibakeOrC1(t *testing.T) {
	allowed := map[rune]bool{}
	for _, r := range glyphs {
		allowed[r] = true
	}
	a := New(72, 16)
	if len(a.parts) == 0 {
		t.Fatal("expected non-empty particle slice")
	}
	for i, p := range a.parts {
		if !allowed[p.ch] {
			t.Fatalf("particle %d has invalid glyph rune U+%04X (%q), want one of %q", i, p.ch, p.ch, glyphs)
		}
	}
	for f := 0; f < a.Frames(); f++ {
		plain := a.RenderANSI(f, theme.Caps{NoColor: true})
		for _, r := range plain {
			if (r >= 0x80 && r <= 0x9f) || (r >= 0xa0 && r <= 0xff && !allowed[r]) {
				t.Fatalf("frame %d emitted C1 control or Latin-1 mojibake U+%04X (%q)", f, r, r)
			}
		}
	}
}
