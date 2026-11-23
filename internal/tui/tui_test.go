package tui

import (
	"strings"
	"testing"
)

// TUI-12: glyphs have ASCII fallbacks and word labels.
func TestGlyphs(t *testing.T) {
	if G("ok", false) != "✓" || G("ok", true) != "[ok]" {
		t.Error("ok glyph/fallback wrong")
	}
	if Label("fail") != "failed" {
		t.Error("fail label wrong")
	}
	if G("nope", false) != "" {
		t.Error("unknown glyph should be empty")
	}
}

// TUI-14: the built-in slash commands.
func TestSlashCommands(t *testing.T) {
	if !IsSlashCommand("/model") || !IsSlashCommand("/help") {
		t.Error("known slash commands not recognised")
	}
	if IsSlashCommand("/nope") {
		t.Error("unknown slash command recognised")
	}
	m := MatchSlash("/mo")
	if len(m) == 0 {
		t.Error("filter should match /model, /mode")
	}
	for _, c := range m {
		if !strings.HasPrefix(c, "/mo") {
			t.Errorf("filter returned %q", c)
		}
	}
}

// TUI-8: tool-call receipt, diff classification, topic heading.
func TestReceiptAndDiff(t *testing.T) {
	call, res := RenderReceipt("Update", "routes/auth.ts", "+18 −0", true)
	if !strings.HasPrefix(call, "⏺ Update(") || !strings.Contains(res, "⎿") {
		t.Errorf("receipt wrong: %q / %q", call, res)
	}
	if !strings.Contains(res, "ctrl+o") {
		t.Error("expandable receipt should carry the expand hint")
	}
	if ClassifyDiffLine("  16  + added") != DiffAdd {
		t.Error("added line not classified")
	}
	if ClassifyDiffLine("  18  − removed") != DiffRemove {
		t.Error("removed line not classified")
	}
	if ClassifyDiffLine("  15    context") != DiffContext {
		t.Error("context line not classified")
	}
	if !strings.Contains(RenderTopicHeading("Verifying"), "Verifying") {
		t.Error("topic heading missing title")
	}
}

// TUI-7: the status line carries all its fields, labelled (TUI-18).
func TestStatusRender(t *testing.T) {
	s := Status{Account: "luke·NH3", Model: "argon", Thinking: "high", Mode: "accept-edits",
		Sandbox: "bwrap", ViewPct: 24, QuotaFraction: 0.83, CachedPct: 71, Tokens: 41000, Dollars: 0.13}
	out := s.Render()
	for _, want := range []string{"argon", "accept-edits", "sandbox bwrap", "ctx 24%", "quota 83%", "cache 71%", "41k tok", "$0.13"} {
		if !strings.Contains(out, want) {
			t.Errorf("status line missing %q: %q", want, out)
		}
	}
}
