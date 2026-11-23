package model

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/lprhodes/gravity/internal/errs"
)

// Streaming transport (PRD §8.1, MODEL-1, LOOP-2). The model layer builds a
// Request and an envelope; this is the piece that actually sends it and decodes
// the streamed reply. Transport is the injectable seam: HTTPTransport talks to a
// real endpoint, and tests drive a scripted fake, so the loop is exercised
// without live model access (ENG-3).
//
// The wire shape is the documented generateContent SSE stream: `data: <json>` per
// event, each a GenerateContentResponse. The Cloud Code Assist subscription path
// wraps each event in a {"response": …} envelope (AUTH-10); unwrapResponse: true
// peels it. The exact subscription wrapper is confirmed against a live capture in
// M1 (§24 q9); the content shape below is the public one and does not change.

// StreamEvent is one decoded chunk from the model.
type StreamEvent struct {
	Parts        []Part // content parts in this chunk (text, function calls, thoughts)
	Usage        *Usage // set on the final chunk when the response carries usageMetadata
	FinishReason string // set on the last chunk of a candidate
	Err          error  // a transport or decode error ends the stream
}

// Transport sends a Request and streams decoded events. The channel closes when
// the stream ends; a terminal error arrives as a StreamEvent with Err set.
type Transport interface {
	Stream(ctx context.Context, r Request) (<-chan StreamEvent, error)
}

// genContentResponse is the decoded JSON of one SSE event (the public shape).
type genContentResponse struct {
	Candidates []struct {
		Content      Content `json:"content"`
		FinishReason string  `json:"finishReason"`
	} `json:"candidates"`
	UsageMetadata *struct {
		PromptTokenCount        int `json:"promptTokenCount"`
		CandidatesTokenCount    int `json:"candidatesTokenCount"`
		CachedContentTokenCount int `json:"cachedContentTokenCount"`
		ThoughtsTokenCount      int `json:"thoughtsTokenCount"`
	} `json:"usageMetadata"`
}

// responseEnvelope is the Cloud Code Assist wrapper around each event (AUTH-10).
type responseEnvelope struct {
	Response json.RawMessage `json:"response"`
}

// DecodeSSE reads an `alt=sse` body and emits one StreamEvent per data event. It
// closes out when the body ends or ctx is cancelled. unwrapResponse peels the
// Cloud Code {"response": …} envelope first (subscription path).
func DecodeSSE(ctx context.Context, body io.Reader, unwrapResponse bool) <-chan StreamEvent {
	out := make(chan StreamEvent)
	go func() {
		defer close(out)
		sc := bufio.NewScanner(body)
		sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024) // SSE events can be large
		for sc.Scan() {
			line := sc.Text()
			if !strings.HasPrefix(line, "data:") {
				continue // comments, event: lines and blank separators
			}
			payload := strings.TrimSpace(line[len("data:"):])
			if payload == "" || payload == "[DONE]" {
				continue
			}
			raw := []byte(payload)
			if unwrapResponse {
				var env responseEnvelope
				if err := json.Unmarshal(raw, &env); err == nil && len(env.Response) > 0 {
					raw = env.Response
				}
			}
			var gc genContentResponse
			if err := json.Unmarshal(raw, &gc); err != nil {
				send(ctx, out, StreamEvent{Err: fmt.Errorf("decode sse event: %w", err)})
				return
			}
			ev := StreamEvent{}
			if len(gc.Candidates) > 0 {
				ev.Parts = gc.Candidates[0].Content.Parts
				ev.FinishReason = gc.Candidates[0].FinishReason
			}
			if gc.UsageMetadata != nil {
				ev.Usage = &Usage{
					InputTokens:       gc.UsageMetadata.PromptTokenCount,
					CachedInputTokens: gc.UsageMetadata.CachedContentTokenCount,
					OutputTokens:      gc.UsageMetadata.CandidatesTokenCount,
					ThoughtTokens:     gc.UsageMetadata.ThoughtsTokenCount,
				}
			}
			if !send(ctx, out, ev) {
				return
			}
		}
		if err := sc.Err(); err != nil {
			send(ctx, out, StreamEvent{Err: err})
		}
	}()
	return out
}

func send(ctx context.Context, out chan<- StreamEvent, ev StreamEvent) bool {
	select {
	case out <- ev:
		return true
	case <-ctx.Done():
		return false
	}
}

// HTTPTransport is the real transport. It POSTs a built body to a URL with the
// headers a backend needs, and streams the SSE reply. The body builder and
// header setter are injected so the subscription envelope (AUTH-10), api-key and
// gateway (MODEL-10) paths share one transport.
type HTTPTransport struct {
	Client         *http.Client
	URL            string
	UnwrapResponse bool
	// Build renders the request body for r (the envelope, or the bare request).
	Build func(r Request) ([]byte, error)
	// SetHeaders sets auth, content-type and User-Agent on the request. Returning an
	// error aborts the request before it is sent, so a backend that cannot produce a
	// credential (e.g. a token refresh that failed) never sends an unauthenticated
	// request presenting as the client.
	SetHeaders func(h http.Header) error
}

// Stream sends r and returns the decoded event channel (MODEL-1, LOOP-2).
func (t *HTTPTransport) Stream(ctx context.Context, r Request) (<-chan StreamEvent, error) {
	body, err := t.Build(r)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.URL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if t.SetHeaders != nil {
		if err := t.SetHeaders(req.Header); err != nil {
			return nil, err
		}
	}
	client := t.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		defer resp.Body.Close()
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		if e := errs.ParseAIP(data); e != nil {
			return nil, e
		}
		return nil, fmt.Errorf("model backend returned %d: %q", resp.StatusCode, sanitizeForTerminal(string(data)))
	}
	out := make(chan StreamEvent)
	go func() {
		defer close(out)
		defer resp.Body.Close()
		for ev := range DecodeSSE(ctx, resp.Body, t.UnwrapResponse) {
			if !send(ctx, out, ev) {
				return
			}
		}
	}()
	return out, nil
}

// sanitizeForTerminal strips control characters (C0/C1, including ESC) from
// backend-supplied text and caps it, so a hostile backend error body cannot
// inject terminal escape sequences when the error is printed. The caller quotes
// the result with %q as a second layer.
func sanitizeForTerminal(s string) string {
	const cap = 512
	var b strings.Builder
	for _, r := range s {
		if r == '\n' || r == '\t' {
			b.WriteRune(' ')
			continue
		}
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			continue // C0 and C1 control characters, including ESC (0x1b)
		}
		b.WriteRune(r)
		if b.Len() >= cap {
			b.WriteString("…")
			break
		}
	}
	return strings.TrimSpace(b.String())
}
