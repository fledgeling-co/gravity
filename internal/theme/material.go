package theme

import "math"

// Material role model (TUI-1). Colours are named by Material Color Utilities
// roles, each assigned a tone (0 darkest … 100 lightest) per mode, not a literal
// value. A tone resolves to a colour through a tonal palette: the neutral roles
// (surface, on_surface, outline, their variants) come from the neutral palette
// and are computed here from the exact CIELAB L*→sRGB mapping the library uses
// for a zero-chroma tone; the chromatic roles (primary, error) are the
// owner-seeded brand values in TUI-2, exposed through the same role API so the
// palette can be re-seeded later without touching call sites.

// Role is a Material colour role (TUI-1).
type Role int

const (
	RoleSurface Role = iota
	RoleOnSurface
	RoleOnSurfaceVariant
	RoleOutline
	RoleOutlineVariant
	RoleError
	RolePrimary
)

// Mode is light or dark.
type ModeKind int

const (
	ModeLightK ModeKind = iota
	ModeDarkK
)

// baselineTones is the per-role tone for each mode, from Material's 2021 spec
// (TUI-1's table). Chromatic roles carry the tone the brand palette sits at.
var baselineTones = map[Role][2]int{
	// role:            {light, dark}
	RoleSurface:          {98, 6},
	RoleOnSurface:        {10, 90},
	RoleOnSurfaceVariant: {30, 80},
	RoleOutline:          {50, 60},
	RoleOutlineVariant:   {80, 30},
	RoleError:            {40, 80},
	RolePrimary:          {40, 80}, // scheme-variant tone; brand value supplied below
}

// Tone returns the role's tone (0–100) for the mode (TUI-1).
func Tone(r Role, m ModeKind) int {
	t := baselineTones[r]
	if m == ModeDarkK {
		return t[1]
	}
	return t[0]
}

// neutralRoles resolve from the computed neutral tonal palette; chromatic roles
// resolve from the owner-seeded values.
func (r Role) chromatic() bool { return r == RoleError || r == RolePrimary }

// Resolve returns the colour for a role in a mode (TUI-1). Neutral roles are
// computed from their tone; chromatic roles use the TUI-2 brand palette.
func Resolve(r Role, m ModeKind) Color {
	if !r.chromatic() {
		return ToneToGray(Tone(r, m))
	}
	switch {
	case r == RolePrimary:
		if m == ModeDarkK {
			return Accent // Gemini blue, dark (TUI-2)
		}
		return LightAccent // Google blue tone 40, light (WCAG AA on tone-98 surface)
	default: // RoleError
		if m == ModeDarkK {
			return Danger
		}
		return LightDanger // error tone 40, light
	}
}

// ToneToGray maps a Material tone (CIELAB L* = tone) at zero chroma to an sRGB
// grey. This is exact: L*→Y by the CIE piecewise formula, Y→linear sRGB is the
// identity for a neutral, then the sRGB transfer function and 8-bit rounding.
func ToneToGray(tone int) Color {
	y := lstarToY(float64(tone))   // 0..100
	c := linearToSRGB(y/100) * 255 // transfer + scale
	v := uint8(math.Round(clamp01(c/255) * 255))
	return Color{v, v, v}
}

// lstarToY converts CIELAB L* to luminance Y in [0,100] (D65), the inverse of
// Material's Y→L*.
func lstarToY(lstar float64) float64 {
	fy := (lstar + 16) / 116
	const e = 216.0 / 24389.0
	const k = 24389.0 / 27.0
	fy3 := fy * fy * fy
	if fy3 > e {
		return fy3 * 100
	}
	return (116*fy - 16) / k * 100
}

// linearToSRGB applies the sRGB transfer function to a linear value in [0,1].
func linearToSRGB(x float64) float64 {
	x = clamp01(x)
	if x <= 0.0031308 {
		return x * 12.92
	}
	return 1.055*math.Pow(x, 1/2.4) - 0.055
}

func clamp01(x float64) float64 {
	if x < 0 {
		return 0
	}
	if x > 1 {
		return 1
	}
	return x
}
