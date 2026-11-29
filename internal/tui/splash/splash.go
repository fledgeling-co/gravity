// Package splash renders Gravity's one-off launch sequence (PRD TUI-19): the
// letters of "gravity" are flung to scattered cells and pulled into the wordmark
// while particles fall into the same centre of mass, over a truecolor glow, with
// a single sheen on the settle. Everything is a whole-cell paint — no blur,
// rotation, scale or sub-cell motion — which is the honest terminal ceiling.
//
// The animation is a pure function of the frame index, so it can be rendered to
// ANSI for inspection (`gty splash`) or driven by a Bubble Tea tick.
package splash

import (
	"math"
	"math/rand"
	"strings"

	"github.com/fledgeling-co/gravity/internal/theme"
)

const (
	word = "gravity"
	gap  = 2 // one blank cell between letters

	assembleEnd = 24 // letters/particles have arrived by here
	sheenStart  = 25
	sheenEnd    = 33
	// Total frames, including a short hold on the settled wordmark before handoff.
	totalFrames = 44
)

const glyphs = "·•∙⋅"

// glyphRunes indexes the particle glyphs by rune: indexing the string itself
// yields raw UTF-8 bytes, which widen into mojibake and C1 controls.
var glyphRunes = []rune(glyphs)

type cell struct {
	ch     rune
	fg, bg theme.Color
}

type letter struct {
	ch             rune
	sx, sy, tx, ty float64
	delay          float64
}

type particle struct {
	ch     rune
	sx, sy float64
	start  float64
	dur    float64
}

// Anim is a prepared launch animation for a given cell region.
type Anim struct {
	w, h    int
	letters []letter
	parts   []particle
	cx, cy  float64
}

// New prepares the animation for a w×h cell region. A fixed seed keeps the
// scatter reproducible, so the sequence looks the same every launch.
func New(w, h int) *Anim {
	if w < len(word)*gap+8 {
		w = len(word)*gap + 8
	}
	if h < 10 {
		h = 10
	}
	rng := rand.New(rand.NewSource(7))
	span := (len(word) - 1) * gap
	wrow := float64(h/2 - 1)
	wstart := float64((w - (span + 1)) / 2)
	cx := wstart + float64(span)/2
	cy := wrow

	a := &Anim{w: w, h: h, cx: cx, cy: cy}
	for i, ch := range word {
		ang := rng.Float64() * 2 * math.Pi
		d := 10 + rng.Float64()*16
		sx := clampF(cx+math.Cos(ang)*d, 1, float64(w-2))
		sy := clampF(cy+math.Sin(ang)*d*0.55, 0, float64(h-3))
		a.letters = append(a.letters, letter{
			ch: ch, sx: sx, sy: sy,
			tx: wstart + float64(i*gap), ty: wrow, delay: float64(i) * 0.7,
		})
	}
	for i := 0; i < 20; i++ {
		ang := rng.Float64() * 2 * math.Pi
		d := 14 + rng.Float64()*16
		a.parts = append(a.parts, particle{
			ch:    glyphRunes[rng.Intn(len(glyphRunes))],
			sx:    clampF(cx+math.Cos(ang)*d, 1, float64(w-2)),
			sy:    clampF(cy+math.Sin(ang)*d*0.55, 0, float64(h-2)),
			start: rng.Float64() * 9,
			dur:   13 + rng.Float64()*8,
		})
	}
	return a
}

// Frames is the number of frames in the sequence.
func (a *Anim) Frames() int { return totalFrames }

// Done reports whether frame f is the last.
func (a *Anim) Done(f int) bool { return f >= totalFrames-1 }

func (a *Anim) grid(f int) [][]cell {
	g := make([][]cell, a.h)
	for y := range g {
		g[y] = make([]cell, a.w)
		for x := range g[y] {
			g[y][x] = cell{ch: ' ', fg: theme.Accent, bg: theme.Surface}
		}
	}
	// glow ramps up, then holds
	gi := 0.42
	if f < 24 {
		gi = clampF(float64(f-2)/22, 0, 1) * 0.42
	}
	a.applyGlow(g, gi)

	for _, p := range a.parts {
		t := (float64(f) - p.start) / p.dur
		if t < 0 || t > 1 {
			continue
		}
		e := easeOut(clampF(t, 0, 1))
		x := int(math.Round(p.sx + (a.cx-p.sx)*e))
		y := int(math.Round(p.sy + (a.cy-p.sy)*e))
		if t < 0.82 { // swallowed near the centre
			put(g, x, y, p.ch, theme.Lerp(theme.Spark, theme.Glow, t))
		}
	}

	sweep := -1.0
	if f >= sheenStart && f <= sheenEnd {
		sweep = a.letters[0].tx - 2 + float64((len(word)-1)*gap+4)*float64(f-sheenStart)/float64(sheenEnd-sheenStart)
	}
	for _, l := range a.letters {
		t := clampF((float64(f)-l.delay)/22, 0, 1)
		if t <= 0 {
			continue
		}
		e := easeOut(t)
		x := int(math.Round(l.sx + (l.tx-l.sx)*e))
		y := int(math.Round(l.sy + (l.ty-l.sy)*e))
		fg := theme.Lerp(theme.DimB, theme.Accent, t)
		if sweep >= 0 && math.Abs(l.tx-sweep) <= 1 && t >= 0.99 {
			fg = theme.White
		}
		put(g, x, y, l.ch, fg)
	}
	return g
}

func (a *Anim) applyGlow(g [][]cell, inten float64) {
	if inten <= 0 {
		return
	}
	const rx, ry = 20.0, 5.0
	for y := 0; y < a.h; y++ {
		for x := 0; x < a.w; x++ {
			dx, dy := (float64(x)-a.cx)/rx, (float64(y)-a.cy)/ry
			fall := 1 - math.Hypot(dx, dy)
			if fall > 0 {
				g[y][x].bg = theme.Lerp(theme.Surface, theme.Glow, clampF(fall*inten, 0, 1))
			}
		}
	}
}

// RenderANSI renders frame f to a string of ANSI escapes (truecolor). Under
// NO_COLOR it renders the glyphs without colour. Lines are joined with \n.
func (a *Anim) RenderANSI(f int, caps theme.Caps) string {
	g := a.grid(f)
	var b strings.Builder
	for y, row := range g {
		if caps.NoColor {
			for _, c := range row {
				b.WriteRune(c.ch)
			}
		} else {
			var curFG, curBG theme.Color
			first := true
			for _, c := range row {
				if first || c.fg != curFG || c.bg != curBG {
					b.WriteString(sgr(c.fg, c.bg))
					curFG, curBG, first = c.fg, c.bg, false
				}
				b.WriteRune(c.ch)
			}
			b.WriteString("\x1b[0m")
		}
		if y < len(g)-1 {
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func sgr(fg, bg theme.Color) string {
	return "\x1b[38;2;" + itoa(fg.R) + ";" + itoa(fg.G) + ";" + itoa(fg.B) +
		";48;2;" + itoa(bg.R) + ";" + itoa(bg.G) + ";" + itoa(bg.B) + "m"
}

func put(g [][]cell, x, y int, ch rune, fg theme.Color) {
	if y >= 0 && y < len(g) && x >= 0 && x < len(g[0]) {
		g[y][x].ch = ch
		g[y][x].fg = fg
	}
}

func easeOut(t float64) float64 { return 1 - math.Pow(1-t, 3) }

func clampF(x, lo, hi float64) float64 {
	if x < lo {
		return lo
	}
	if x > hi {
		return hi
	}
	return x
}

func itoa(n uint8) string {
	if n == 0 {
		return "0"
	}
	var buf [3]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
