package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/outcome"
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
	Outcome  string   `json:"outcome"`
	ExitCode int      `json:"exit_code"`
	Model    string   `json:"model,omitempty"`
	Text     string   `json:"text,omitempty"`
	Reason   string   `json:"reason,omitempty"`
	Turns    int      `json:"turns"`
	CostUSD  *float64 `json:"cost_usd,omitempty"`
	Usage    struct {
		Input   int `json:"input"`
		Output  int `json:"output"`
		Cached  int `json:"cached"`
		Thought int `json:"thought,omitempty"`
	} `json:"usage"`
}

func runJSON(ctx context.Context, l *Loop, prompt string, w io.Writer) int {
	res, runErr := l.Run(ctx, prompt)
	out := headlessResult{Outcome: string(res.Outcome), ExitCode: res.Outcome.ExitCode(),
		Model: l.Model, Text: res.Text, Reason: res.Reason, Turns: res.Turns}
	out.Usage.Input = res.Usage.InputTokens
	out.Usage.Output = res.Usage.OutputTokens
	out.Usage.Cached = res.Usage.CachedInputTokens
	out.Usage.Thought = res.Usage.ThoughtTokens
	if c, ok := l.usageCost(res.Usage); ok {
		out.CostUSD = &c
	}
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

// usageCost computes the dollar cost of u using l.Price when configured,
// falling back to the built-in model registry for l.Model so json,
// structured json, and stream-json modes report consistent pricing.
func (l *Loop) usageCost(u model.Usage) (float64, bool) {
	if l == nil || u.Total() <= 0 {
		return 0, false
	}
	if l.Price != nil {
		return u.Cost(*l.Price), true
	}
	if m, ok := model.NewRegistry().Get(l.Model); ok {
		return u.Cost(m.Price), true
	}
	return 0, false
}

// runStreamJSON emits every event of the run as it happens (CLI-6) via the
// shared stream-json driver in stream_in.go so single-turn and multi-turn paths
// cannot drift.
func runStreamJSON(ctx context.Context, l *Loop, prompt string, w io.Writer) int {
	res, runErr := runLoopStreamJSON(ctx, l, prompt, w, 0, nil)
	if runErr != nil {
		return outcome.ExitError
	}
	return res.Outcome.ExitCode()
}
