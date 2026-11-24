package model

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// MODEL-10: the gateway transport decodes an OpenAI chat-completions SSE stream.
func TestGatewayTransportStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" {
			t.Errorf("missing bearer: %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hel\"}}]}\n\n"))
		w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"lo\"}}],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":1}}\n\n"))
		w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()
	tr := &GatewayTransport{Client: srv.Client(), BaseURL: srv.URL, APIKey: "k"}
	ch, err := tr.Stream(context.Background(), Request{Model: "gemini-x",
		Contents: []Content{{Role: RoleUser, Parts: []Part{{Text: "hi"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	var text string
	var usage *Usage
	for ev := range ch {
		if ev.Err != nil {
			t.Fatal(ev.Err)
		}
		for _, p := range ev.Parts {
			text += p.Text
		}
		if ev.Usage != nil {
			usage = ev.Usage
		}
	}
	if text != "hello" {
		t.Errorf("decoded text = %q", text)
	}
	if usage == nil || usage.OutputTokens != 1 {
		t.Errorf("usage = %+v", usage)
	}
}
