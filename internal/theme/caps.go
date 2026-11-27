package theme

import (
	"math"
	"os"
	"strconv"
	"strings"
)

// WCAG contrast (TUI-17) and terminal colour-depth / theme detection (TUI-3).

func linearize(v uint8) float64 {
	s := float64(v) / 255
	if s <= 0.03928 {
		return s / 12.92
	}
	return math.Pow((s+0.055)/1.055, 2.4)
}

// RelativeLuminance is the WCAG relative luminance of a colour.
func RelativeLuminance(c Color) float64 {
	return 0.2126*linearize(c.R) + 0.7152*linearize(c.G) + 0.0722*linearize(c.B)
}

// ContrastRatio is the WCAG contrast ratio between two colours (1–21) (TUI-17).
func ContrastRatio(a, b Color) float64 {
	la, lb := RelativeLuminance(a), RelativeLuminance(b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

// WCAG thresholds (TUI-17).
const (
	ContrastBodyText = 4.5 // normal text
	ContrastLarge    = 3.0 // large text and UI glyphs
)

// Depth is the terminal's colour capability (TUI-3).
type Depth int

const (
	DepthNone      Depth = iota // NO_COLOR
	Depth16                     // the 16 ANSI colours
	Depth256                    // the 256-colour cube
	DepthTrueColor              // 24-bit
)

// DetectDepth reads NO_COLOR, COLORTERM and TERM to pick a colour depth (TUI-3).
func DetectDepth() Depth {
	if os.Getenv("NO_COLOR") != "" {
		return DepthNone
	}
	ct := os.Getenv("COLORTERM")
	if ct == "truecolor" || ct == "24bit" {
		return DepthTrueColor
	}
	if strings.Contains(os.Getenv("TERM"), "256") {
		return Depth256
	}
	return Depth16
}

// Mode is light or dark (TUI-3).
type Mode string

const (
	ModeAuto  Mode = "auto"
	ModeLight Mode = "light"
	ModeDark  Mode = "dark"
)

// DetectTerminalMode infers light vs dark terminal background without stalling
// launch on a blocking OSC 11 round-trip (preserving PERF-2 <=100ms): it reads
// the standard COLORFGBG "<fg>;<bg>" variable exported by terminals such as
// iTerm2/rxvt/Konsole (bg >= 7 denotes a light background), defaulting to dark.
func DetectTerminalMode() Mode {
	raw := strings.TrimSpace(os.Getenv("COLORFGBG"))
	if raw == "" {
		return ModeDark
	}
	parts := strings.Split(raw, ";")
	bg, err := strconv.Atoi(strings.TrimSpace(parts[len(parts)-1]))
	if err != nil {
		return ModeDark
	}
	if bg == 7 || bg == 15 || (bg >= 7 && bg != 8) {
		return ModeLight
	}
	return ModeDark
}

// ResolveMode resolves the theme mode (TUI-3): an explicit light/dark override
// wins; auto consults DetectTerminalMode (defaulting to dark when unset).
func ResolveMode(override Mode) Mode {
	switch override {
	case ModeLight:
		return ModeLight
	case ModeDark:
		return ModeDark
	default:
		return DetectTerminalMode()
	}
}
