package theme

import "testing"

// TUI-1: the role model carries every documented role with light/dark tones.
func TestBaselineTones(t *testing.T) {
	want := map[Role][2]int{
		RoleSurface: {98, 6}, RoleOnSurface: {10, 90}, RoleOnSurfaceVariant: {30, 80},
		RoleOutline: {50, 60}, RoleOutlineVariant: {80, 30}, RoleError: {40, 80},
	}
	for r, tones := range want {
		if Tone(r, ModeLightK) != tones[0] || Tone(r, ModeDarkK) != tones[1] {
			t.Errorf("role %d tones = (%d,%d), want %v", r, Tone(r, ModeLightK), Tone(r, ModeDarkK), tones)
		}
	}
}

// Tone→grey is monotone: a higher tone is lighter.
func TestToneMonotone(t *testing.T) {
	prev := -1
	for tone := 0; tone <= 100; tone += 10 {
		c := ToneToGray(tone)
		lum := int(c.R)
		if lum < prev {
			t.Errorf("tone %d gave lower luminance %d than previous %d", tone, lum, prev)
		}
		prev = lum
	}
	if ToneToGray(0).R != 0 {
		t.Errorf("tone 0 should be black, got %d", ToneToGray(0).R)
	}
	if ToneToGray(100).R != 255 {
		t.Errorf("tone 100 should be white, got %d", ToneToGray(100).R)
	}
}

// Body text on the surface clears 4.5:1 in both modes — the role ladder is read
// through the same contrast gate as the working palette (TUI-1 ↔ TUI-17).
func TestRoleContrastBothModes(t *testing.T) {
	for _, m := range []ModeKind{ModeLightK, ModeDarkK} {
		surf := Resolve(RoleSurface, m)
		for _, r := range []Role{RoleOnSurface, RolePrimary, RoleError} {
			if ratio := ContrastRatio(Resolve(r, m), surf); ratio < ContrastBodyText {
				t.Errorf("mode %d role %d vs surface = %.2f < %.1f", m, r, ratio, ContrastBodyText)
			}
		}
	}
}

// Chromatic roles resolve to the owner-seeded brand values (TUI-2).
func TestChromaticRoles(t *testing.T) {
	if Resolve(RolePrimary, ModeDarkK) != Accent {
		t.Error("primary (dark) should be the Gemini accent")
	}
	if Resolve(RolePrimary, ModeLightK) != LightAccent {
		t.Error("primary (light) should be the accessible light accent")
	}
	if Resolve(RoleError, ModeDarkK) != Danger {
		t.Error("error (dark) should be the coral danger colour")
	}
}
