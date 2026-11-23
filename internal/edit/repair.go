package edit

import "strings"

// Repair is EDIT-6's repair ladder for a failed exact match. When a single Edit's
// Target does not match exactly once, Gravity tries a bounded sequence of rungs
// and reports which rung (if any) resolved it, so the model sees what happened
// rather than an opaque failure. Disabling flexible matching raised edit errors
// 9× in Aider's measurement [O:348], so the rungs matter.
//
// The rungs, in order:
//
//	rung 0  exact          the Target matched exactly once (no repair needed)
//	rung 1  normalized     whitespace-normalized match is unique
//	rung 2  anchored       first+last non-empty Target lines bracket a unique span
//
// A rung applies only when it yields exactly one match; ambiguity never guesses.
type Repair int

const (
	RepairNone       Repair = iota // no single match found at any rung
	RepairExact                    // matched exactly as given
	RepairNormalized               // matched after normalizing indentation/EOL/trailing space
	RepairAnchored                 // matched by first+last line anchors
)

func (r Repair) String() string {
	switch r {
	case RepairExact:
		return "exact"
	case RepairNormalized:
		return "normalized"
	case RepairAnchored:
		return "anchored"
	default:
		return "none"
	}
}

// locate finds the unique [start,end) byte span in content that Target refers to,
// climbing the repair ladder. It returns the span and the rung that found it, or
// RepairNone when no rung yields exactly one match.
func locate(content, target string) (start, end int, rung Repair) {
	// rung 0: exact unique
	if n := strings.Count(content, target); n == 1 {
		i := strings.Index(content, target)
		return i, i + len(target), RepairExact
	} else if n > 1 {
		return 0, 0, RepairExact // caller treats >1 as ambiguous; reported separately
	}

	// rung 1: whitespace-normalized unique
	if s, e, ok := normalizedMatch(content, target); ok {
		return s, e, RepairNormalized
	}

	// rung 2: first+last-line anchors bracket a unique span
	if s, e, ok := anchoredMatch(content, target); ok {
		return s, e, RepairAnchored
	}

	return 0, 0, RepairNone
}

// normalize collapses the differences a model commonly gets wrong: CRLF→LF, tabs
// to a single space-run marker, trailing whitespace per line removed, and leading
// indentation reduced to a presence flag. It is used only to decide uniqueness;
// the real replacement always runs against the original bytes.
func normalize(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	lines := strings.Split(s, "\n")
	for i, ln := range lines {
		ln = strings.TrimRight(ln, " \t")
		ln = strings.TrimLeft(ln, " \t")
		lines[i] = ln
	}
	return strings.Join(lines, "\n")
}

// normalizedMatch reports a unique span in content whose normalized form equals
// the normalized target. It scans line-aligned windows so the returned span is a
// real substring of the original content.
func normalizedMatch(content, target string) (start, end int, ok bool) {
	nt := normalize(target)
	if nt == "" {
		return 0, 0, false
	}
	tLines := strings.Count(nt, "\n") + 1

	lineStarts := []int{0}
	for i := 0; i < len(content); i++ {
		if content[i] == '\n' {
			lineStarts = append(lineStarts, i+1)
		}
	}

	found := 0
	for li := 0; li+tLines <= len(lineStarts); li++ {
		s := lineStarts[li]
		var e int
		if li+tLines < len(lineStarts) {
			e = lineStarts[li+tLines] - 1 // drop the trailing newline of the window
		} else {
			e = len(content)
		}
		if normalize(content[s:e]) == nt {
			found++
			start, end = s, e
			if found > 1 {
				return 0, 0, false
			}
		}
	}
	return start, end, found == 1
}

// anchoredMatch brackets a span by the first and last non-empty lines of target,
// used when the body between them drifted. It applies only when the bracket is
// unique.
func anchoredMatch(content, target string) (start, end int, ok bool) {
	tl := strings.Split(strings.ReplaceAll(target, "\r\n", "\n"), "\n")
	first, last := "", ""
	for _, ln := range tl {
		if strings.TrimSpace(ln) != "" {
			first = strings.TrimSpace(ln)
			break
		}
	}
	for i := len(tl) - 1; i >= 0; i-- {
		if strings.TrimSpace(tl[i]) != "" {
			last = strings.TrimSpace(tl[i])
			break
		}
	}
	if first == "" || last == "" || first == last {
		return 0, 0, false // need two distinct anchors
	}

	// unique first anchor
	fi := indexUniqueLine(content, first)
	li := indexUniqueLine(content, last)
	if fi < 0 || li < 0 || li < fi {
		return 0, 0, false
	}
	// span from the start of the first-anchor line to the end of the last-anchor line
	start = lineStartAt(content, fi)
	end = lineEndAt(content, li)
	return start, end, true
}

// indexUniqueLine returns the byte offset of the single line whose trimmed text
// equals want, or -1 if absent or not unique.
func indexUniqueLine(content, want string) int {
	off, found, at := 0, 0, -1
	for _, ln := range strings.SplitAfter(content, "\n") {
		if strings.TrimSpace(strings.TrimRight(ln, "\n")) == want {
			found++
			at = off
		}
		off += len(ln)
	}
	if found == 1 {
		return at
	}
	return -1
}

func lineStartAt(content string, off int) int { return off }

func lineEndAt(content string, lineOff int) int {
	i := strings.IndexByte(content[lineOff:], '\n')
	if i < 0 {
		return len(content)
	}
	return lineOff + i
}
