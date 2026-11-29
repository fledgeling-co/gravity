package model

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/fledgeling-co/gravity/internal/errs"
)

// OpenAI-compatible gateway backend (MODEL-10). Gravity can run through the
// Vercel AI Gateway's OpenAI-compatible surface so it fits inside diolog-swe-bench,
// whose Gemini rows run through that gateway. This backend adapts Gravity's
// internal Request to a chat-completions body; it does not use the Cloud Code
// envelope (that path is subscription-only).

// gatewayMessage is one OpenAI chat message.
type gatewayMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// gatewayBody is the chat-completions request body (MODEL-10).
type gatewayBody struct {
	Model     string           `json:"model"`
	Messages  []gatewayMessage `json:"messages"`
	MaxTokens int              `json:"max_tokens,omitempty"`
	Stream    bool             `json:"stream"`
}

// gatewayRole maps a Gemini role to an OpenAI role (model→assistant).
func gatewayRole(r Role) string {
	if r == RoleModel {
		return "assistant"
	}
	return "user"
}

// BuildGatewayBody adapts a Request to an OpenAI chat-completions body (MODEL-10).
// The system instruction becomes a leading system message; each content's text
// parts are joined into one message. Tool parts are not sent on this path — the
// gateway backend is for benchmark parity, where the harness drives tools.
func BuildGatewayBody(r Request, stream bool) ([]byte, error) {
	if err := r.Validate(); err != nil {
		return nil, err
	}
	r = r.WithDefaults()
	msgs := make([]gatewayMessage, 0, len(r.Contents)+1)
	if strings.TrimSpace(r.System) != "" {
		msgs = append(msgs, gatewayMessage{Role: "system", Content: r.System})
	}
	for _, c := range r.Contents {
		var text strings.Builder
		for _, p := range c.Parts {
			if p.InlineData != nil {
				return nil, errs.New(errs.ReasonMediaUnsupported,
					"inline multimodal attachments are not supported on the legacy text-only gateway transport; use --backend=api-key or an OpenAI-compatible gateway URL",
					map[string]string{"mimeType": p.InlineData.MIMEType})
			}
			if p.Text != "" {
				text.WriteString(p.Text)
			}
		}
		msgs = append(msgs, gatewayMessage{Role: gatewayRole(c.Role), Content: text.String()})
	}
	return json.Marshal(gatewayBody{
		Model:     r.Model,
		Messages:  msgs,
		MaxTokens: r.Config.MaxOutputTokens,
		Stream:    stream,
	})
}

// GatewayRequest builds the HTTP request for a gateway call (MODEL-10): the
// chat-completions endpoint under baseURL, Bearer auth, JSON content type. It
// enforces HTTPS (or loopback HTTP) so bearer keys and workspace context are
// never transmitted in cleartext over non-loopback HTTP.
func GatewayRequest(baseURL, apiKey string, body []byte) (*http.Request, error) {
	if strings.TrimSpace(apiKey) == "" {
		return nil, fmt.Errorf("gateway backend needs an API key")
	}
	ep, err := validateCatalogURL(baseURL, false)
	if err != nil {
		return nil, err
	}
	url := strings.TrimRight(ep, "/") + "/chat/completions"
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	return req, nil
}

// GatewayTransport is the live OpenAI-compatible gateway backend (MODEL-10): it
// POSTs a chat-completions body and decodes the OpenAI SSE stream
// (data: {choices:[{delta:{content}}]} … data: [DONE]) into Gravity's
// StreamEvents. It is a separate transport from HTTPTransport because the gateway
// speaks OpenAI's wire format, not Gemini's generateContent SSE.
type GatewayTransport struct {
	Client  *http.Client
	BaseURL string
	APIKey  string
	// Retry bounds retries on a retryable status (MODEL-8); nil uses the default.
	Retry *RetryPolicy
}

type gatewayChunk struct {
	Choices []struct {
		Delta struct {
			Content string `json:"content"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    any    `json:"code"`
	} `json:"error"`
	Usage *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

// Stream sends the request and decodes the OpenAI SSE reply (MODEL-10).
func (t *GatewayTransport) Stream(ctx context.Context, r Request) (<-chan StreamEvent, error) {
	body, err := BuildGatewayBody(r, true)
	if err != nil {
		return nil, err
	}
	newReq := func() (*http.Request, error) {
		req, err := GatewayRequest(t.BaseURL, t.APIKey, body)
		if err != nil {
			return nil, err
		}
		return req.WithContext(ctx), nil
	}
	resp, status, hdr, data, err := doWithRetry(ctx, clientOrDefault(t.Client), policyOrDefault(t.Retry), newReq)
	if err != nil {
		return nil, err
	}
	if resp == nil {
		if e := errs.ParseAIP(data); e != nil {
			if status == http.StatusTooManyRequests && e.Reason == errs.ReasonModelBackendError {
				e = errs.New(errs.ReasonModelRateLimited, sanitizeForTerminal(e.Message), e.Metadata)
			}
			if status == http.StatusTooManyRequests || e.Reason == errs.ReasonModelRateLimited {
				attachRateLimitHeaders(e, hdr)
			}
			return nil, e
		}
		if status == http.StatusTooManyRequests {
			msg := sanitizeForTerminal(extractOpenAIErrorMessage(data))
			if msg == "" {
				msg = "gateway returned HTTP 429"
			}
			e := errs.New(errs.ReasonModelRateLimited, msg, map[string]string{"httpStatus": "429"})
			attachRateLimitHeaders(e, hdr)
			return nil, e
		}
		return nil, fmt.Errorf("gateway returned %d: %q", status, sanitizeForTerminal(string(data)))
	}
	out := make(chan StreamEvent)
	go func() {
		defer close(out)
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
		sawDone := false
		sawFinish := false
		for sc.Scan() {
			line := sc.Text()
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			payload := strings.TrimSpace(line[len("data:"):])
			if payload == "" {
				continue
			}
			if payload == "[DONE]" {
				sawDone = true
				break
			}
			var ch gatewayChunk
			if err := json.Unmarshal([]byte(payload), &ch); err != nil {
				send(ctx, out, StreamEvent{Err: fmt.Errorf("decode gateway event: %w", err)})
				return
			}
			if ch.Error != nil && (ch.Error.Message != "" || ch.Error.Type != "" || ch.Error.Code != nil) {
				msg := sanitizeForTerminal(ch.Error.Message)
				if msg == "" {
					msg = sanitizeForTerminal(ch.Error.Type)
				}
				if msg == "" {
					msg = "unknown gateway stream error"
				}
				send(ctx, out, StreamEvent{Err: fmt.Errorf("gateway stream error: %s", msg)})
				return
			}
			ev := StreamEvent{}
			if len(ch.Choices) > 0 {
				if c := ch.Choices[0].Delta.Content; c != "" {
					ev.Parts = []Part{{Text: c}}
				}
				ev.FinishReason = ch.Choices[0].FinishReason
				if ev.FinishReason != "" {
					sawFinish = true
				}
			}
			if ch.Usage != nil {
				ev.Usage = &Usage{InputTokens: ch.Usage.PromptTokens, OutputTokens: ch.Usage.CompletionTokens}
			}
			if !send(ctx, out, ev) {
				return
			}
		}
		if err := sc.Err(); err != nil {
			send(ctx, out, StreamEvent{Err: err})
			return
		}
		if ctx.Err() != nil {
			return
		}
		if !sawDone && !sawFinish {
			send(ctx, out, StreamEvent{Err: fmt.Errorf("gateway stream truncated before finish_reason or [DONE]")})
		}
	}()
	return out, nil
}
