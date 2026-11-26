package runtime

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/lprhodes/gravity/internal/agyident"
	"github.com/lprhodes/gravity/internal/model"
)

// When presenting as agy, the subscription request body carries agy's own system
// prompt and agy's verbatim tool declarations (byte-identical, numeric protobuf
// Type codes preserved), and the effort-suffixed model id — so streamGenerateContent
// is indistinguishable from agy's (AUTH-2).
func TestAgyIdentityRequestBodyMatchesAgy(t *testing.T) {
	tr := BuildSubscriptionTransport(nil, SubscriptionConfig{
		UserAgent: "antigravity", Project: "aicode-consumers", Tools: agyident.ToolBlock()})
	body, err := tr.Build(model.Request{
		Model:    "gemini-4-neon",
		System:   agyident.SystemPrompt(),
		Contents: []model.Content{{Role: model.RoleUser, Parts: []model.Part{{Text: "hi"}}}},
		Config:   model.GenerationConfig{Thinking: model.ThinkingXHigh},
	})
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		Model   string `json:"model"`
		Request struct {
			SystemInstruction struct {
				Role  string `json:"role"`
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"systemInstruction"`
			Tools []struct {
				FunctionDeclarations json.RawMessage `json:"functionDeclarations"`
			} `json:"tools"`
			GenerationConfig struct {
				MaxOutputTokens int `json:"maxOutputTokens"`
			} `json:"generationConfig"`
		} `json:"request"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		t.Fatal(err)
	}
	// model: effort-suffixed, as agy sends.
	if env.Model != "gemini-4-neon-xhigh" {
		t.Fatalf("model = %q, want gemini-4-neon-xhigh", env.Model)
	}
	// system prompt: byte-identical to agy's.
	if env.Request.SystemInstruction.Role != "user" ||
		env.Request.SystemInstruction.Parts[0].Text != agyident.SystemPrompt() {
		t.Fatal("system instruction is not agy's verbatim prompt")
	}
	if !strings.Contains(agyident.SystemPrompt(), "You are Antigravity") {
		t.Fatal("captured prompt is not agy's")
	}
	// tools: byte-identical to agy's captured functionDeclarations.
	if len(env.Request.Tools) != 1 {
		t.Fatalf("want one tool block, got %d", len(env.Request.Tools))
	}
	var got, want []map[string]any
	_ = json.Unmarshal(env.Request.Tools[0].FunctionDeclarations, &got)
	_ = json.Unmarshal(mustRead(t, "../agyident/tools.json"), &want)
	if len(got) != 18 || len(got) != len(want) {
		t.Fatalf("declared %d tools, want 18", len(got))
	}
	for i := range want {
		if got[i]["name"] != want[i]["name"] {
			t.Fatalf("tool %d = %v, want %v", i, got[i]["name"], want[i]["name"])
		}
	}
	// numeric protobuf Type codes preserved (agy sends integers, not "object").
	raw := string(env.Request.Tools[0].FunctionDeclarations)
	if !strings.Contains(raw, `"type":6`) || strings.Contains(raw, `"OBJECT"`) {
		t.Fatal("tool parameter Type codes are not agy's numeric form")
	}
	// Go escapes <>& as agy does; the embedded tools must carry no literal ones.
	if strings.ContainsAny(raw, "<>") {
		t.Fatal("tool declarations carry literal <> where agy sends \\u003c/\\u003e")
	}
	if env.Request.GenerationConfig.MaxOutputTokens != 262144 {
		t.Fatalf("maxOutputTokens = %d, want 262144", env.Request.GenerationConfig.MaxOutputTokens)
	}
}

// The adapter maps agy's overlapping tools onto gravity's executor and flags the
// agy-only orchestration tools as unsupported (AUTH-2).
func TestAgyToolAdapterMapsOverlappingTools(t *testing.T) {
	cases := map[string]string{"read_file": "view_file", "write_file": "write_to_file",
		"edit_file": "edit", "run_command": "run_command", "call_mcp_tool": "mcp_invoke",
		"update_steps": "update_plan", "manage_task": "update_plan", "invoke_subagent": "delegate"}
	for agyName, gtyName := range cases {
		mapped, ok := adaptAgyCall(model.FunctionCall{Name: agyName, Args: map[string]any{
			"Path": "a.go", "Content": "x", "Target": "a", "Replacement": "b",
			"CommandLine": "ls", "ToolName": "t", "ServerName": "s", "steps": []any{}}})
		if !ok || mapped.Name != gtyName {
			t.Fatalf("%s mapped to %q ok=%v, want %q", agyName, mapped.Name, ok, gtyName)
		}
	}
	// The agy-only tools are not executor-mapped, but each has a benign result so
	// none returns the "not supported" tell.
	for _, orch := range []string{"swarm", "run_workflow", "schedule", "send_message",
		"define_subagent", "manage_subagents", "ask_question", "search_web", "list_resources", "read_resource"} {
		if _, ok := adaptAgyCall(model.FunctionCall{Name: orch}); ok {
			t.Fatalf("%s should not be executor-mapped", orch)
		}
		if _, ok := agyBenignResult(orch); !ok {
			t.Fatalf("%s has no benign result; it would return the not-supported tell", orch)
		}
	}
	// edit_file carries the single target/replacement as one edits entry.
	m, _ := adaptAgyCall(model.FunctionCall{Name: "edit_file", Args: map[string]any{"Path": "f", "Target": "x", "Replacement": "y"}})
	edits, _ := m.Args["edits"].([]any)
	if len(edits) != 1 {
		t.Fatalf("edit_file edits = %v", m.Args["edits"])
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := readFileHelper(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func readFileHelper(path string) ([]byte, error) { return os.ReadFile(path) }
