// Package theme holds Gravity's working colour palette (PRD TUI-1/TUI-2),
// drawn from Gemini's brand language, plus terminal-capability detection.
//
// Colours are expressed as concrete sRGB values here. TUI-1 will later generate
// these from Material tonal roles; the values below are the agreed working
// palette and the single source every renderer reads.
package theme

import (
	"fmt"
	"os"

	"github.com/charmbracelet/lipgloss"
)

// Color is a 24-bit sRGB colour.
type Color struct{ R, G, B uint8 }

// Hex renders the colour as #RRGGBB.
func (c Color) Hex() string { return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B) }

// Lip returns the lipgloss colour for styled (non-animation) layout.
func (c Color) Lip() lipgloss.Color { return lipgloss.Color(c.Hex()) }

// The working dark palette (PRD TUI-2).
var (
	Surface    = Color{0x1A, 0x1D, 0x24} // lifted slate ground, not near-black
	Text       = Color{0x9A, 0xA0, 0xA6} // calm body grey
	TextStrong = Color{0xC7, 0xCB, 0xD1} // emphasis (weight 500, not pure white)
	TextDim    = Color{0x76, 0x7C, 0x84} // recessive
	Outline    = Color{0x6B, 0x70, 0x79} // borders, dividers
	Accent     = Color{0x8A, 0xB4, 0xF8} // Gemini/Google dark-mode blue; focus colour
	OK         = Color{0x81, 0xC9, 0x95} // success
	Warn       = Color{0xF6, 0xC4, 0x45} // warning
	Danger     = Color{0xF2, 0x8B, 0x82} // error / coral-red

	// Animation-only tints (PRD TUI-19).
	Glow  = Color{0x2C, 0x4A, 0x78} // the ground tints toward this near the mass
	White = Color{0xE8, 0xEE, 0xF7} // sheen peak
	Spark = Color{0x60, 0x78, 0xA0} // particle glyphs
	DimB  = Color{0x46, 0x5C, 0x82} // a letter before it is pulled fully in

	// The working light palette (PRD TUI-1/TUI-3/TUI-17): WCAG AA verified on
	// tone-98 surface (#FAFAFA), preserving the Google/Gemini hue family.
	LightSurface    = Color{0xFA, 0xFA, 0xFA}
	LightText       = Color{0x3C, 0x40, 0x43} // >= 9:1 on LightSurface
	LightTextStrong = Color{0x1F, 0x1F, 0x1F} // >= 15:1 on LightSurface
	LightTextDim    = Color{0x5F, 0x63, 0x68} // >= 5.7:1 on LightSurface
	LightOutline    = Color{0x74, 0x77, 0x75} // >= 4.2:1 on LightSurface
	LightAccent     = Color{0x19, 0x67, 0xD2} // >= 5.1:1 on LightSurface
	LightOK         = Color{0x13, 0x73, 0x33} // >= 5.6:1 on LightSurface
	LightWarn       = Color{0xA3, 0x58, 0x00} // >= 5.0:1 on LightSurface
	LightDanger     = Color{0xB3, 0x26, 0x1A} // >= 6.4:1 on LightSurface
)

// Lerp linearly interpolates between two colours. t is clamped to [0,1].
func Lerp(a, b Color, t float64) Color {
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	return Color{
		R: uint8(float64(a.R) + (float64(b.R)-float64(a.R))*t),
		G: uint8(float64(a.G) + (float64(b.G)-float64(a.G))*t),
		B: uint8(float64(a.B) + (float64(b.B)-float64(a.B))*t),
	}
}

// Caps describes what the terminal can do (PRD TUI-3). 256-colour quantisation
// is not implemented in this first slice; callers degrade to NoColor instead of
// pretending a down-sample happened.
type Caps struct {
	NoColor   bool
	TrueColor bool
}

// Detect reads NO_COLOR and COLORTERM. NO_COLOR with any non-empty value wins.
func Detect() Caps {
	noColor := os.Getenv("NO_COLOR") != ""
	ct := os.Getenv("COLORTERM")
	return Caps{NoColor: noColor, TrueColor: ct == "truecolor" || ct == "24bit"}
}

// Styles are the lipgloss styles for static (non-animation) layout.
type Styles struct {
	Accent lipgloss.Style
	Text   lipgloss.Style
	Dim    lipgloss.Style
	Strong lipgloss.Style
	Focus  lipgloss.Style // bordered input (accent border)
}

// NewStyles builds the static styles for the resolved terminal mode (TUI-3).
// Under NO_COLOR every style is plain.
func NewStyles(caps Caps) Styles {
	return NewStylesForMode(caps, ResolveMode(ModeAuto))
}

// NewStylesForMode builds the static styles for an explicit light or dark mode
// (TUI-3). Under NO_COLOR every style is plain regardless of mode.
func NewStylesForMode(caps Caps, mode Mode) Styles {
	if caps.NoColor {
		plain := lipgloss.NewStyle()
		return Styles{Accent: plain, Text: plain, Dim: plain, Strong: plain,
			Focus: lipgloss.NewStyle().Border(lipgloss.RoundedBorder())}
	}
	if ResolveMode(mode) == ModeLight {
		return Styles{
			Accent: lipgloss.NewStyle().Foreground(LightAccent.Lip()),
			Text:   lipgloss.NewStyle().Foreground(LightText.Lip()),
			Dim:    lipgloss.NewStyle().Foreground(LightTextDim.Lip()),
			Strong: lipgloss.NewStyle().Foreground(LightTextStrong.Lip()).Bold(true),
			Focus: lipgloss.NewStyle().
				Border(lipgloss.RoundedBorder()).
				BorderForeground(LightAccent.Lip()),
		}
	}
	return Styles{
		Accent: lipgloss.NewStyle().Foreground(Accent.Lip()),
		Text:   lipgloss.NewStyle().Foreground(Text.Lip()),
		Dim:    lipgloss.NewStyle().Foreground(TextDim.Lip()),
		Strong: lipgloss.NewStyle().Foreground(TextStrong.Lip()).Bold(true),
		Focus: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(Accent.Lip()),
	}
}

// Diff colours derive from the same palette (TUI-4): added text on a
// success-container tint, removed on an error-container tint.
var (
	DiffAdd           = OK
	DiffAddBG         = Color{0x18, 0x33, 0x1F}
	DiffRemove        = Danger
	DiffRemoveBG      = Color{0x3F, 0x24, 0x20}
	LightDiffAdd      = LightOK
	LightDiffAddBG    = Color{0xE6, 0xF4, 0xEA}
	LightDiffRemove   = LightDanger
	LightDiffRemoveBG = Color{0xFC, 0xE8, 0xE6}
)

// Inline-code and fenced-code container tints for markdown (TUI-2/TUI-3):
// TextStrong / LightTextStrong on these keep WCAG-AA contrast.
var (
	CodeBG      = Color{0x26, 0x2A, 0x33}
	LightCodeBG = Color{0xEC, 0xEE, 0xF1}
)
