package model

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// MODEL-1/LOOP-2: the transport POSTs and decodes a streamed generateContent reply.
func TestHTTPTransportStream(t *testing.T) {
	// a fake SSE endpoint that streams two text chunks then usage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fl := w.(http.Flusher)
		io := func(s string) { w.Write([]byte(s)); fl.Flush() }
		io("data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"Hel\"}]}}]}\n\n")
		io("data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"lo\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":10,\"candidatesTokenCount\":2,\"cachedContentTokenCount\":7}}\n\n")
	}))
	defer srv.Close()

	tr := &HTTPTransport{
		URL:        srv.URL,
		Build:      func(r Request) ([]byte, error) { return []byte(`{}`), nil },
		SetHeaders: func(h http.Header) error { h.Set("Authorization", "Bearer tok"); return nil },
	}
	ch, err := tr.Stream(context.Background(), Request{Model: "m", Contents: []Content{{Role: RoleUser, Parts: []Part{{Text: "hi"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	var usage *Usage
	var finish string
	for ev := range ch {
		if ev.Err != nil {
			t.Fatal(ev.Err)
		}
		for _, p := range ev.Parts {
			text.WriteString(p.Text)
		}
		if ev.Usage != nil {
			usage = ev.Usage
		}
		if ev.FinishReason != "" {
			finish = ev.FinishReason
		}
	}
	if text.String() != "Hello" {
		t.Errorf("assembled text = %q, want Hello", text.String())
	}
	if finish != "STOP" {
		t.Errorf("finish = %q", finish)
	}
	if usage == nil || usage.InputTokens != 10 || usage.CachedInputTokens != 7 || usage.OutputTokens != 2 {
		t.Errorf("usage = %+v", usage)
	}
}

// AUTH-10: the subscription path wraps each event in {"response": …}.
func TestDecodeSSEUnwrapResponse(t *testing.T) {
	body := strings.NewReader(
		"data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"hi\"}]}}]}}\n\n")
	var got string
	for ev := range DecodeSSE(context.Background(), body, true) {
		if ev.Err != nil {
			t.Fatal(ev.Err)
		}
		for _, p := range ev.Parts {
			got += p.Text
		}
	}
	if got != "hi" {
		t.Errorf("unwrapped text = %q, want hi", got)
	}
}

// function calls decode as parts, so the loop can dispatch them.
func TestDecodeSSEFunctionCall(t *testing.T) {
	body := strings.NewReader(
		"data: {\"candidates\":[{\"content\":{\"parts\":[{\"functionCall\":{\"name\":\"view_file\",\"args\":{\"path\":\"main.go\"}}}]}}]}\n\n")
	var calls int
	for ev := range DecodeSSE(context.Background(), body, false) {
		for _, p := range ev.Parts {
			if p.IsCall() && p.FunctionCall.Name == "view_file" {
				calls++
			}
		}
	}
	if calls != 1 {
		t.Errorf("want 1 function call, got %d", calls)
	}
}

// A non-200 with an AIP error body surfaces the named reason (ERR-1, AUTH-11).
func TestHTTPTransportAIPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		w.Write([]byte(`{"error":{"code":429,"message":"rate limited","status":"RESOURCE_EXHAUSTED","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","reason":"MODEL_RATE_LIMITED","domain":"gravity"}]}}`))
	}))
	defer srv.Close()
	tr := &HTTPTransport{URL: srv.URL, Build: func(Request) ([]byte, error) { return []byte(`{}`), nil }}
	_, err := tr.Stream(context.Background(), Request{Model: "m"})
	if err == nil || !strings.Contains(err.Error(), "rate limited") {
		t.Fatalf("expected the AIP error surfaced, got %v", err)
	}
}
