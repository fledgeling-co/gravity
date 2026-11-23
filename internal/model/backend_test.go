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
		Config:   GenerationConfig{MaxOutputTokens: 32768},
	}
	env := NewEnvelope("sess", "casc", "traj", "req-1", r, 1234)
	b, err := json.Marshal(env)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	json.Unmarshal(b, &got)
	if got["sessionId"] != "sess" {
		t.Errorf("sessionId = %v", got["sessionId"])
	}
	mi := got["modelInfo"].(map[string]any)
	if mi["modelEnum"] != "gemini-4-argon" || mi["maxOutputTokens"].(float64) != 32768 {
		t.Errorf("modelInfo = %v", mi)
	}
	labels := got["labels"].(map[string]any)
	if labels["model_enum"] != "gemini-4-argon" || labels["request_id"] != "req-1" {
		t.Errorf("labels = %v", labels)
	}
}

// MODEL-6: timeouts and background decode threshold.
func TestModel6(t *testing.T) {
	if HTTPTimeout < 15*time.Minute {
		t.Error("HTTP timeout should be at least 15 minutes")
	}
	if !NeedsBackgroundDecode(70000) || NeedsBackgroundDecode(1000) {
		t.Error("background decode threshold wrong")
	}
}
