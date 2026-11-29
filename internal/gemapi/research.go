// Deep Research managed agent (GAPI-3) and managed-agent plumbing (GAPI-4). Deep
// Research is the one place Gravity uses the public Interactions API
// (/v1beta/interactions), not the generateContent transport: it creates a
// background interaction, polls status to a terminal state, and returns the cited
// report. GAPI-4 exposes the managed-agent resources — environments, credentials,
// webhooks, triggers — under `gty agent`. Live calls need an api-key account with
// billing (AUTH-16); the request/response shapes and the polling state machine
// are exercised here without one, as the transport code is.
package gemapi

import (
	"fmt"
	"net/http"
	"strings"
)

// InteractionsBase is the public Interactions API base (GAPI-3). Deep Research
// never uses the subscription v1internal surface. A var, not a const, so a test
// can point the runner at a fake endpoint.
var InteractionsBase = "https://generativelanguage.googleapis.com/v1beta"

// Deep Research models (GAPI-3).
const (
	DeepResearchStandard = "deep-research-preview-04-2026"
	DeepResearchMax      = "deep-research-max-preview-04-2026"
)

// DeepResearchModel picks the Deep Research agent id for a request (GAPI-3): max
// when --max is set, standard otherwise. It is an agent id, sent as the body's
// "agent" field, not a generateContent model id.
func DeepResearchModel(max bool) string {
	if max {
		return DeepResearchMax
	}
	return DeepResearchStandard
}

// InteractionsRevision is the Interactions API revision gravity targets. The API
// is versioned by this header, and the documented Deep Research shape (agent +
// steps) is this revision; omitting it lets the server pick a default revision
// whose shape may differ.
const InteractionsRevision = "2026-05-20"

// InteractionStatus is the lifecycle of a background interaction (GAPI-3).
type InteractionStatus string

const (
	StatusQueued    InteractionStatus = "queued"
	StatusRunning   InteractionStatus = "running"
	StatusCompleted InteractionStatus = "completed"
	StatusFailed    InteractionStatus = "failed"
	StatusCancelled InteractionStatus = "cancelled"
)

// Terminal reports whether a status needs no further polling (GAPI-3).
func (s InteractionStatus) Terminal() bool {
	return s == StatusCompleted || s == StatusFailed || s == StatusCancelled
}

// CreateResearchBody builds the create-interaction request body for Deep Research
// (GAPI-3). The Interactions API runs Deep Research as an AGENT, not a model, so
// the body sets "agent" (not "model") and sends no tools — the agent owns its own
// built-in tools (search, browsing, code execution). "background": true is
// required because a run takes minutes.
func CreateResearchBody(question string, max bool) map[string]any {
	return map[string]any{
		"input":      question,
		"agent":      DeepResearchModel(max),
		"background": true,
	}
}

// CreateResearchRequest builds the HTTP request that creates a Deep Research
// interaction (GAPI-3). The caller sends it; it never blocks the turn — the
// result is polled as a background job (§11).
func CreateResearchRequest(apiKey, body string) (*http.Request, error) {
	if strings.TrimSpace(apiKey) == "" {
		return nil, fmt.Errorf("deep research needs an api-key account with billing (AUTH-16): run gty auth login and select an api-key account")
	}
	req, err := http.NewRequest(http.MethodPost, InteractionsBase+"/interactions", strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", apiKey)
	req.Header.Set("Api-Revision", InteractionsRevision)
	return req, nil
}

// PollRequest builds the status-poll request for an interaction (GAPI-3).
func PollRequest(apiKey, interactionID string) (*http.Request, error) {
	if interactionID == "" {
		return nil, fmt.Errorf("no interaction id to poll")
	}
	escID, err := validatePathSegment("interaction id", interactionID)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodGet, InteractionsBase+"/interactions/"+escID, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("x-goog-api-key", apiKey)
	req.Header.Set("Api-Revision", InteractionsRevision)
	return req, nil
}

// Citation is one source in a Deep Research report (GAPI-3).
type Citation struct {
	Title string
	URI   string
}

// ResearchReport is a completed (or in-flight) Deep Research result (GAPI-3):
// the interaction id, status, and cited report.
type ResearchReport struct {
	ID        string
	Status    InteractionStatus
	Text      string
	Citations []Citation
	Error     string // set when Status is failed
}

// Managed-agent resources (GAPI-4). The CLI exposes these under `gty agent`.

// AgentResource is a managed-agent resource type (GAPI-4).
type AgentResource string

const (
	ResourceEnvironment AgentResource = "environments"
	ResourceCredential  AgentResource = "credentials"
	ResourceWebhook     AgentResource = "webhooks"
	ResourceTrigger     AgentResource = "triggers"
)

// AgentResources is every managed-agent resource (GAPI-4).
var AgentResources = []AgentResource{ResourceEnvironment, ResourceCredential, ResourceWebhook, ResourceTrigger}

// KnownResource reports whether r is a managed-agent resource (GAPI-4).
func KnownResource(r AgentResource) bool {
	for _, k := range AgentResources {
		if k == r {
			return true
		}
	}
	return false
}

// AgentRequest builds an Interactions-API request for a managed-agent resource
// operation (GAPI-4), e.g. GET environments, POST triggers. method is an HTTP
// method; resource is one of AgentResources; id is empty for a collection.
func AgentRequest(apiKey, method string, resource AgentResource, id, body string) (*http.Request, error) {
	if !KnownResource(resource) {
		return nil, fmt.Errorf("unknown managed-agent resource %q", resource)
	}
	if strings.TrimSpace(apiKey) == "" {
		return nil, fmt.Errorf("managed agents need an api-key account with billing (AUTH-16)")
	}
	u := InteractionsBase + "/" + string(resource)
	if id != "" {
		escID, err := validatePathSegment("resource id", id)
		if err != nil {
			return nil, err
		}
		u += "/" + escID
	}
	var rdr *strings.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	} else {
		rdr = strings.NewReader("")
	}
	req, err := http.NewRequest(method, u, rdr)
	if err != nil {
		return nil, err
	}
	req.Header.Set("x-goog-api-key", apiKey)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}
