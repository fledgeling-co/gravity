package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/lprhodes/gravity/internal/outcome"
	"github.com/lprhodes/gravity/internal/protocol"
)

// Headless runs (CLI-4 `gty -p`): one prompt, no TUI, output in one of three
// formats, and a §7.2 outcome mapped to a CLI-5 exit code. The loop is the same
// one the TUI drives; only the rendering differs (§5.3: the headless printer, the
// TUI and the ACP server are three renderers of one event stream).

// OutputFormat is --output-format (CLI-4).
type OutputFormat string

const (
	FormatText       OutputFormat = "text"        // the final reply text only
	FormatJSON       OutputFormat = "json"        // one machine-readable result object
	FormatStreamJSON OutputFormat = "stream-json" // one JSON event per line (CLI-6)
)

// ValidFormat reports whether f is a known output format.
func ValidFormat(f OutputFormat) bool {
	return f == FormatText || f == FormatJSON || f == FormatStreamJSON
}

// RunHeadless runs the loop for one prompt and writes the result to w in the
// chosen format, returning the CLI-5 exit code (CLI-5). In stream-json mode the
// loop's OnText and a protocol.Writer emit events as they happen; in text and
// json modes the output is written once at the end. The caller builds l with a
// real or fake transport; this function is format and exit-code logic only.
func RunHeadless(ctx context.Context, l *Loop, prompt string, format OutputFormat, w io.Writer) int {
	switch format {
	case FormatStreamJSON:
		return runStreamJSON(ctx, l, prompt, w)
	case FormatJSON:
		return runJSON(ctx, l, prompt, w)
	default: // text
		return runText(ctx, l, prompt, w)
	}
}

func runText(ctx context.Context, l *Loop, prompt string, w io.Writer) int {
	res, err := l.Run(ctx, prompt)
	if err != nil {
		fmt.Fprintln(w, "error:", err)
		return outcome.ExitError
	}
	if res.Text != "" {
		fmt.Fprintln(w, res.Text)
	}
	if res.Reason != "" && res.Outcome != outcome.Done {
		fmt.Fprintf(w, "[%s] %s\n", res.Outcome, res.Reason)
	}
	return res.Outcome.ExitCode()
}

// headlessResult is the json-mode object.
type headlessResult struct {
	Outcome  string `json:"outcome"`
	ExitCode int    `json:"exit_code"`
	Text     string `json:"text,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Turns    int    `json:"turns"`
	Usage    struct {
		Input  int `json:"input"`
		Output int `json:"output"`
		Cached int `json:"cached"`
	} `json:"usage"`
}

func runJSON(ctx context.Context, l *Loop, prompt string, w io.Writer) int {
	res, runErr := l.Run(ctx, prompt)
	out := headlessResult{Outcome: string(res.Outcome), ExitCode: res.Outcome.ExitCode(),
		Text: res.Text, Reason: res.Reason, Turns: res.Turns}
	out.Usage.Input = res.Usage.InputTokens
	out.Usage.Output = res.Usage.OutputTokens
	out.Usage.Cached = res.Usage.CachedInputTokens
	if runErr != nil {
		out.Outcome = string(outcome.Error)
		out.ExitCode = outcome.ExitError
		out.Reason = runErr.Error()
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
	return out.ExitCode
}

func runStreamJSON(ctx context.Context, l *Loop, prompt string, w io.Writer) int {
	pw := protocol.NewWriter(w)
	turn := 0
	_ = pw.TurnStart(turn)
	// stream model text as it arrives
	l.OnText = func(s string) { _ = pw.ModelDelta(turn, s) }
	res, runErr := l.Run(ctx, prompt)
	if res.Usage.Total() > 0 {
		_ = pw.Usage(turn, res.Usage.InputTokens, res.Usage.CachedInputTokens, res.Usage.OutputTokens, res.Usage.ThoughtTokens, 0)
	}
	o := res.Outcome
	if runErr != nil {
		o = outcome.Error
	}
	_ = pw.Outcome(turn, string(o), o.ExitCode())
	return o.ExitCode()
}
