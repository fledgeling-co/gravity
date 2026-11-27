package ctx

import (
	"strings"
	"testing"
)

// CTX-4: compaction triggers over budget.
func TestShouldCompact(t *testing.T) {
	if ShouldCompact(100_000, 0) {
		t.Error("under the default budget should not compact")
	}
	if !ShouldCompact(200_000, 0) {
		t.Error("over the default budget should compact")
	}
	if !ShouldCompact(100, 50) {
		t.Error("over an explicit budget should compact")
	}
}

// CTX-5: compaction keeps the most recent ~30% verbatim.
func TestCompactionSplit(t *testing.T) {
	replace, keep := CompactionSplit(100, KeepRecentFraction)
	if keep != 30 || replace != 70 {
		t.Errorf("split = replace %d keep %d, want 70/30", replace, keep)
	}
	// at least one kept
	replace, keep = CompactionSplit(2, KeepRecentFraction)
	if keep < 1 || replace+keep != 2 {
		t.Errorf("should keep at least one and partition 2: replace=%d keep=%d", replace, keep)
	}
	if r, k := CompactionSplit(0, KeepRecentFraction); r != 0 || k != 0 {
		t.Error("empty view splits to zero")
	}
}

// CTX-7: instruction hierarchy, project last (precedence), empties omitted.
func TestAssembleInstructions(t *testing.T) {
	out := AssembleInstructions("global rules", "ext rules", "project rules")
	g := strings.Index(out, "global rules")
	e := strings.Index(out, "ext rules")
	p := strings.Index(out, "project rules")
	if !(g < e && e < p) {
		t.Errorf("order wrong: g=%d e=%d p=%d", g, e, p)
	}
	if !strings.Contains(out, "<project_context>") {
		t.Error("missing project scope tag")
	}
	// empty scopes omitted
	only := AssembleInstructions("", "", "just project")
	if strings.Contains(only, "global_context") || strings.Contains(only, "extension_context") {
		t.Error("empty scopes should be omitted")
	}
	if WrapContext(ScopeGlobal, "   ") != "" {
		t.Error("blank content should wrap to empty")
	}
}
