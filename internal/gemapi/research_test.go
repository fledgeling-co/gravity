package gemapi

import (
	"encoding/json"
	"testing"
)

// GAPI-3: Deep Research creates a background interaction on the public API with
// the right model and built-in tools.
func TestCreateResearchBody(t *testing.T) {
	b := CreateResearchBody("what changed in Go 1.26", false)
	if b["model"] != DeepResearchStandard || b["background"] != true {
		t.Errorf("body wrong: %+v", b)
	}
	if DeepResearchModel(true) != DeepResearchMax {
		t.Error("--max should pick the max model")
	}
	tools, _ := json.Marshal(b["tools"])
	for _, want := range []string{"google_search", "url_context", "code_execution"} {
		if !containsJSON(string(tools), want) {
			t.Errorf("built-in tool %q should be on by default", want)
		}
	}
}

func TestResearchRequestsUsePublicAPI(t *testing.T) {
	req, err := CreateResearchRequest("key", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	if req.URL.String() != InteractionsBase+"/interactions" {
		t.Errorf("should hit the public Interactions API, got %s", req.URL)
	}
	if req.Header.Get("x-goog-api-key") != "key" {
		t.Error("missing api key header")
	}
	if _, err := CreateResearchRequest("", `{}`); err == nil {
		t.Error("no api key should fail (needs a billed account)")
	}

	poll, err := PollRequest("key", "int-123")
	if err != nil || poll.Method != "GET" {
		t.Fatalf("poll request wrong: %v", err)
	}
}

func TestInteractionStatusTerminal(t *testing.T) {
	if !StatusCompleted.Terminal() || !StatusFailed.Terminal() {
		t.Error("completed/failed are terminal")
	}
	if StatusRunning.Terminal() || StatusQueued.Terminal() {
		t.Error("running/queued are not terminal")
	}
}

// GAPI-4: managed-agent resources and their requests.
func TestAgentResources(t *testing.T) {
	if len(AgentResources) != 4 {
		t.Errorf("expected 4 resources, got %d", len(AgentResources))
	}
	req, err := AgentRequest("key", "GET", ResourceTrigger, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if req.URL.String() != InteractionsBase+"/triggers" {
		t.Errorf("collection url wrong: %s", req.URL)
	}
	one, _ := AgentRequest("key", "GET", ResourceEnvironment, "env-1", "")
	if one.URL.String() != InteractionsBase+"/environments/env-1" {
		t.Errorf("item url wrong: %s", one.URL)
	}
	if _, err := AgentRequest("key", "GET", AgentResource("bogus"), "", ""); err == nil {
		t.Error("unknown resource should fail")
	}
	if _, err := AgentRequest("", "GET", ResourceWebhook, "", ""); err == nil {
		t.Error("no api key should fail")
	}
}

func containsJSON(hay, needle string) bool {
	return len(hay) > 0 && (indexOf(hay, needle) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
