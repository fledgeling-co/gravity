package edit

import (
	"strconv"
	"strings"

	"github.com/fledgeling-co/gravity/internal/errs"
)

// Dialect is the edit tool shape a session is served (EDIT-5). A session uses
// exactly one; which one Gemini 4 is served by default is unknown and chosen per
// session, not mixed within a session.
type Dialect string

const (
	// DialectEdit is the newer `edit` tool: Target/Replacement/AllowMultiple,
	// applied by ApplyEdits.
	DialectEdit Dialect = "edit"
	// DialectReplaceFileContent is the line-ranged `replace_file_content` tool:
	// TargetContent/ReplacementContent/StartLine/EndLine, applied by
	// ApplyLineEdits.
	DialectReplaceFileContent Dialect = "replace_file_content"
)

// Valid reports whether d is a known dialect.
func (d Dialect) Valid() bool {
	return d == DialectEdit || d == DialectReplaceFileContent
}

// LineEdit is one replacement in the `replace_file_content` dialect (EDIT-5).
// StartLine and EndLine are 1-based and inclusive. TargetContent, when non-empty,
// must equal the current text of that line range exactly, so a stale range is
// caught before it overwrites the wrong lines.
type LineEdit struct {
	StartLine          int
	EndLine            int
	TargetContent      string
	ReplacementContent string
}

// ApplyLineEdits applies line-ranged edits to content (EDIT-5). Edits are applied
// from the bottom of the file up so earlier line numbers stay valid as later
// ranges change length. A range outside the file, inverted, or whose
// TargetContent disagrees with the current lines fails rather than guessing.
func ApplyLineEdits(content string, edits []LineEdit) (string, error) {
	lines := splitKeepTrailing(content)
	// validate every edit against the ORIGINAL line numbers before mutating
	for i, e := range edits {
		if e.StartLine < 1 || e.EndLine < e.StartLine || e.EndLine > len(lines) {
			return "", errs.New(errs.ReasonEditTargetNotUnique, "line range out of bounds",
				map[string]string{"edit": strconv.Itoa(i),
					"start": strconv.Itoa(e.StartLine), "end": strconv.Itoa(e.EndLine),
					"lines": strconv.Itoa(len(lines))})
		}
		if e.TargetContent != "" {
			have := strings.Join(lines[e.StartLine-1:e.EndLine], "\n")
			if have != strings.TrimRight(e.TargetContent, "\n") {
				return "", errs.New(errs.ReasonEditStaleRead,
					"replace_file_content target does not match the current line range",
					map[string]string{"edit": strconv.Itoa(i),
						"start": strconv.Itoa(e.StartLine), "end": strconv.Itoa(e.EndLine)})
			}
		}
	}
	// apply bottom-up so indices stay valid; reject overlapping ranges first so
	// earlier replacements cannot shift or corrupt later ranges (or panic).
	ordered := append([]LineEdit(nil), edits...)
	sortByStartDesc(ordered)
	for i := 1; i < len(ordered); i++ {
		if ordered[i].EndLine >= ordered[i-1].StartLine {
			return "", errs.New(errs.ReasonEditTargetNotUnique, "overlapping line edit ranges",
				map[string]string{
					"first_start":  strconv.Itoa(ordered[i].StartLine),
					"first_end":    strconv.Itoa(ordered[i].EndLine),
					"second_start": strconv.Itoa(ordered[i-1].StartLine),
					"second_end":   strconv.Itoa(ordered[i-1].EndLine),
				})
		}
	}
	for _, e := range ordered {
		repl := splitKeepTrailing(e.ReplacementContent)
		if e.ReplacementContent == "" {
			repl = nil // an empty replacement deletes the range
		}
		next := append([]string{}, lines[:e.StartLine-1]...)
		next = append(next, repl...)
		next = append(next, lines[e.EndLine:]...)
		lines = next
	}
	return strings.Join(lines, "\n"), nil
}

// splitKeepTrailing splits on "\n" without dropping a trailing empty field, so a
// round trip through strings.Join is exact.
func splitKeepTrailing(s string) []string {
	if s == "" {
		return []string{""}
	}
	return strings.Split(s, "\n")
}

func sortByStartDesc(edits []LineEdit) {
	for i := 1; i < len(edits); i++ {
		for j := i; j > 0 && edits[j].StartLine > edits[j-1].StartLine; j-- {
			edits[j], edits[j-1] = edits[j-1], edits[j]
		}
	}
}
