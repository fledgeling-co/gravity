// Package gemapi is the Gemini API tool catalog (PRD §8.7): the high-value tools
// are native Go and registered unconditionally, the long-tail media tools shell
// out to the gemini-api CLI only when it is present or media is enabled (GAPI-1).
// Each tool is reachable as a TUI slash command and as a policy-gated agent tool
// (GAPI-2); generated media is written to the session directory (GAPI-5).
package gemapi

import (
	"fmt"
	"path/filepath"
	"strings"
)

// Tool is a Gemini API tool.
type Tool struct {
	Name   string
	Slash  string
	Native bool // native Go (in-process) vs shell-out to the gemini-api CLI
}

// nativeTools are registered unconditionally in both modes (GAPI-1).
var nativeTools = []Tool{
	{"generate", "/generate", true},
	{"analyze", "/analyze", true},
	{"image", "/image", true},
	{"files", "/files", true},
	{"models", "/models", true},
	{"research", "/research", true}, // Deep Research managed agent (GAPI-3)
}

// mediaTools are off by default and register only when the gemini-api CLI is
// detected or media is explicitly enabled (GAPI-1).
var mediaTools = []Tool{
	{"tts", "/tts", false},
	{"music", "/music", false},
	{"video", "/video", false},
	{"transcribe", "/transcribe", false},
}

// Registered returns the Gemini API tools to register given whether the
// gemini-api CLI was detected and whether media tools were explicitly enabled
// (GAPI-1). Native tools are always present; media tools only when available.
func Registered(cliDetected, enableMedia bool) []Tool {
	out := append([]Tool{}, nativeTools...)
	if cliDetected || enableMedia {
		out = append(out, mediaTools...)
	}
	return out
}

// BySlash returns the tool for a slash command (GAPI-2).
func BySlash(cmd string) (Tool, bool) {
	for _, t := range append(append([]Tool{}, nativeTools...), mediaTools...) {
		if t.Slash == cmd {
			return t, true
		}
	}
	return Tool{}, false
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			return true
		}
	}
	return false
}

func cleanMediaSegment(s, fallback string) string {
	s = strings.TrimSpace(s)
	if s == "" || hasControlChar(s) {
		return fallback
	}
	s = strings.ReplaceAll(s, "\\", "/")
	s = filepath.Base(s)
	if s == "" || s == "." || s == ".." || s == string(filepath.Separator) || strings.ContainsAny(s, "/\\") {
		return fallback
	}
	return s
}

func validateMediaSegment(kind, s string) error {
	s = strings.TrimSpace(s)
	if s == "" || s == "." || s == ".." || hasControlChar(s) || strings.ContainsAny(s, "/\\") {
		return fmt.Errorf("invalid media %s %q", kind, s)
	}
	return nil
}

// SafeMediaOutputPath validates tool and name as single path segments and
// returns a path strictly contained under <sessionDir>/media/<tool>/<name>.
func SafeMediaOutputPath(sessionDir, tool, name string) (string, error) {
	if err := validateMediaSegment("tool", tool); err != nil {
		return "", err
	}
	if err := validateMediaSegment("name", name); err != nil {
		return "", err
	}
	return filepath.Join(sessionDir, "media", strings.TrimSpace(tool), strings.TrimSpace(name)), nil
}

// MediaOutputPath is where a generated media file is written (GAPI-5): under the
// session directory, so its path can be returned to the caller. Both tool and
// name are confined to single path segments so traversal inputs (like "..")
// cannot escape <sessionDir>/media.
func MediaOutputPath(sessionDir, tool, name string) string {
	return filepath.Join(sessionDir, "media", cleanMediaSegment(tool, "media"), cleanMediaSegment(name, "output"))
}
