package model

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/tools"
)

func TestBuildOpenAICompatBody_ToolsPairingAndZDR(t *testing.T) {
	req := Request{
		Model:  "anthropic/claude-sonnet-4.6",
		System: "You are Gravity.",
		Contents: []Content{
			{Role: RoleUser, Parts: []Part{{Text: "read main.go"}}},
			{Role: RoleModel, Parts: []Part{
				{Text: "thinking...", Thought: true},
				{FunctionCall: &FunctionCall{Name: "view_file", Args: map[string]any{"path": "main.go"}}},
			}},
			{Role: RoleUser, Parts: []Part{
				{FunctionResponse: &FunctionResponse{Name: "view_file", Response: map[string]any{"content": "package main"}}},
				{Text: "also check tests"},
			}},
		},
	}
	decls := []tools.FunctionDeclaration{
		{
			Name:        "view_file",
			Description: "Read a file",
			Parameters: tools.Schema{
				Type: "object",
				Properties: map[string]tools.Schema{
					"path": {Type: "string"},
				},
				Required: []string{"path"},
			},
		},
	}

	raw, err := BuildOpenAICompatBody(req, decls, true, true)
	if err != nil {
		t.Fatalf("BuildOpenAICompatBody err: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	// ZDR provider block present.
	prov, _ := parsed["provider"].(map[string]any)
	if prov == nil || prov["zdr"] != true {
		t.Fatalf("expected provider.zdr=true, got %+v", parsed["provider"])
	}
	// Messages order: system, user, assistant(tool_calls), tool(tool_call_id matching call_1), user(steering text).
	msgs, _ := parsed["messages"].([]any)
	if len(msgs) != 5 {
		t.Fatalf("messages len = %d, want 5: %s", len(msgs), string(raw))
	}
	asst := msgs[2].(map[string]any)
	tcs := asst["tool_calls"].([]any)
	callID := tcs[0].(map[string]any)["id"].(string)
	toolMsg := msgs[3].(map[string]any)
	if toolMsg["role"] != "tool" || toolMsg["tool_call_id"] != callID {
		t.Fatalf("tool_call_id mismatch: call=%q toolMsg=%+v", callID, toolMsg)
	}
	steerMsg := msgs[4].(map[string]any)
	if steerMsg["role"] != "user" || steerMsg["content"] != "also check tests" {
		t.Fatalf("expected steering user message after tool message, got %+v", steerMsg)
	}

	// 2-turn mixed-ID regression: explicit call ID in turn 1 must be consumed so
	// an ID-less call/response for the same tool in turn 2 gets its own fresh ID.
	mixedReq := Request{
		Model: "anthropic/claude-sonnet-4.6",
		Contents: []Content{
			{Role: RoleUser, Parts: []Part{{Text: "turn 1"}}},
			{Role: RoleModel, Parts: []Part{{FunctionCall: &FunctionCall{ID: "explicit_1", Name: "view_file", Args: map[string]any{"path": "a.go"}}}}},
			{Role: RoleUser, Parts: []Part{{FunctionResponse: &FunctionResponse{ID: "explicit_1", Name: "view_file", Response: map[string]any{"ok": true}}}}},
			{Role: RoleModel, Parts: []Part{{FunctionCall: &FunctionCall{Name: "view_file", Args: map[string]any{"path": "b.go"}}}}},
			{Role: RoleUser, Parts: []Part{{FunctionResponse: &FunctionResponse{Name: "view_file", Response: map[string]any{"ok": true}}}}},
		},
	}
	mixedRaw, err := BuildOpenAICompatBody(mixedReq, decls, true, false)
	if err != nil {
		t.Fatalf("mixed-ID BuildOpenAICompatBody err: %v", err)
	}
	var mixedParsed map[string]any
	if err := json.Unmarshal(mixedRaw, &mixedParsed); err != nil {
		t.Fatal(err)
	}
	mMsgs := mixedParsed["messages"].([]any)
	// [0]=user, [1]=asst(explicit_1), [2]=tool(explicit_1), [3]=asst(call_1), [4]=tool(call_1)
	turn2Asst := mMsgs[3].(map[string]any)
	turn2CallID := turn2Asst["tool_calls"].([]any)[0].(map[string]any)["id"].(string)
	turn2Tool := mMsgs[4].(map[string]any)
	if turn2CallID == "explicit_1" || turn2Tool["tool_call_id"] != turn2CallID {
		t.Fatalf("mixed-ID leak: turn2 call=%q tool_call_id=%v", turn2CallID, turn2Tool["tool_call_id"])
	}
}

func TestOpenAICompatTransport_StreamToolCallsAndZDR(t *testing.T) {
	var gotPath, gotZDRHeader string
	var gotBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotZDRHeader = r.Header.Get("X-Zero-Data-Retention")
		bodyBytes, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(bodyBytes, &gotBody)

		w.Header().Set("Content-Type", "text/event-stream")
		chunks := []string{
			`data: {"choices":[{"delta":{"reasoning":"checking file"}}]}`,
			`data: {"choices":[{"delta":{"content":"Let me read it."}}]}`,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_42","type":"function","function":{"name":"view_file","arguments":"{\"pa"}}]}}]}`,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"th\":\"app.go\"}"}}]}}]}`,
			`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
			`data: {"choices":[],"usage":{"prompt_tokens":120,"completion_tokens":35,"prompt_tokens_details":{"cached_tokens":80},"completion_tokens_details":{"reasoning_tokens":12}}}`,
			`data: [DONE]`,
		}
		for _, c := range chunks {
			_, _ = w.Write([]byte(c + "\n\n"))
		}
	}))
	defer srv.Close()

	tr := &OpenAICompatTransport{
		Client:  srv.Client(),
		BaseURL: srv.URL,
		APIKey:  "or-secret",
		ZDR:     true,
		Tools:   tools.FunctionDeclarations()[:1],
	}
	ch, err := tr.Stream(context.Background(), Request{
		Model:    "anthropic/claude-sonnet-4.6",
		Contents: []Content{{Role: RoleUser, Parts: []Part{{Text: "read app.go"}}}},
	})
	if err != nil {
		t.Fatalf("Stream err: %v", err)
	}

	var thoughts, text, finish string
	var calls []*FunctionCall
	var usage *Usage
	for ev := range ch {
		if ev.Err != nil {
			t.Fatalf("unexpected stream err: %v", ev.Err)
		}
		for _, p := range ev.Parts {
			if p.Thought {
				thoughts += p.Text
			} else if p.Text != "" {
				text += p.Text
			}
			if p.FunctionCall != nil {
				calls = append(calls, p.FunctionCall)
			}
		}
		if ev.FinishReason != "" {
			finish = ev.FinishReason
		}
		if ev.Usage != nil {
			usage = ev.Usage
		}
	}

	if gotPath != "/v1/chat/completions" || gotZDRHeader != "true" {
		t.Fatalf("path=%q zdrHeader=%q", gotPath, gotZDRHeader)
	}
	if thoughts != "checking file" || text != "Let me read it." || finish != "TOOL_CALLS" {
		t.Fatalf("got thoughts=%q text=%q finish=%q", thoughts, text, finish)
	}
	if len(calls) != 1 || calls[0].ID != "call_42" || calls[0].Name != "view_file" || calls[0].Args["path"] != "app.go" {
		t.Fatalf("reassembled tool calls = %+v", calls)
	}
	// b2-008: completion_tokens (35) includes reasoning_tokens (12), so
	// OutputTokens holds non-thought output (23) and ThoughtTokens holds 12,
	// making OutputTokens + ThoughtTokens == 35 without double-counting.
	if usage == nil || usage.InputTokens != 120 || usage.CachedInputTokens != 80 || usage.OutputTokens != 23 || usage.ThoughtTokens != 12 {
		t.Fatalf("usage = %+v", usage)
	}
	if usage.Total() != 155 {
		t.Fatalf("usage.Total() = %d, want 155 (120 prompt + 35 completion)", usage.Total())
	}
}

func TestOpenAICompatSSE_ErrorsTruncationAndRefusal(t *testing.T) {
	// 1. Premature EOF without finish_reason or [DONE] MUST emit non-silent truncation error.
	trunc := strings.NewReader("data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
	var truncErr error
	for ev := range DecodeOpenAICompatSSE(context.Background(), trunc) {
		if ev.Err != nil {
			truncErr = ev.Err
		}
	}
	if truncErr == nil || !strings.Contains(truncErr.Error(), "truncated") {
		t.Fatalf("expected non-silent truncation error, got %v", truncErr)
	}

	// 2. Malformed tool call JSON arguments MUST fail loudly.
	badArgs := strings.NewReader(
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"function\":{\"name\":\"edit\",\"arguments\":\"{\\\"path\\\": \"}}]}}]}\n\n" +
			"data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"tool_calls\"}]}\n\n" +
			"data: [DONE]\n\n",
	)
	var argsErr error
	for ev := range DecodeOpenAICompatSSE(context.Background(), badArgs) {
		if ev.Err != nil {
			argsErr = ev.Err
		}
	}
	if argsErr == nil || !strings.Contains(argsErr.Error(), "malformed JSON") {
		t.Fatalf("expected malformed tool args error, got %v", argsErr)
	}

	// 3. promptFeedback blockReason surfaces as explicit error.
	blocked := strings.NewReader("data: {\"promptFeedback\":{\"blockReason\":\"SAFETY\",\"blockReasonMessage\":\"blocked by policy\"}}\n\n")
	var blockErr error
	for ev := range DecodeOpenAICompatSSE(context.Background(), blocked) {
		if ev.Err != nil {
			blockErr = ev.Err
		}
	}
	if blockErr == nil || !strings.Contains(blockErr.Error(), "SAFETY") {
		t.Fatalf("expected promptFeedback SAFETY error, got %v", blockErr)
	}

	// 4. Inline error object surfaces cleanly.
	inlineErrStream := strings.NewReader("data: {\"error\":{\"message\":\"provider overloaded\",\"code\":503}}\n\n")
	var inlineErr error
	for ev := range DecodeOpenAICompatSSE(context.Background(), inlineErrStream) {
		if ev.Err != nil {
			inlineErr = ev.Err
		}
	}
	if inlineErr == nil || !strings.Contains(inlineErr.Error(), "provider overloaded") {
		t.Fatalf("expected inline stream error, got %v", inlineErr)
	}

	// 5. ZDR=true over cleartext non-loopback HTTP fails closed with ZDR_UNAVAILABLE.
	tr := &OpenAICompatTransport{
		BaseURL:           "http://gateway.example.com/v1",
		APIKey:            "key",
		ZDR:               true,
		AllowInsecureHTTP: true, // ZDR must still refuse cleartext HTTP!
	}
	_, err := tr.Stream(context.Background(), Request{
		Model:    "gpt-5",
		Contents: []Content{{Role: RoleUser, Parts: []Part{{Text: "hi"}}}},
	})
	var ge *errs.Error
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonZDRUnavailable {
		t.Fatalf("expected ZDR_UNAVAILABLE for cleartext ZDR endpoint, got %v", err)
	}

	// 6. HTTP 429 maps to ReasonModelRateLimited and propagates Retry-After / X-RateLimit-Reset (b2-012).
	rlSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "120")
		w.Header().Set("X-RateLimit-Reset", "1799999999")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"rate limit hit"}}`))
	}))
	defer rlSrv.Close()
	rlTr := &OpenAICompatTransport{
		Client:  rlSrv.Client(),
		BaseURL: rlSrv.URL,
		APIKey:  "k",
		Retry:   &RetryPolicy{MaxRetries: 0},
	}
	_, rlErr := rlTr.Stream(context.Background(), Request{
		Model:    "m",
		Contents: []Content{{Role: RoleUser, Parts: []Part{{Text: "hi"}}}},
	})
	if !errors.As(rlErr, &ge) || ge.Reason != errs.ReasonModelRateLimited {
		t.Fatalf("expected ReasonModelRateLimited on 429, got %v", rlErr)
	}
	if ge.Metadata["retryAfter"] != "120" || ge.Metadata["rateLimitReset"] != "1799999999" {
		t.Fatalf("429 metadata missing rate-limit headers: %+v", ge.Metadata)
	}

	// 7. b2-008: reasoning_tokens > completion_tokens clamps OutputTokens to 0.
	clampStream := strings.NewReader(
		"data: {\"choices\":[{\"delta\":{\"content\":\"x\"},\"finish_reason\":\"stop\"}]}\n\n" +
			"data: {\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5,\"completion_tokens_details\":{\"reasoning_tokens\":9}}}\n\n" +
			"data: [DONE]\n\n",
	)
	var clamped *Usage
	for ev := range DecodeOpenAICompatSSE(context.Background(), clampStream) {
		if ev.Err != nil {
			t.Fatalf("unexpected err: %v", ev.Err)
		}
		if ev.Usage != nil {
			clamped = ev.Usage
		}
	}
	if clamped == nil || clamped.OutputTokens != 0 || clamped.ThoughtTokens != 9 {
		t.Fatalf("clamped usage = %+v, want OutputTokens=0 ThoughtTokens=9", clamped)
	}

	// 8. b2-017: cumulative tool call arguments across small chunks are capped.
	oldCap := maxOpenAIToolArgsBytes
	maxOpenAIToolArgsBytes = 32
	defer func() { maxOpenAIToolArgsBytes = oldCap }()
	bigToolStream := strings.NewReader(
		"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"c1\",\"function\":{\"name\":\"edit\",\"arguments\":\"12345678901234567890\"}}]}}]}\n\n" +
			"data: {\"choices\":[{\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"12345678901234567890\"}}]}}]}\n\n" +
			"data: [DONE]\n\n",
	)
	var capErr error
	for ev := range DecodeOpenAICompatSSE(context.Background(), bigToolStream) {
		if ev.Err != nil {
			capErr = ev.Err
		}
	}
	if capErr == nil || !strings.Contains(capErr.Error(), "exceed") {
		t.Fatalf("expected tool args cap error, got %v", capErr)
	}
}
