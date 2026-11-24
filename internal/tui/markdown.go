package tui

import (
	"strings"
	"sync"

	"github.com/charmbracelet/glamour"
	gansi "github.com/charmbracelet/glamour/ansi"
	"github.com/charmbracelet/glamour/styles"
)

// Model text is markdown and is rendered with Glamour (TUI-5), styled to the
// working palette (TUI-2): body text, emphasis, the Gemini-blue accent for links,
// and code on a lifted surface. Renderers are cached per width.

type mdCache struct {
	mu sync.Mutex
	r  map[int]*glamour.TermRenderer
}

func newMDCache() *mdCache { return &mdCache{r: map[int]*glamour.TermRenderer{}} }

func sp(s string) *string { return &s }
func up(u uint) *uint     { return &u }
func bp(b bool) *bool     { return &b }

// paletteStyle is Glamour's dark style re-coloured to the TUI-2 palette with no
// document margin, so model text aligns with the rest of the transcript.
func paletteStyle() gansi.StyleConfig {
	s := styles.DarkStyleConfig
	s.Document.Margin = up(0)
	s.Document.BlockPrefix = ""
	s.Document.BlockSuffix = ""
	s.Document.Color = sp("#9AA0A6")
	s.Paragraph.Color = sp("#9AA0A6")
	s.Heading.Color = sp("#C7CBD1")
	s.Heading.Bold = bp(true)
	s.H1.Prefix, s.H1.Suffix = "", ""
	s.H1.BackgroundColor = nil
	s.H1.Color = sp("#C7CBD1")
	s.H2.Prefix, s.H3.Prefix, s.H4.Prefix, s.H5.Prefix, s.H6.Prefix = "", "", "", "", ""
	s.Strong.Color = sp("#C7CBD1")
	s.Strong.Bold = bp(true)
	s.Code.Color = sp("#C7CBD1")
	s.Code.BackgroundColor = sp("#262A33")
	s.Link.Color = sp("#8AB4F8")
	s.LinkText.Color = sp("#8AB4F8")
	s.HorizontalRule.Color = sp("#6B7079")
	s.CodeBlock.Margin = up(2)
	return s
}

// render returns text rendered as markdown at width, trimmed of the blank lines
// Glamour adds around a document. Plain text when colour is off or rendering
// fails, so a reply is never lost to a renderer problem.
func (c *mdCache) render(text string, width int, noColor bool) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	if width < 20 {
		width = 20
	}
	c.mu.Lock()
	r, ok := c.r[width]
	if !ok {
		var err error
		opts := []glamour.TermRendererOption{glamour.WithWordWrap(width)}
		if noColor {
			opts = append(opts, glamour.WithStandardStyle("notty"))
		} else {
			opts = append(opts, glamour.WithStyles(paletteStyle()))
		}
		r, err = glamour.NewTermRenderer(opts...)
		if err != nil {
			c.mu.Unlock()
			return text
		}
		c.r[width] = r
	}
	c.mu.Unlock()
	out, err := r.Render(text)
	if err != nil {
		return text
	}
	lines := strings.Split(strings.Trim(out, "\n"), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " ")
	}
	return strings.Join(lines, "\n")
}
