package tui

import (
	"fmt"
	"strings"
)

// Rendering of tool calls, diffs and topic headings in the transcript (TUI-8).

// RenderReceipt renders a tool call as the inline receipt the mock uses: the
// call line (⏺ tool(arg)) and the result line (⎿ summary). A tool with a larger
// result carries an expand hint (TUI-8).
func RenderReceipt(tool, arg, result string, expandable bool) (call, res string) {
	call = fmt.Sprintf("⏺ %s(%s)", tool, arg)
	res = "  ⎿ " + result
	if expandable {
		res += "  ·  ctrl+o to expand"
	}
	return call, res
}

// DiffKind classifies a diff line for rendering (TUI-8): added, removed or
// context, from its leading marker.
type DiffKind string

const (
	DiffAdd     DiffKind = "add"
	DiffRemove  DiffKind = "remove"
	DiffContext DiffKind = "context"
)

// ClassifyDiffLine returns a diff line's kind from its leading +, - or − marker.
func ClassifyDiffLine(line string) DiffKind {
	t := strings.TrimLeft(line, " 0123456789")
	switch {
	case strings.HasPrefix(t, "+"):
		return DiffAdd
	case strings.HasPrefix(t, "-") || strings.HasPrefix(t, "−"):
		return DiffRemove
	default:
		return DiffContext
	}
}

// RenderTopicHeading renders an update_topic call as a transcript section
// heading (TUI-8, PROMPT-7).
func RenderTopicHeading(title string) string {
	return "── " + title + " ──"
}
