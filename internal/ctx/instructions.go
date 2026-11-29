package ctx

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/fledgeling-co/gravity/internal/untrusted"
)

// Instruction-file hierarchy (CTX-7). Instruction files load global → extension →
// project and are wrapped in scope tags; project takes precedence, which Gemini
// CLI expresses by placing it last.

// Scope is an instruction scope, used as its wrapping tag (CTX-7).
type Scope string

const (
	ScopeGlobal    Scope = "global_context"
	ScopeExtension Scope = "extension_context"
	ScopeProject   Scope = "project_context"
)

var contextFramingTagRe = regexp.MustCompile(`(?i)<\s*/?\s*(global_context|extension_context|project_context|directory_instructions|compacted_context)\b`)

// neutralizeContextBody defuses both core untrusted framing tags (including
// <system_note>, <user_request>, <pasted_content>, <untrusted_context>) and
// context/compaction wrapper tags so untrusted repo instructions or paths
// cannot break out of their block or forge trusted instructions (SEC-3).
func neutralizeContextBody(s string) string {
	s = untrusted.Neutralize(s)
	return contextFramingTagRe.ReplaceAllStringFunc(s, func(m string) string {
		return "&lt;" + m[1:]
	})
}

// WrapContext wraps instruction content in its scope tag, or returns "" when the
// content is empty. Framing tags inside content are neutralized (SEC-3).
func WrapContext(scope Scope, content string) string {
	content = strings.TrimSpace(content)
	if content == "" {
		return ""
	}
	safe := neutralizeContextBody(content)
	if scope != "" && scope != ScopeGlobal && scope != ScopeExtension && scope != ScopeProject {
		customRe := regexp.MustCompile(`(?i)<\s*/?\s*` + regexp.QuoteMeta(string(scope)) + `\b`)
		safe = customRe.ReplaceAllStringFunc(safe, func(m string) string {
			return "&lt;" + m[1:]
		})
	}
	return fmt.Sprintf("<%s>\n%s\n</%s>", scope, safe, scope)
}

// AssembleInstructions orders the three scopes global → extension → project so
// project instructions take precedence (CTX-7). Empty scopes are omitted. The
// result goes in the first user turn, not the system instruction (CTX-1).
func AssembleInstructions(global, extension, project string) string {
	var parts []string
	for _, p := range []struct {
		scope   Scope
		content string
	}{
		{ScopeGlobal, global},
		{ScopeExtension, extension},
		{ScopeProject, project},
	} {
		if w := WrapContext(p.scope, p.content); w != "" {
			parts = append(parts, w)
		}
	}
	return strings.Join(parts, "\n\n")
}
