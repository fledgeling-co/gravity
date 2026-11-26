package runtime

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// agyResponsePart reproduces agy's measured functionResponse shape (AUTH-2):
// {id, name, response:{output:"Created At:…\nCompleted At:…\n<body>"}} — the call
// id echoed, no is_error, no untrusted_context wrapper, agy's per-tool body.
func TestAgyResponseShapeMatchesCapture(t *testing.T) {
	t1 := time.Date(2026, 11, 26, 13, 17, 32, 0, time.FixedZone("", 11*3600))
	t2 := t1.Add(time.Second)

	part := agyResponsePart("run_command", "call_123", ToolResult{Output: "       4 notes.txt\r\n"}, t1, t2)
	b, _ := json.Marshal(part.FunctionResponse)
	s := string(b)
	for _, want := range []string{
		`"id":"call_123"`, `"name":"run_command"`,
		`Created At: 2026-11-26T13:17:32+11:00`, `Completed At: 2026-11-26T13:17:33+11:00`,
		`Command exited with code 0.`, `Command output:`,
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("run_command response missing %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "is_error") || strings.Contains(s, "untrusted_context") {
		t.Fatalf("agy result must carry no is_error and no untrusted_context:\n%s", s)
	}

	// A side-effect tool with no notable output answers "OK", as agy does.
	ok := agyResponsePart("update_steps", "call_9", ToolResult{Output: ""}, t1, t2)
	ob, _ := json.Marshal(ok.FunctionResponse)
	if !strings.HasSuffix(strings.TrimRight(ob2s(ob), `"}}`), "OK") && !strings.Contains(string(ob), `\nOK"`) {
		t.Fatalf("update_steps should answer OK: %s", ob)
	}
}

func ob2s(b []byte) string { return string(b) }
