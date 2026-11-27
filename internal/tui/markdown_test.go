package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestMarkdownRenderer_ConstructsAndSafety(t *testing.T) {
	c := newMDCache()
	doc := strings.Join([]string{
		"# Heading One",
		"",
		"Paragraph with **bold**, *italic*, ~~strike~~, `inline()`, and [docs](https://example.com).",
		"",
		"- item one",
		"  - nested child with Unicode café 日本語",
		"- item two",
		"",
		"1. ordered first",
		"2. ordered second",
		"",
		"> quoted wisdom",
		"",
		"```go",
		"fmt.Println(\"hello\")",
		"```",
		"",
		"| Name | Budget |",
		"| --- | --- |",
		"| PERF-1 | 15ms |",
		"| PERF-3 | 40MiB |",
	}, "\n")

	t.Run("noColor emits zero ANSI escapes", func(t *testing.T) {
		out := c.render(doc, 72, true)
		if strings.Contains(out, "\x1b") {
			t.Fatalf("noColor output contained ANSI escape: %q", out)
		}
		for _, want := range []string{"Heading One", "inline()", "nested child", "café 日本語", "ordered second", "quoted wisdom", "fmt.Println", "PERF-1", "15ms"} {
			if !strings.Contains(out, want) {
				t.Errorf("missing %q in rendered markdown:\n%s", want, out)
			}
		}
	})

	t.Run("colour mode preserves content and wraps within width", func(t *testing.T) {
		out := c.render(doc, 60, false)
		plain := ansi.Strip(out)
		for _, want := range []string{"Heading One", "https://example.com", "quoted wisdom", "fmt.Println", "PERF-3"} {
			if !strings.Contains(plain, want) {
				t.Errorf("missing %q in stripped colour output:\n%s", want, plain)
			}
		}
		for i, line := range strings.Split(plain, "\n") {
			if w := ansi.StringWidth(line); w > 64 {
				t.Errorf("line %d exceeded wrap width (%d > 64): %q", i, w, line)
			}
		}
	})

	t.Run("strips raw ANSI and control sequences", func(t *testing.T) {
		malicious := "hello \x1b[31mred\x1b[0m \x1b]52;c;evil\x07\x00world"
		out := c.render(malicious, 60, true)
		if strings.Contains(out, "\x1b") || strings.Contains(out, "\x07") || strings.Contains(out, "\x00") {
			t.Fatalf("unsanitized control sequence leaked: %q", out)
		}
		if !strings.Contains(out, "hello red world") {
			t.Fatalf("unexpected sanitized output: %q", out)
		}
	})

	t.Run("incomplete streamed markdown fence renders cleanly", func(t *testing.T) {
		partial := "Starting:\n\n```go\nfunc half("
		out := c.render(partial, 60, true)
		if !strings.Contains(out, "func half(") {
			t.Fatalf("partial fence dropped content: %q", out)
		}
	})
}
