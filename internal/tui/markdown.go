package tui

import (
	"bytes"
	"fmt"
	"strings"
	"sync"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"

	"github.com/fledgeling-co/gravity/internal/theme"
)

// Model text is markdown rendered directly via goldmark + lipgloss styled to
// the TUI-2/TUI-4 palette (ADR: docs/decisions/2026-11-27-perf1-rss-vs-glamour.html).
// Constructing the parser lazily under sync.Once keeps `gty --version` free of
// markdown/highlighter init allocations so PERF-1 (<=15 ms, <=15 MiB RSS) holds
// in a single binary.

var (
	mdParserOnce sync.Once
	mdParser     goldmark.Markdown
)

func getMDParser() goldmark.Markdown {
	mdParserOnce.Do(func() {
		mdParser = goldmark.New(goldmark.WithExtensions(extension.GFM))
	})
	return mdParser
}

type mdCacheKey struct {
	text    string
	width   int
	noColor bool
	light   bool
}

type mdCache struct {
	mu      sync.Mutex
	entries map[mdCacheKey]string
}

func newMDCache() *mdCache { return &mdCache{entries: map[mdCacheKey]string{}} }

type mdStyles struct {
	noColor bool
	body    lipgloss.Style
	heading lipgloss.Style
	strong  lipgloss.Style
	emph    lipgloss.Style
	strike  lipgloss.Style
	code    lipgloss.Style
	fence   lipgloss.Style
	lang    lipgloss.Style
	link    lipgloss.Style
	dim     lipgloss.Style
	rule    lipgloss.Style
}

func newMDStyles(noColor, light bool) mdStyles {
	if noColor {
		plain := lipgloss.NewStyle()
		return mdStyles{
			noColor: true,
			body:    plain,
			heading: plain,
			strong:  plain,
			emph:    plain,
			strike:  plain,
			code:    plain,
			fence:   plain,
			lang:    plain,
			link:    plain,
			dim:     plain,
			rule:    plain,
		}
	}
	// Dark and light palettes both come from internal/theme so markdown keeps
	// WCAG-AA contrast on either surface (TUI-1/TUI-3).
	text, strong, dim, outline, accent := theme.Text, theme.TextStrong, theme.TextDim, theme.Outline, theme.Accent
	codeBG := theme.CodeBG
	if light {
		text, strong, dim, outline, accent = theme.LightText, theme.LightTextStrong, theme.LightTextDim, theme.LightOutline, theme.LightAccent
		codeBG = theme.LightCodeBG
	}
	return mdStyles{
		body:    lipgloss.NewStyle().Foreground(text.Lip()),
		heading: lipgloss.NewStyle().Foreground(strong.Lip()).Bold(true),
		strong:  lipgloss.NewStyle().Foreground(strong.Lip()).Bold(true),
		emph:    lipgloss.NewStyle().Foreground(text.Lip()).Italic(true),
		strike:  lipgloss.NewStyle().Foreground(dim.Lip()).Strikethrough(true),
		code:    lipgloss.NewStyle().Foreground(strong.Lip()).Background(codeBG.Lip()),
		fence:   lipgloss.NewStyle().Foreground(strong.Lip()).Background(codeBG.Lip()),
		lang:    lipgloss.NewStyle().Foreground(dim.Lip()),
		link:    lipgloss.NewStyle().Foreground(accent.Lip()).Underline(true),
		dim:     lipgloss.NewStyle().Foreground(dim.Lip()),
		rule:    lipgloss.NewStyle().Foreground(outline.Lip()),
	}
}

func (s mdStyles) paint(st lipgloss.Style, txt string) string {
	if s.noColor || txt == "" {
		return txt
	}
	return st.Render(txt)
}

// sanitizeMD strips every 7-bit/8-bit terminal escape sequence (CSI, OSC,
// DCS, SOS, PM, APC — terminated or not), unsafe control characters, bidi
// controls and non-printable runes while keeping newlines and tabs, so model
// output cannot smuggle ANSI codes or parameter fragments into the transcript.
func sanitizeMD(in string) string { return sanitizeTerminal(in, mdSanitizeOpts) }

var mdSanitizeOpts = sanitizeOpts{Newline: "\n", Tab: "    ", KeepInvalid: true, PrintableOnly: true}

// render returns text rendered as markdown at width for the dark palette,
// trimmed of leading/trailing blank lines. Under noColor it emits zero ANSI
// escape sequences.
func (c *mdCache) render(input string, width int, noColor bool) string {
	return c.renderMode(input, width, noColor, false)
}

// renderMode is render for an explicit palette polarity; light selects the
// WCAG-AA light tokens. Polarity is part of the cache key so a mid-session
// /theme switch never serves markdown styled for the other surface.
func (c *mdCache) renderMode(input string, width int, noColor, light bool) string {
	if strings.TrimSpace(input) == "" {
		return ""
	}
	if width < 20 {
		width = 20
	}
	key := mdCacheKey{text: input, width: width, noColor: noColor, light: light && !noColor}
	c.mu.Lock()
	if cached, ok := c.entries[key]; ok {
		c.mu.Unlock()
		return cached
	}
	c.mu.Unlock()

	safe := sanitizeMD(input)
	src := []byte(safe)
	doc := getMDParser().Parser().Parse(text.NewReader(src))

	r := &mdRenderer{
		src:   src,
		width: width,
		st:    newMDStyles(noColor, light),
	}
	out := r.renderNode(doc)
	lines := strings.Split(strings.Trim(out, "\n"), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " ")
	}
	result := strings.Join(lines, "\n")

	c.mu.Lock()
	if len(c.entries) >= 128 {
		c.entries = map[mdCacheKey]string{}
	}
	c.entries[key] = result
	c.mu.Unlock()
	return result
}

type mdRenderer struct {
	src   []byte
	width int
	st    mdStyles
}

func (r *mdRenderer) renderNode(n ast.Node) string {
	var blocks []string
	for child := n.FirstChild(); child != nil; child = child.NextSibling() {
		if b := r.renderBlock(child, 0); b != "" {
			blocks = append(blocks, b)
		}
	}
	return strings.Join(blocks, "\n\n")
}

func (r *mdRenderer) renderBlock(n ast.Node, indent int) string {
	avail := r.width - indent
	if avail < 16 {
		avail = 16
	}
	switch v := n.(type) {
	case *ast.Heading:
		txt := strings.TrimSpace(r.renderInlines(v, r.st.heading))
		return wrapStyled(txt, avail)
	case *ast.Paragraph:
		txt := strings.TrimSpace(r.renderInlines(v, r.st.body))
		return wrapStyled(txt, avail)
	case *ast.TextBlock:
		txt := strings.TrimSpace(r.renderInlines(v, r.st.body))
		return wrapStyled(txt, avail)
	case *ast.FencedCodeBlock:
		lang := strings.TrimSpace(string(v.Language(r.src)))
		return r.renderCodeBlock(collectLines(v, r.src), lang, avail)
	case *ast.CodeBlock:
		return r.renderCodeBlock(collectLines(v, r.src), "", avail)
	case *ast.List:
		return r.renderList(v, indent)
	case *ast.Blockquote:
		return r.renderBlockquote(v, indent)
	case *ast.ThematicBreak:
		n := avail
		if n > 60 {
			n = 60
		}
		return r.st.paint(r.st.rule, strings.Repeat("─", n))
	case *extast.Table:
		return r.renderTable(v, avail)
	case *ast.HTMLBlock:
		txt := strings.TrimSpace(collectLines(v, r.src))
		return wrapStyled(r.st.paint(r.st.body, txt), avail)
	default:
		if n.HasChildren() {
			var sub []string
			for c := n.FirstChild(); c != nil; c = c.NextSibling() {
				if b := r.renderBlock(c, indent); b != "" {
					sub = append(sub, b)
				}
			}
			return strings.Join(sub, "\n")
		}
		return ""
	}
}

func (r *mdRenderer) renderCodeBlock(code, lang string, avail int) string {
	code = strings.TrimRight(code, "\n")
	rawLines := strings.Split(code, "\n")
	innerWidth := avail - 4
	if innerWidth < 12 {
		innerWidth = 12
	}
	// Fit box width to longest line (capped at innerWidth) so the lifted
	// background aligns cleanly across rows.
	boxW := 0
	var wrapped []string
	for _, line := range rawLines {
		for _, seg := range wrapPlain(line, innerWidth) {
			wrapped = append(wrapped, seg)
			if w := ansi.StringWidth(seg); w > boxW {
				boxW = w
			}
		}
	}
	if boxW > innerWidth {
		boxW = innerWidth
	}
	var out []string
	if lang != "" {
		out = append(out, "  "+r.st.paint(r.st.lang, lang))
	}
	for _, line := range wrapped {
		if r.st.noColor {
			out = append(out, "  "+line)
			continue
		}
		pad := boxW - ansi.StringWidth(line)
		if pad < 0 {
			pad = 0
		}
		out = append(out, "  "+r.st.paint(r.st.fence, " "+line+strings.Repeat(" ", pad)+" "))
	}
	return strings.Join(out, "\n")
}

func (r *mdRenderer) renderList(l *ast.List, indent int) string {
	var items []string
	num := l.Start
	if num == 0 {
		num = 1
	}
	for item := l.FirstChild(); item != nil; item = item.NextSibling() {
		li, ok := item.(*ast.ListItem)
		if !ok {
			continue
		}
		marker := "• "
		if r.st.noColor {
			marker = "- "
		}
		if l.IsOrdered() {
			marker = fmt.Sprintf("%d. ", num)
			num++
		}
		markerW := ansi.StringWidth(marker)
		var subBlocks []string
		for c := li.FirstChild(); c != nil; c = c.NextSibling() {
			if b := r.renderBlock(c, indent+markerW); b != "" {
				subBlocks = append(subBlocks, b)
			}
		}
		if len(subBlocks) == 0 {
			continue
		}
		joined := strings.Join(subBlocks, "\n")
		lines := strings.Split(joined, "\n")
		pad := strings.Repeat(" ", markerW)
		for i, line := range lines {
			if i == 0 {
				lines[i] = r.st.paint(r.st.dim, marker) + line
			} else {
				lines[i] = pad + line
			}
		}
		items = append(items, strings.Join(lines, "\n"))
	}
	return strings.Join(items, "\n")
}

func (r *mdRenderer) renderBlockquote(bq *ast.Blockquote, indent int) string {
	var parts []string
	for c := bq.FirstChild(); c != nil; c = c.NextSibling() {
		if b := r.renderBlock(c, indent+2); b != "" {
			parts = append(parts, b)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	bar := r.st.paint(r.st.rule, "│ ")
	if r.st.noColor {
		bar = "| "
	}
	lines := strings.Split(strings.Join(parts, "\n\n"), "\n")
	for i, l := range lines {
		lines[i] = bar + l
	}
	return strings.Join(lines, "\n")
}

func (r *mdRenderer) renderTable(tbl *extast.Table, avail int) string {
	var rows [][]string
	isHeader := []bool{}
	for row := tbl.FirstChild(); row != nil; row = row.NextSibling() {
		var cells []string
		hdr := false
		if _, ok := row.(*extast.TableHeader); ok {
			hdr = true
		}
		cellStyle := r.st.body
		if hdr {
			cellStyle = r.st.heading
		}
		for cell := row.FirstChild(); cell != nil; cell = cell.NextSibling() {
			cells = append(cells, strings.TrimSpace(r.renderInlines(cell, cellStyle)))
		}
		rows = append(rows, cells)
		isHeader = append(isHeader, hdr)
	}
	if len(rows) == 0 {
		return ""
	}
	cols := 0
	for _, row := range rows {
		if len(row) > cols {
			cols = len(row)
		}
	}
	widths := make([]int, cols)
	for _, row := range rows {
		for j, cell := range row {
			if w := ansi.StringWidth(cell); w > widths[j] {
				widths[j] = w
			}
		}
	}
	// Cap column widths proportionally if total exceeds avail.
	sepW := 3 * (cols - 1)
	total := sepW
	for _, w := range widths {
		total += w
	}
	if total > avail && cols > 0 {
		maxCol := (avail - sepW) / cols
		if maxCol < 6 {
			maxCol = 6
		}
		for j := range widths {
			if widths[j] > maxCol {
				widths[j] = maxCol
			}
		}
	}
	sep := r.st.paint(r.st.rule, " │ ")
	if r.st.noColor {
		sep = " | "
	}
	var out []string
	for i, row := range rows {
		parts := make([]string, cols)
		for j := 0; j < cols; j++ {
			cell := ""
			if j < len(row) {
				cell = row[j]
			}
			w := ansi.StringWidth(cell)
			if w > widths[j] {
				cell = ansi.Truncate(cell, widths[j], "…")
				w = ansi.StringWidth(cell)
			}
			pad := widths[j] - w
			if pad < 0 {
				pad = 0
			}
			parts[j] = cell + strings.Repeat(" ", pad)
		}
		out = append(out, strings.Join(parts, sep))
		if isHeader[i] {
			dashes := make([]string, cols)
			for j, w := range widths {
				if w < 1 {
					w = 1
				}
				dashes[j] = strings.Repeat("─", w)
			}
			joiner := "─┼─"
			if r.st.noColor {
				joiner = "-+-"
			}
			out = append(out, r.st.paint(r.st.rule, strings.Join(dashes, joiner)))
		}
	}
	return strings.Join(out, "\n")
}

func (r *mdRenderer) renderInlines(n ast.Node, base lipgloss.Style) string {
	var b strings.Builder
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		r.writeInline(&b, c, base)
	}
	return b.String()
}

func (r *mdRenderer) writeInline(b *strings.Builder, n ast.Node, base lipgloss.Style) {
	switch v := n.(type) {
	case *ast.Text:
		seg := string(v.Segment.Value(r.src))
		b.WriteString(r.st.paint(base, seg))
		if v.HardLineBreak() {
			b.WriteByte('\n')
		} else if v.SoftLineBreak() {
			b.WriteByte(' ')
		}
	case *ast.String:
		b.WriteString(r.st.paint(base, string(v.Value)))
	case *ast.CodeSpan:
		var raw bytes.Buffer
		for c := v.FirstChild(); c != nil; c = c.NextSibling() {
			if t, ok := c.(*ast.Text); ok {
				raw.Write(t.Segment.Value(r.src))
			}
		}
		txt := raw.String()
		if r.st.noColor {
			b.WriteByte('`')
			b.WriteString(txt)
			b.WriteByte('`')
		} else {
			b.WriteString(r.st.paint(r.st.code, " "+txt+" "))
		}
	case *ast.Emphasis:
		st := r.st.emph
		if v.Level >= 2 {
			st = r.st.strong
		}
		b.WriteString(r.renderInlines(v, st))
	case *extast.Strikethrough:
		b.WriteString(r.renderInlines(v, r.st.strike))
	case *extast.TaskCheckBox:
		if v.IsChecked {
			b.WriteString(r.st.paint(r.st.strong, "[x] "))
		} else {
			b.WriteString(r.st.paint(r.st.dim, "[ ] "))
		}
	case *ast.Link:
		label := r.renderInlines(v, r.st.link)
		dest := string(v.Destination)
		b.WriteString(label)
		plainLabel := strings.TrimSpace(ansi.Strip(label))
		if dest != "" && dest != plainLabel {
			b.WriteString(r.st.paint(r.st.dim, " ("+dest+")"))
		}
	case *ast.AutoLink:
		url := string(v.URL(r.src))
		b.WriteString(r.st.paint(r.st.link, url))
	case *ast.Image:
		alt := strings.TrimSpace(r.renderInlines(v, r.st.dim))
		if alt == "" {
			alt = string(v.Destination)
		}
		b.WriteString(r.st.paint(r.st.dim, "["+alt+"]"))
	case *ast.RawHTML:
		var raw bytes.Buffer
		for i := 0; i < v.Segments.Len(); i++ {
			s := v.Segments.At(i)
			raw.Write(s.Value(r.src))
		}
		b.WriteString(r.st.paint(base, raw.String()))
	default:
		if n.HasChildren() {
			b.WriteString(r.renderInlines(n, base))
		}
	}
}

func collectLines(n ast.Node, src []byte) string {
	var b strings.Builder
	lines := n.Lines()
	for i := 0; i < lines.Len(); i++ {
		seg := lines.At(i)
		b.Write(seg.Value(src))
	}
	return b.String()
}

func wrapStyled(s string, width int) string {
	if s == "" || width <= 0 {
		return s
	}
	return ansi.Wordwrap(s, width, "")
}

func wrapPlain(s string, width int) []string {
	if width <= 0 || ansi.StringWidth(s) <= width {
		return []string{s}
	}
	var out []string
	cur := strings.Builder{}
	curW := 0
	for _, r := range s {
		rw := ansi.StringWidth(string(r))
		if curW+rw > width && curW > 0 {
			out = append(out, cur.String())
			cur.Reset()
			curW = 0
		}
		cur.WriteRune(r)
		curW += rw
	}
	if cur.Len() > 0 || len(out) == 0 {
		out = append(out, cur.String())
	}
	return out
}
