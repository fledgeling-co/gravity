package runtime

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/agyauth"
	"github.com/fledgeling-co/gravity/internal/model"
)

// §8.1: the api-key transport sends a bare body with the key header and no envelope.
func TestBuildAPIKeyTransport(t *testing.T) {
	var gotKey, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotKey = r.Header.Get("x-goog-api-key")
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hi\"}]}}]}\n\n"))
	}))
	defer srv.Close()

	tr, err := BuildAPIKeyTransport(srv.Client(), srv.URL, "gemini-4", "KEY123", true, ToolSurface{})
	if err != nil {
		t.Fatal(err)
	}
	// point the built transport at the test server (BuildAPIKeyTransport baked the model into the path)
	tr.URL = srv.URL
	ch, err := tr.Stream(context.Background(), model.Request{Model: "gemini-4", System: "sys",
		Contents: []model.Content{{Role: model.RoleUser, Parts: []model.Part{{Text: "hi"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	for range ch {
	}
	if gotKey != "KEY123" {
		t.Errorf("api key header = %q", gotKey)
	}
	if !strings.Contains(gotBody, "systemInstruction") || strings.Contains(gotBody, "sessionId") {
		t.Errorf("api-key body should carry systemInstruction and no envelope: %s", gotBody)
	}
	if !strings.Contains(gotBody, "google_search") || !strings.Contains(gotBody, "url_context") {
		t.Errorf("web search on: body should declare the built-in tools (TOOL-3): %s", gotBody)
	}
	if !strings.Contains(gotBody, "includeServerSideToolInvocations") {
		t.Errorf("web search on: body must set tool_config.includeServerSideToolInvocations (TOOL-3, required to combine built-ins with functions): %s", gotBody)
	}
}

// TOOL-3: with web search off, the built-in tool blocks are not sent.
func TestBuildAPIKeyTransportNoWebSearch(t *testing.T) {
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		w.Write([]byte("data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hi\"}]}}]}\n\n"))
	}))
	defer srv.Close()
	tr, err := BuildAPIKeyTransport(srv.Client(), srv.URL, "gemini-4", "KEY123", false, ToolSurface{})
	if err != nil {
		t.Fatal(err)
	}
	tr.URL = srv.URL
	ch, _ := tr.Stream(context.Background(), model.Request{Model: "gemini-4",
		Contents: []model.Content{{Role: model.RoleUser, Parts: []model.Part{{Text: "hi"}}}}})
	for range ch {
	}
	if strings.Contains(gotBody, "google_search") || strings.Contains(gotBody, "url_context") {
		t.Errorf("web search off: body must not declare the built-in tools: %s", gotBody)
	}
}

func TestBuildAPIKeyTransportNeedsKey(t *testing.T) {
	if _, err := BuildAPIKeyTransport(nil, "", "m", "", true, ToolSurface{}); err == nil {
		t.Error("missing key should error")
	}
}

// the subscription transport wraps the request in the Cloud Code envelope.
func TestBuildSubscriptionTransportEnvelope(t *testing.T) {
	var gotBody, gotUA, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		gotUA = r.Header.Get("User-Agent")
		gotAuth = r.Header.Get("Authorization")
		w.Write([]byte("data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ok\"}]}}]}}\n\n"))
	}))
	defer srv.Close()
	tr := BuildSubscriptionTransport(srv.Client(), SubscriptionConfig{
		Host: srv.URL, UserAgent: "antigravity/cli/1",
		Token:     func() (string, error) { return "tok", nil },
		SessionID: "s", CascadeID: "c", TrajectoryID: "t", Project: "p",
	})
	tr.URL = srv.URL
	ch, _ := tr.Stream(context.Background(), model.Request{Model: "m", Contents: []model.Content{{Role: model.RoleUser, Parts: []model.Part{{Text: "x"}}}}})
	for range ch {
	}
	if !strings.Contains(gotBody, "sessionId") || !strings.Contains(gotBody, `"requestType":"agent"`) {
		t.Errorf("subscription body should carry the agy envelope: %s", gotBody)
	}
	if gotUA != "antigravity/cli/1" || gotAuth != "Bearer tok" {
		t.Errorf("headers UA=%q auth=%q", gotUA, gotAuth)
	}
}

// §8.4 / AUTH-1/2: the subscription path must reach Google looking EXACTLY like
// the Antigravity CLI — no header a Gravity build adds that agy does not. The
// Cloud Code endpoint gates on the caller's identity (an honest User-Agent gets
// UNSUPPORTED_CLIENT), and any extra header is a fingerprint that distinguishes
// Gravity from agy. agy is itself a Go binary calling this endpoint raw over
// net/http (it is not in the go-genai SDK), so the wire set below — the identity
// headers plus the ones Go's transport always adds — is agy's own set. A header
// outside it (x-goog-api-key, x-goog-api-client, any X-* or telemetry header)
// fails this test.
func TestSubscriptionWireHeadersMatchAgy(t *testing.T) {
	id := agyauth.NewIdentity("1.5.14", "123456789", agyauth.Business)
	wantUA := id.UserAgent()

	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		w.Write([]byte("data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ok\"}]}}]}}\n\n"))
	}))
	defer srv.Close()

	tr := BuildSubscriptionTransport(srv.Client(), SubscriptionConfig{
		Host: srv.URL, UserAgent: wantUA,
		Token:     func() (string, error) { return "tok", nil },
		SessionID: "s", CascadeID: "c", TrajectoryID: "t",
	})
	tr.URL = srv.URL
	ch, err := tr.Stream(context.Background(), model.Request{Model: "m",
		Contents: []model.Content{{Role: model.RoleUser, Parts: []model.Part{{Text: "x"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	for range ch {
	}

	if ua := got.Get("User-Agent"); ua != wantUA {
		t.Errorf("User-Agent = %q, want the agy product string %q", ua, wantUA)
	}
	if !strings.HasPrefix(wantUA, "antigravity/cli/1.5.14 (aidev_client; os_type=") {
		t.Errorf("identity does not render agy's format: %q", wantUA)
	}
	if a := got.Get("Authorization"); a != "Bearer tok" {
		t.Errorf("Authorization = %q", a)
	}
	if ct := got.Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q", ct)
	}

	// Exactly agy's set: the identity headers plus what Go's net/http transport
	// always adds. Anything else is a header modifier.
	allowed := map[string]bool{
		"User-Agent": true, "Authorization": true, "Content-Type": true,
		"Accept-Encoding": true, "Content-Length": true,
	}
	for name := range got {
		if !allowed[http.CanonicalHeaderKey(name)] {
			t.Errorf("header %q is not one agy sends — a Gravity fingerprint on the wire", name)
		}
	}
	for _, banned := range []string{"X-Goog-Api-Key", "X-Goog-Api-Client"} {
		if got.Get(banned) != "" {
			t.Errorf("subscription path must not send %s", banned)
		}
	}
}

// The subscription envelope carries the run's tool declarations, shaped as agy
// sends them, and no tool config agy never sends (AUTH-2).
func TestSubscriptionEnvelopeCarriesTools(t *testing.T) {
	tr := BuildSubscriptionTransport(nil, SubscriptionConfig{UserAgent: "antigravity", Tools: SubscriptionTools(ToolSurface{Choice: "validated"})})
	body, err := tr.Build(model.Request{Model: "m", Contents: []model.Content{{Role: model.RoleUser, Parts: []model.Part{{Text: "hi"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"functionDeclarations"`) || !strings.Contains(string(body), `"run_command"`) {
		t.Fatalf("the subscription request declares no tools:\n%s", body)
	}
	if strings.Contains(string(body), "toolConfig") || strings.Contains(string(body), "functionCallingConfig") {
		t.Fatalf("the subscription request carries a tool config agy does not send:\n%s", body)
	}
}

// The subscription envelope sends agy's maxOutputTokens (262144), measured from a
// live agy request, not gravity's smaller api-key default — so the request is
// indistinguishable from agy's on the wire (AUTH-2).
func TestSubscriptionMaxOutputTokensMatchesAgy(t *testing.T) {
	tr := BuildSubscriptionTransport(nil, SubscriptionConfig{UserAgent: "antigravity", Tools: SubscriptionTools(ToolSurface{})})
	body, err := tr.Build(model.Request{Model: "gemini-4-neon", Contents: []model.Content{{Role: model.RoleUser, Parts: []model.Part{{Text: "hi"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"maxOutputTokens":262144`) {
		t.Fatalf("subscription maxOutputTokens is not agy's 262144:\n%s", body)
	}
	// The api-key path keeps the recommended default, not agy's value.
	ak, err := BuildAPIKeyTransport(nil, "https://x", "gemini-4-neon", "k", false, ToolSurface{})
	if err != nil {
		t.Fatal(err)
	}
	akb, _ := ak.Build(model.Request{Model: "gemini-4-neon", Contents: []model.Content{{Role: model.RoleUser, Parts: []model.Part{{Text: "hi"}}}}})
	if !strings.Contains(string(akb), `"maxOutputTokens":32768`) {
		t.Fatalf("api-key path should keep the 32768 default:\n%s", akb)
	}
}
