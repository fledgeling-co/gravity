package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/fledgeling-co/gravity/internal/theme"
)

// Line diffs (TUI-4, TUI-8): an edit's receipt shows +added −removed and expands
// to the changed lines, numbered, with whole-line bands — added on a green
// container tone, removed on a red one — from the same palette as the rest of
// the screen.

// DiffLine is one line of a diff: ' ' context, '+' added, '-' removed, with its
// line number in the old and the new file (0 when absent from that side).
type DiffLine struct {
	Kind     byte
	Old, New int
	Text     string
}

// maxDiffCells bounds the LCS table; past it the diff degrades to "replace all"
// rather than spending quadratic memory on a huge file.
const maxDiffCells = 4_000_000

// LineDiff computes a line diff of before → after by longest common subsequence.
func LineDiff(before, after string) []DiffLine {
	a, b := splitLines(before), splitLines(after)
	n, m := len(a), len(b)
	if n*m > maxDiffCells {
		var out []DiffLine
		for i, l := range a {
			out = append(out, DiffLine{Kind: '-', Old: i + 1, Text: l})
		}
		for j, l := range b {
			out = append(out, DiffLine{Kind: '+', New: j + 1, Text: l})
		}
		return out
	}
	// lcs[i][j] = LCS length of a[i:], b[j:]
	lcs := make([][]int32, n+1)
	for i := range lcs {
		lcs[i] = make([]int32, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else if lcs[i+1][j] >= lcs[i][j+1] {
				lcs[i][j] = lcs[i+1][j]
			} else {
				lcs[i][j] = lcs[i][j+1]
			}
		}
	}
	var out []DiffLine
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case a[i] == b[j]:
			out = append(out, DiffLine{Kind: ' ', Old: i + 1, New: j + 1, Text: a[i]})
			i++
			j++
		case lcs[i+1][j] >= lcs[i][j+1]:
			out = append(out, DiffLine{Kind: '-', Old: i + 1, Text: a[i]})
			i++
		default:
			out = append(out, DiffLine{Kind: '+', New: j + 1, Text: b[j]})
			j++
		}
	}
	for ; i < n; i++ {
		out = append(out, DiffLine{Kind: '-', Old: i + 1, Text: a[i]})
	}
	for ; j < m; j++ {
		out = append(out, DiffLine{Kind: '+', New: j + 1, Text: b[j]})
	}
	return out
}

func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.TrimSuffix(s, "\n")
	return strings.Split(s, "\n")
}

// DiffStats counts the added and removed lines.
func DiffStats(d []DiffLine) (added, removed int) {
	for _, l := range d {
		switch l.Kind {
		case '+':
			added++
		case '-':
			removed++
		}
	}
	return
}

// diffContext is how many unchanged lines are kept around each change.
const diffContext = 2

// renderDiff renders the changed hunks of d, numbered and banded to width, at
// most max lines; omitted regions show as ⋯. The first line carries the ⎿
// receipt connector.
func (m Model) diffBands() (addBand, delBand lipgloss.Style) {
	if m.caps.NoColor {
		return lipgloss.NewStyle(), lipgloss.NewStyle()
	}
	if m.lightTheme() {
		return lipgloss.NewStyle().Foreground(theme.LightDiffAdd.Lip()).Background(theme.LightDiffAddBG.Lip()),
			lipgloss.NewStyle().Foreground(theme.LightDiffRemove.Lip()).Background(theme.LightDiffRemoveBG.Lip())
	}
	return lipgloss.NewStyle().Foreground(theme.DiffAdd.Lip()).Background(theme.DiffAddBG.Lip()),
		lipgloss.NewStyle().Foreground(theme.DiffRemove.Lip()).Background(theme.DiffRemoveBG.Lip())
}

func (m Model) renderDiff(d []DiffLine, width, max int) []string {
	keep := make([]bool, len(d))
	for i, l := range d {
		if l.Kind != ' ' {
			for k := i - diffContext; k <= i+diffContext; k++ {
				if k >= 0 && k < len(d) {
					keep[k] = true
				}
			}
		}
	}
	addBand, delBand := m.diffBands()
	bandW := width - 5
	if bandW > 96 {
		bandW = 96
	}
	var out []string
	skipped := false
	for i, l := range d {
		if !keep[i] {
			skipped = true
			continue
		}
		if skipped && len(out) > 0 {
			out = append(out, m.st.Dim.Render("        ⋯"))
		}
		skipped = false
		num := l.New
		if l.Kind == '-' {
			num = l.Old
		}
		row := fmt.Sprintf("%5d %c %s", num, l.Kind, cleanLine(l.Text))
		if lipgloss.Width(row) > bandW {
			row = ansi.Truncate(row, bandW-1, "…")
		}
		row += strings.Repeat(" ", max0(bandW-lipgloss.Width(row)))
		switch l.Kind {
		case '+':
			row = addBand.Render(row)
		case '-':
			row = delBand.Render(row)
		default:
			row = m.st.Dim.Render(row)
		}
		out = append(out, row)
		if len(out) >= max {
			if rest := len(d) - i - 1; rest > 0 {
				out = append(out, m.st.Dim.Render(fmt.Sprintf("        … %d more lines", rest)))
			}
			break
		}
	}
	for i := range out {
		if i == 0 {
			out[i] = m.st.Dim.Render("  ⎿ ") + out[i]
		} else {
			out[i] = "    " + out[i]
		}
	}
	return out
}

func max0(n int) int {
	if n < 0 {
		return 0
	}
	return n
}
