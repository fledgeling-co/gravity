package gemapi

import (
	"testing"
)

// GAPI-3: Deep Research creates a background interaction on the public API as an
// AGENT — the body carries "agent" (not "model") and no tools (the agent owns its
// own), the shape the live Interactions API expects.
func TestCreateResearchBody(t *testing.T) {
	b := CreateResearchBody("what changed in Go 1.26", false)
	if b["agent"] != DeepResearchStandard || b["background"] != true {
		t.Errorf("body wrong: %+v", b)
	}
	if b["input"] != "what changed in Go 1.26" {
		t.Errorf("input not carried: %+v", b)
	}
	if _, ok := b["model"]; ok {
		t.Error("body must not send 'model' — Deep Research runs as an agent")
	}
	if _, ok := b["tools"]; ok {
		t.Error("body must not send 'tools' — the agent owns its built-in tools")
	}
	if DeepResearchModel(true) != DeepResearchMax {
		t.Error("--max should pick the max agent")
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
	if req.Header.Get("Api-Revision") != InteractionsRevision {
		t.Errorf("missing Api-Revision header: the Interactions shape is versioned by it, got %q", req.Header.Get("Api-Revision"))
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
	if !StatusCompleted.Terminal() || !StatusFailed.Terminal() || !StatusCancelled.Terminal() {
		t.Error("completed/failed/cancelled are terminal")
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
	// b2-001: PollRequest and AgentRequest reject path traversal / injection.
	for _, bad := range []string{"..", ".", "../credentials/1", "a/b", "a?b=1", "a#frag", "a\x1b"} {
		if _, err := PollRequest("key", bad); err == nil {
			t.Errorf("PollRequest accepted unsafe id %q", bad)
		}
		if _, err := AgentRequest("key", "GET", ResourceEnvironment, bad, ""); err == nil {
			t.Errorf("AgentRequest accepted unsafe id %q", bad)
		}
	}
}
