package model

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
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

// b2-004: GatewayTransport.Stream surfaces inline error chunks and detects
// mid-stream truncation when EOF arrives without finish_reason or [DONE].
func TestGatewayTransportStreamInlineErrorAndTruncation(t *testing.T) {
	req := Request{Model: "gemini-x", Contents: []Content{{Role: RoleUser, Parts: []Part{{Text: "hi"}}}}}

	// 1. Inline error payload.
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"error\":{\"message\":\"upstream boom\\u001b[31m\",\"code\":500}}\n\n"))
	}))
	defer errSrv.Close()
	ch, err := (&GatewayTransport{Client: errSrv.Client(), BaseURL: errSrv.URL, APIKey: "k"}).Stream(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	var gotErr error
	for ev := range ch {
		if ev.Err != nil {
			gotErr = ev.Err
		}
	}
	if gotErr == nil || !strings.Contains(gotErr.Error(), "upstream boom") || strings.ContainsRune(gotErr.Error(), 0x1b) {
		t.Fatalf("expected sanitized inline error, got %v", gotErr)
	}

	// 2. Truncated stream (EOF without finish_reason or [DONE]).
	truncSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"half\"}}]}\n\n"))
	}))
	defer truncSrv.Close()
	ch2, err := (&GatewayTransport{Client: truncSrv.Client(), BaseURL: truncSrv.URL, APIKey: "k"}).Stream(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	var truncErr error
	for ev := range ch2 {
		if ev.Err != nil {
			truncErr = ev.Err
		}
	}
	if truncErr == nil || !strings.Contains(truncErr.Error(), "truncated") {
		t.Fatalf("expected truncation error on premature EOF, got %v", truncErr)
	}
}
