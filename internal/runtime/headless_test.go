package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/model/modeltest"
	"github.com/fledgeling-co/gravity/internal/outcome"
)

// CLI-4/CLI-5: text mode prints the reply and returns the outcome's exit code.
func TestHeadlessText(t *testing.T) {
	l, _ := newLoop(t, []modeltest.Turn{modeltest.Text("All done.")})
	var buf bytes.Buffer
	code := RunHeadless(context.Background(), l, "do it", FormatText, &buf)
	if code != outcome.ExitDone {
		t.Errorf("exit = %d, want 0", code)
	}
	if !strings.Contains(buf.String(), "All done.") {
		t.Errorf("output = %q", buf.String())
	}
}

// json mode emits one machine-readable object with the outcome and exit code.
func TestHeadlessJSON(t *testing.T) {
	l, dir := newLoop(t, []modeltest.Turn{
		modeltest.Call("write_to_file", map[string]any{"path": "x", "content": "y"}),
		modeltest.Text("made it"),
	})
	_ = dir
	var buf bytes.Buffer
	code := RunHeadless(context.Background(), l, "make x", FormatJSON, &buf)
	var r headlessResult
	if err := json.Unmarshal(buf.Bytes(), &r); err != nil {
		t.Fatalf("not valid json: %v\n%s", err, buf.String())
	}
	if r.Outcome != "done_unverified" || r.ExitCode != outcome.ExitDoneUnverified || code != r.ExitCode {
		t.Errorf("result = %+v (code %d)", r, code)
	}
	if r.Model == "" {
		t.Errorf("expected model in headless json result: %+v", r)
	}
}

func TestHeadlessJSONIncludesModelAndCost(t *testing.T) {
	turn := modeltest.Text("ok")
	turn.Usage = &model.Usage{InputTokens: 1_000_000, OutputTokens: 100_000}
	l, _ := newLoop(t, []modeltest.Turn{turn})
	l.Model = "gemini-4-hydrogen"
	var buf bytes.Buffer
	code := RunHeadless(context.Background(), l, "cost check", FormatJSON, &buf)
	if code != outcome.ExitDone {
		t.Fatalf("code=%d", code)
	}
	var r headlessResult
	if err := json.Unmarshal(buf.Bytes(), &r); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if r.Model != "gemini-4-hydrogen" {
		t.Fatalf("model=%q, want gemini-4-hydrogen", r.Model)
	}
	// gemini-4-hydrogen: $1.50/M input + $7.50/M output = $2.25
	if r.CostUSD == nil || *r.CostUSD < 2.24 || *r.CostUSD > 2.26 {
		t.Fatalf("cost_usd=%v, want ~2.25", r.CostUSD)
	}
}

// stream-json emits one JSON object per line, including the terminal outcome.
func TestHeadlessStreamJSON(t *testing.T) {
	l, _ := newLoop(t, []modeltest.Turn{modeltest.Text("streamed reply")})
	var buf bytes.Buffer
	code := RunHeadless(context.Background(), l, "go", FormatStreamJSON, &buf)
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	var sawOutcome, sawTurnStart bool
	for _, ln := range lines {
		var e map[string]any
		if err := json.Unmarshal([]byte(ln), &e); err != nil {
			t.Fatalf("line not json: %q", ln)
		}
		switch e["type"] {
		case "turn_start":
			sawTurnStart = true
		case "outcome":
			sawOutcome = true
		}
	}
	if !sawTurnStart || !sawOutcome {
		t.Errorf("stream missing events:\n%s", buf.String())
	}
	if code != outcome.ExitDone {
		t.Errorf("exit = %d", code)
	}
}

func TestValidFormat(t *testing.T) {
	for _, f := range []OutputFormat{FormatText, FormatJSON, FormatStreamJSON} {
		if !ValidFormat(f) {
			t.Errorf("%s should be valid", f)
		}
	}
	if ValidFormat("yaml") {
		t.Error("yaml is not a headless output format")
	}
}
