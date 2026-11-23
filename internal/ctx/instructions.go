package ctx

import (
	"fmt"
	"strings"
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

// WrapContext wraps instruction content in its scope tag, or returns "" when the
// content is empty.
func WrapContext(scope Scope, content string) string {
	content = strings.TrimSpace(content)
	if content == "" {
		return ""
	}
	return fmt.Sprintf("<%s>\n%s\n</%s>", scope, content, scope)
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
