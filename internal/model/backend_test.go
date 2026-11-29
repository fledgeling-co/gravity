package model

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestEndpointURLs(t *testing.T) {
	u := StreamGenerateContentURL(CloudCodeHost)
	if !strings.Contains(u, "v1internal:streamGenerateContent") || !strings.Contains(u, "alt=sse") {
		t.Errorf("stream URL = %q", u)
	}
	if !strings.Contains(LoadCodeAssistURL(CloudCodeHost), "loadCodeAssist") {
		t.Error("bootstrap URL")
	}
	if !strings.Contains(FetchAvailableModelsURL(CloudCodeDailyHost), "daily-cloudcode-pa") {
		t.Error("daily host")
	}
}

func TestBackendMetered(t *testing.T) {
	if BackendSubscription.Metered() {
		t.Error("subscription is not metered")
	}
	if !BackendAPIKey.Metered() || !BackendVertex.Metered() {
		t.Error("api-key/vertex are metered")
	}
}

// AUTH-10: the envelope wraps the generateContent body with its labels.
func TestEnvelope(t *testing.T) {
	r := Request{
		Model:    "gemini-4-argon",
		System:   "be precise",
		Contents: []Content{{Role: RoleUser, Parts: []Part{{Text: "hi"}}}},
		Config:   GenerationConfig{MaxOutputTokens: 32768, Thinking: ThinkingXHigh},
	}
	env := NewEnvelope(r, EnvelopeParams{
		Project: "proj-1", SessionID: "sess", CascadeID: "casc", TrajectoryID: "traj",
		EpochMs: 1234, ContentCount: 1, PriorModelCalls: 0, ModelEnum: "gemini-4-argon",
	})
	b, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	json.Unmarshal(b, &got)

	// top-level agy shape
	if got["userAgent"] != "antigravity" || got["requestType"] != "agent" || got["model"] != "gemini-4-argon" {
		t.Errorf("top level = %v", got)
	}
	if got["project"] != "proj-1" {
		t.Errorf("project = %v", got["project"])
	}
	if got["requestId"] != "agent/casc/1234/traj/1" {
		t.Errorf("requestId = %v", got["requestId"])
	}
	req := got["request"].(map[string]any)
	if req["sessionId"] != "sess" {
		t.Errorf("sessionId = %v", req["sessionId"])
	}
	sys := req["systemInstruction"].(map[string]any)
	if sys["role"] != "user" {
		t.Errorf("systemInstruction role = %v", sys["role"])
	}
	gc := req["generationConfig"].(map[string]any)
	if gc["maxOutputTokens"].(float64) != 32768 {
		t.Errorf("maxOutputTokens = %v", gc["maxOutputTokens"])
	}
	tc := gc["thinkingConfig"].(map[string]any)
	if tc["includeThoughts"] != true || tc["thinkingLevel"].(float64) != 100 {
		t.Errorf("thinkingConfig = %v (xhigh must serialise to 100)", tc)
	}
	labels := req["labels"].(map[string]any)
	if labels["model_enum"] != "gemini-4-argon" || labels["request_id"] != "traj-0" {
		t.Errorf("labels = %v", labels)
	}
	if labels["used_non_gemini_model"] != "false" || labels["used_claude"] != "false" {
		t.Errorf("a gemini call must label used_non_gemini_model=false, used_claude=false: %v", labels)
	}
	if labels["cascade_id"] != "casc" || labels["last_step_index"] != "0" {
		t.Errorf("labels ids = %v", labels)
	}
}

// MODEL-6: the model client's timeout is at least 15 minutes.
func TestModel6(t *testing.T) {
	if HTTPTimeout < 15*time.Minute || clientOrDefault(nil).Timeout < 15*time.Minute {
		t.Error("the model HTTP client should time out no sooner than 15 minutes")
	}
}

// b2-001: APIKeyStreamURL / BuildAPIKeyStreamURL validate and escape modelID.
func TestAPIKeyStreamURLValidation(t *testing.T) {
	u, err := BuildAPIKeyStreamURL(GeminiAPIHost, "gemini-4-hydrogen")
	if err != nil || u != GeminiAPIHost+"/v1beta/models/gemini-4-hydrogen:streamGenerateContent?alt=sse" {
		t.Fatalf("valid model URL = %q err=%v", u, err)
	}
	for _, bad := range []string{"", ".", "..", "../../v1beta/files#", "a/b", "a\\b", "m?x=1", "m#frag", "bad model", "m\x1b"} {
		if _, err := BuildAPIKeyStreamURL(GeminiAPIHost, bad); err == nil {
			t.Errorf("BuildAPIKeyStreamURL accepted unsafe modelID %q", bad)
		}
		if got := APIKeyStreamURL(GeminiAPIHost, bad); got != "" {
			t.Errorf("APIKeyStreamURL(%q) = %q, want empty fail-closed URL", bad, got)
		}
	}
}
