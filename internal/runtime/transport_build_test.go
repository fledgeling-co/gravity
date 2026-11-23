package runtime

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lprhodes/gravity/internal/model"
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

	tr, err := BuildAPIKeyTransport(srv.Client(), srv.URL, "gemini-4", "KEY123")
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
}

func TestBuildAPIKeyTransportNeedsKey(t *testing.T) {
	if _, err := BuildAPIKeyTransport(nil, "", "m", ""); err == nil {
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
	tr := BuildSubscriptionTransport(srv.Client(), srv.URL, "antigravity/cli/1",
		func() (string, error) { return "tok", nil },
		func() (string, string, string, string) { return "s", "c", "t", "r" })
	tr.URL = srv.URL
	ch, _ := tr.Stream(context.Background(), model.Request{Model: "m", Contents: []model.Content{{Role: model.RoleUser, Parts: []model.Part{{Text: "x"}}}}})
	for range ch {
	}
	if !strings.Contains(gotBody, "sessionId") {
		t.Errorf("subscription body should carry the envelope: %s", gotBody)
	}
	if gotUA != "antigravity/cli/1" || gotAuth != "Bearer tok" {
		t.Errorf("headers UA=%q auth=%q", gotUA, gotAuth)
	}
}
