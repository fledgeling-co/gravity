package tui

import "strings"

// Glyphs are Gravity's small fixed glyph set with ASCII fallbacks (TUI-12), used
// so a terminal that cannot render them still shows meaning, and so state is
// never carried by colour alone (TUI-18).
type Glyph struct {
	Unicode string
	ASCII   string
	Label   string // the word form, so meaning survives without colour or glyph
}

var glyphs = map[string]Glyph{
	"ok":       {"✓", "[ok]", "done"},
	"fail":     {"✗", "[x]", "failed"},
	"active":   {"●", "*", "active"},
	"inactive": {"○", "o", "pending"},
	"running":  {"◐", "~", "running"},
	"expand":   {"▸", ">", "expand"},
	"more":     {"⋯", "...", "more"},
}

// G returns a glyph in Unicode, or its ASCII fallback when the terminal cannot
// render Unicode (TUI-12).
func G(name string, ascii bool) string {
	g, ok := glyphs[name]
	if !ok {
		return ""
	}
	if ascii {
		return g.ASCII
	}
	return g.Unicode
}

// Label returns a glyph's word form (TUI-18): a state's meaning in text.
func Label(name string) string {
	return glyphs[name].Label
}

// SlashCommands are the built-in slash commands (TUI-14, §16.3).
var SlashCommands = []string{
	"/plan", "/mode", "/model", "/think", "/jobs", "/agents", "/rewind", "/fork",
	"/compact", "/resume", "/cost", "/usage", "/account", "/research", "/image", "/tts",
	"/video", "/analyze", "/transcribe", "/files", "/mcp", "/plugins", "/skills", "/policy", "/help",
}

// IsSlashCommand reports whether s is a built-in slash command (TUI-14).
func IsSlashCommand(s string) bool {
	for _, c := range SlashCommands {
		if c == s {
			return true
		}
	}
	return false
}

// MatchSlash returns the built-in commands that start with the given prefix, for
// the command palette's filter (TUI-14).
func MatchSlash(prefix string) []string {
	var out []string
	for _, c := range SlashCommands {
		if strings.HasPrefix(c, prefix) {
			out = append(out, c)
		}
	}
	return out
}
