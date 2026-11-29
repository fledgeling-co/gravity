package model

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/tools"
)

// OpenAI-compatible / OpenRouter streaming SSE Transport adapter (MODEL-14).
//
// Translates Gravity's canonical Content/Part conversation and
// tools.FunctionDeclaration schemas to and from `/v1/chat/completions` SSE,
// including multi-chunk tool_calls reassembly, tool_call_id pairing, optional
// Zero Data Retention enforcement (`provider.zdr=true` + header), inline error
// & refusal handling, and non-silent truncation detection.

var _ Transport = (*OpenAICompatTransport)(nil)

// OpenAICompatTransport implements Transport against OpenAI-compatible and
// OpenRouter `/v1/chat/completions` endpoints.
type OpenAICompatTransport struct {
	Client            *http.Client
	BaseURL           string
	APIKey            string
	Tools             []tools.FunctionDeclaration
	ZDR               bool
	ExtraHeaders      map[string]string
	Retry             *RetryPolicy
	AllowInsecureHTTP bool
}

type openAIChatRequest struct {
	Model         string              `json:"model"`
	Messages      []openAIMessage     `json:"messages"`
	Tools         []openAITool        `json:"tools,omitempty"`
	MaxTokens     int                 `json:"max_tokens,omitempty"`
	Stream        bool                `json:"stream"`
	StreamOptions *openAIStreamOpts   `json:"stream_options,omitempty"`
	Provider      *openRouterProvider `json:"provider,omitempty"`
}

type openAIStreamOpts struct {
	IncludeUsage bool `json:"include_usage"`
}

type openRouterProvider struct {
	ZDR bool `json:"zdr,omitempty"`
}

type openAIMessage struct {
	Role       string           `json:"role"`
	Content    any              `json:"content,omitempty"`
	ToolCalls  []openAIToolCall `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
	Name       string           `json:"name,omitempty"`
}

type openAIToolCall struct {
	ID       string             `json:"id"`
	Type     string             `json:"type"`
	Function openAIFunctionCall `json:"function"`
}

type openAIFunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type openAITool struct {
	Type     string             `json:"type"`
	Function openAIFunctionDecl `json:"function"`
}

type openAIFunctionDecl struct {
	Name        string       `json:"name"`
	Description string       `json:"description,omitempty"`
	Parameters  tools.Schema `json:"parameters"`
}

// OpenAICompatEndpoint resolves the `/v1/chat/completions` URL for baseURL and
// enforces HTTPS (or loopback HTTP unless allowInsecureHTTP is true).
func OpenAICompatEndpoint(baseURL string, allowInsecureHTTP bool) (string, error) {
	ep, err := validateCatalogURL(baseURL, allowInsecureHTTP)
	if err != nil {
		return "", err
	}
	base := strings.TrimRight(ep, "/")
	switch {
	case strings.HasSuffix(base, "/chat/completions"):
		return base, nil
	case strings.HasSuffix(base, "/v1"):
		return base + "/chat/completions", nil
	default:
		return base + "/v1/chat/completions", nil
	}
}

// BuildOpenAICompatBody translates a canonical Gravity Request and tool
// declarations into an OpenAI-compatible / OpenRouter chat-completions JSON
// body (MODEL-14).
func BuildOpenAICompatBody(r Request, decls []tools.FunctionDeclaration, stream, zdr bool) ([]byte, error) {
	if err := r.Validate(); err != nil {
		return nil, err
	}
	r = r.WithDefaults()

	msgs := make([]openAIMessage, 0, len(r.Contents)+1)
	if strings.TrimSpace(r.System) != "" {
		msgs = append(msgs, openAIMessage{Role: "system", Content: r.System})
	}

	// Track call IDs assigned to FunctionCall parts so FunctionResponse parts
	// without an explicit ID pair cleanly in FIFO order.
	pendingIDs := map[string][]string{}
	synthSeq := 0
	nextID := func(name, existing string) string {
		if existing != "" {
			return existing
		}
		synthSeq++
		return fmt.Sprintf("call_%d", synthSeq)
	}

	for _, c := range r.Contents {
		switch c.Role {
		case RoleModel:
			var text strings.Builder
			var calls []openAIToolCall
			for _, p := range c.Parts {
				if p.Thought {
					// Reasoning/thought blocks are not re-sent as assistant output text.
					continue
				}
				if p.Text != "" {
					text.WriteString(p.Text)
				}
				if p.FunctionCall != nil {
					id := nextID(p.FunctionCall.Name, p.FunctionCall.ID)
					pendingIDs[p.FunctionCall.Name] = append(pendingIDs[p.FunctionCall.Name], id)
					argsJSON := "{}"
					if len(p.FunctionCall.Args) > 0 {
						b, err := json.Marshal(p.FunctionCall.Args)
						if err != nil {
							return nil, fmt.Errorf("marshal tool call %s args: %w", p.FunctionCall.Name, err)
						}
						argsJSON = string(b)
					}
					calls = append(calls, openAIToolCall{
						ID:   id,
						Type: "function",
						Function: openAIFunctionCall{
							Name:      p.FunctionCall.Name,
							Arguments: argsJSON,
						},
					})
				}
			}
			if text.Len() > 0 || len(calls) > 0 {
				msg := openAIMessage{
					Role:      "assistant",
					ToolCalls: calls,
				}
				if text.Len() > 0 {
					msg.Content = text.String()
				}
				msgs = append(msgs, msg)
			}

		default: // RoleUser
			var text strings.Builder
			var toolMsgs []openAIMessage
			var mediaParts []map[string]any
			hasMedia := false
			for _, p := range c.Parts {
				if p.InlineData != nil && strings.TrimSpace(p.InlineData.Data) != "" {
					hasMedia = true
				}
			}
			for _, p := range c.Parts {
				if p.FunctionResponse != nil {
					callID := p.FunctionResponse.ID
					if callID == "" {
						if q := pendingIDs[p.FunctionResponse.Name]; len(q) > 0 {
							callID = q[0]
							pendingIDs[p.FunctionResponse.Name] = q[1:]
						} else {
							callID = nextID(p.FunctionResponse.Name, "")
						}
					} else if q := pendingIDs[p.FunctionResponse.Name]; len(q) > 0 {
						// Consume matching explicit ID so later ID-less responses for the
						// same tool never pop a stale earlier call ID.
						for i, pending := range q {
							if pending == callID {
								pendingIDs[p.FunctionResponse.Name] = append(q[:i], q[i+1:]...)
								break
							}
						}
					}
					payload, err := json.Marshal(p.FunctionResponse.Response)
					if err != nil {
						return nil, fmt.Errorf("marshal tool response %s: %w", p.FunctionResponse.Name, err)
					}
					toolMsgs = append(toolMsgs, openAIMessage{
						Role:       "tool",
						ToolCallID: callID,
						Name:       p.FunctionResponse.Name,
						Content:    string(payload),
					})
					continue
				}
				if hasMedia {
					if p.Text != "" {
						mediaParts = append(mediaParts, map[string]any{
							"type": "text",
							"text": p.Text,
						})
					}
					if p.InlineData != nil && strings.TrimSpace(p.InlineData.Data) != "" {
						mime := strings.TrimSpace(p.InlineData.MIMEType)
						if mime == "" {
							mime = "application/octet-stream"
						}
						dataURI := "data:" + mime + ";base64," + p.InlineData.Data
						if strings.HasPrefix(mime, "image/") {
							mediaParts = append(mediaParts, map[string]any{
								"type":      "image_url",
								"image_url": map[string]any{"url": dataURI},
							})
						} else {
							filename := "attachment"
							if mime == "application/pdf" {
								filename = "attachment.pdf"
							}
							mediaParts = append(mediaParts, map[string]any{
								"type": "file",
								"file": map[string]any{
									"filename":  filename,
									"file_data": dataURI,
								},
							})
						}
					}
					continue
				}
				if p.Text != "" {
					if text.Len() > 0 {
						text.WriteByte('\n')
					}
					text.WriteString(p.Text)
				}
			}
			// Emit tool results before any piggybacked user text (e.g. steering)
			// so tool messages remain immediately adjacent to assistant tool_calls.
			msgs = append(msgs, toolMsgs...)
			if hasMedia && len(mediaParts) > 0 {
				msgs = append(msgs, openAIMessage{
					Role:    "user",
					Content: mediaParts,
				})
			} else if text.Len() > 0 || len(toolMsgs) == 0 {
				msgs = append(msgs, openAIMessage{
					Role:    "user",
					Content: text.String(),
				})
			}
		}
	}

	var oaiTools []openAITool
	for _, d := range decls {
		params := d.Parameters
		if params.Type == "" {
			params.Type = "object"
		}
		oaiTools = append(oaiTools, openAITool{
			Type: "function",
			Function: openAIFunctionDecl{
				Name:        d.Name,
				Description: d.Description,
				Parameters:  params,
			},
		})
	}

	reqBody := openAIChatRequest{
		Model:     r.Model,
		Messages:  msgs,
		Tools:     oaiTools,
		MaxTokens: r.Config.MaxOutputTokens,
		Stream:    stream,
	}
	if stream {
		reqBody.StreamOptions = &openAIStreamOpts{IncludeUsage: true}
	}
	if zdr {
		reqBody.Provider = &openRouterProvider{ZDR: true}
	}
	return json.Marshal(reqBody)
}

// Stream sends r to the OpenAI-compatible / OpenRouter endpoint and streams
// decoded canonical StreamEvents (MODEL-14).
func (t *OpenAICompatTransport) Stream(ctx context.Context, r Request) (<-chan StreamEvent, error) {
	if strings.TrimSpace(t.APIKey) == "" {
		return nil, fmt.Errorf("openai-compat gateway needs an API key")
	}
	if t.ZDR {
		if zerr := CheckZDR(true, ZDRCapabilities{
			Backend:         BackendGateway,
			Endpoint:        t.BaseURL,
			GatewayEnforces: true,
		}); zerr != nil {
			return nil, zerr
		}
	}
	endpoint, err := OpenAICompatEndpoint(t.BaseURL, t.AllowInsecureHTTP && !t.ZDR)
	if err != nil {
		return nil, err
	}
	body, err := BuildOpenAICompatBody(r, t.Tools, true, t.ZDR)
	if err != nil {
		return nil, err
	}

	newReq := func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("Authorization", "Bearer "+t.APIKey)
		if t.ZDR {
			req.Header.Set("X-Zero-Data-Retention", "true")
		}
		for k, v := range t.ExtraHeaders {
			if strings.EqualFold(k, "Authorization") {
				continue // APIKey owns Authorization
			}
			if t.ZDR && strings.EqualFold(k, "X-Zero-Data-Retention") {
				continue // ZDR flag owns X-Zero-Data-Retention
			}
			req.Header.Set(k, v)
		}
		return req, nil
	}

	resp, status, hdr, data, err := doWithRetry(ctx, clientOrDefault(t.Client), policyOrDefault(t.Retry), newReq)
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, classifyOpenAIHTTPError(status, hdr, data)
	}

	out := make(chan StreamEvent)
	go func() {
		defer close(out)
		defer resp.Body.Close()
		for ev := range DecodeOpenAICompatSSE(ctx, resp.Body) {
			if !send(ctx, out, ev) {
				return
			}
		}
	}()
	return out, nil
}

type openAIStreamChunk struct {
	Choices []struct {
		Delta struct {
			Content          string `json:"content"`
			Reasoning        string `json:"reasoning"`
			ReasoningContent string `json:"reasoning_content"`
			Refusal          string `json:"refusal"`
			ToolCalls        []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	PromptFeedback *struct {
		BlockReason        string `json:"blockReason"`
		BlockReasonMessage string `json:"blockReasonMessage"`
	} `json:"promptFeedback"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    any    `json:"code"`
	} `json:"error"`
	Usage *struct {
		PromptTokens        int `json:"prompt_tokens"`
		CompletionTokens    int `json:"completion_tokens"`
		PromptTokensDetails *struct {
			CachedTokens int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
		CompletionTokensDetails *struct {
			ReasoningTokens int `json:"reasoning_tokens"`
		} `json:"completion_tokens_details"`
	} `json:"usage"`
}

type toolCallAccum struct {
	id   string
	name string
	args strings.Builder
}

// maxOpenAIToolArgsBytes bounds cumulative tool-call argument bytes across SSE
// frames in one response so a misbehaving server cannot exhaust memory with
// many small chunks. A var so tests can tighten it.
var maxOpenAIToolArgsBytes = 8 * 1024 * 1024

const maxOpenAIToolCalls = 256

// DecodeOpenAICompatSSE decodes an OpenAI/OpenRouter `text/event-stream` body
// into Gravity's canonical StreamEvents. It reassembles chunked `tool_calls`,
// reports inline errors/refusals/prompt blocks, and fails loudly if the stream
// truncates before `finish_reason` or `[DONE]`.
func DecodeOpenAICompatSSE(ctx context.Context, body io.Reader) <-chan StreamEvent {
	out := make(chan StreamEvent)
	go func() {
		defer close(out)
		sc := bufio.NewScanner(body)
		sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)

		toolCalls := map[int]*toolCallAccum{}
		totalToolArgsBytes := 0
		sawDone := false
		sawFinish := false
		emittedTools := false
		var pendingUsage *Usage

		flushTools := func(finishReason string) bool {
			if len(toolCalls) == 0 || emittedTools {
				return true
			}
			indices := make([]int, 0, len(toolCalls))
			for idx := range toolCalls {
				indices = append(indices, idx)
			}
			sort.Ints(indices)
			parts := make([]Part, 0, len(indices))
			for _, idx := range indices {
				acc := toolCalls[idx]
				if acc.name == "" {
					send(ctx, out, StreamEvent{Err: fmt.Errorf("openai-compat tool call %d missing function name", idx)})
					return false
				}
				rawArgs := strings.TrimSpace(acc.args.String())
				argsMap := map[string]any{}
				if rawArgs != "" {
					if err := json.Unmarshal([]byte(rawArgs), &argsMap); err != nil {
						send(ctx, out, StreamEvent{Err: fmt.Errorf("openai-compat tool call %q has malformed JSON arguments: %w", acc.name, err)})
						return false
					}
				}
				parts = append(parts, Part{
					FunctionCall: &FunctionCall{
						ID:   acc.id,
						Name: acc.name,
						Args: argsMap,
					},
				})
			}
			emittedTools = true
			ev := StreamEvent{
				Parts:        parts,
				FinishReason: finishReason,
				Usage:        pendingUsage,
			}
			pendingUsage = nil
			return send(ctx, out, ev)
		}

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
				if !flushTools("TOOL_CALLS") {
					return
				}
				if pendingUsage != nil {
					if !send(ctx, out, StreamEvent{Usage: pendingUsage}) {
						return
					}
					pendingUsage = nil
				}
				break
			}

			var ch openAIStreamChunk
			if err := json.Unmarshal([]byte(payload), &ch); err != nil {
				send(ctx, out, StreamEvent{Err: fmt.Errorf("decode openai-compat event: %w", err)})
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
				send(ctx, out, StreamEvent{Err: fmt.Errorf("openai-compat stream error: %s", msg)})
				return
			}
			if ch.PromptFeedback != nil && ch.PromptFeedback.BlockReason != "" {
				reason := sanitizeForTerminal(ch.PromptFeedback.BlockReason)
				msg := sanitizeForTerminal(ch.PromptFeedback.BlockReasonMessage)
				if msg != "" {
					send(ctx, out, StreamEvent{Err: fmt.Errorf("prompt blocked (%s): %s", reason, msg)})
				} else {
					send(ctx, out, StreamEvent{Err: fmt.Errorf("prompt blocked (%s)", reason)})
				}
				return
			}

			if ch.Usage != nil {
				u := &Usage{
					InputTokens:  ch.Usage.PromptTokens,
					OutputTokens: ch.Usage.CompletionTokens,
				}
				if ch.Usage.PromptTokensDetails != nil {
					u.CachedInputTokens = ch.Usage.PromptTokensDetails.CachedTokens
				}
				if ch.Usage.CompletionTokensDetails != nil {
					// OpenAI/OpenRouter completion_tokens includes reasoning_tokens,
					// whereas Gravity's Usage.OutputTokens holds non-thought output
					// tokens (matching Gemini's disjoint candidatesTokenCount +
					// thoughtsTokenCount semantics used by Usage.Cost and Usage.Total).
					u.ThoughtTokens = ch.Usage.CompletionTokensDetails.ReasoningTokens
					if u.ThoughtTokens > 0 {
						u.OutputTokens -= u.ThoughtTokens
						if u.OutputTokens < 0 {
							u.OutputTokens = 0
						}
					}
				}
				pendingUsage = u
			}

			if len(ch.Choices) == 0 {
				if pendingUsage != nil && (sawFinish || emittedTools) {
					if !send(ctx, out, StreamEvent{Usage: pendingUsage}) {
						return
					}
					pendingUsage = nil
				}
				continue
			}

			choice := ch.Choices[0]
			if choice.Delta.Refusal != "" {
				send(ctx, out, StreamEvent{Err: fmt.Errorf("model refused request: %s", sanitizeForTerminal(choice.Delta.Refusal))})
				return
			}

			var parts []Part
			if rtxt := choice.Delta.Reasoning; rtxt != "" {
				parts = append(parts, Part{Text: rtxt, Thought: true})
			} else if rtxt := choice.Delta.ReasoningContent; rtxt != "" {
				parts = append(parts, Part{Text: rtxt, Thought: true})
			}
			if choice.Delta.Content != "" {
				parts = append(parts, Part{Text: choice.Delta.Content})
			}
			for _, tc := range choice.Delta.ToolCalls {
				acc, ok := toolCalls[tc.Index]
				if !ok {
					if len(toolCalls) >= maxOpenAIToolCalls {
						send(ctx, out, StreamEvent{Err: fmt.Errorf("openai-compat tool call count exceeds %d cap", maxOpenAIToolCalls)})
						return
					}
					acc = &toolCallAccum{}
					toolCalls[tc.Index] = acc
				}
				if tc.ID != "" {
					acc.id = tc.ID
				}
				if tc.Function.Name != "" {
					if len(acc.name)+len(tc.Function.Name) > 1024 {
						send(ctx, out, StreamEvent{Err: fmt.Errorf("openai-compat tool call name exceeds length cap")})
						return
					}
					acc.name += tc.Function.Name
				}
				if tc.Function.Arguments != "" {
					if totalToolArgsBytes+len(tc.Function.Arguments) > maxOpenAIToolArgsBytes {
						send(ctx, out, StreamEvent{Err: fmt.Errorf("openai-compat tool call arguments exceed %d byte cap", maxOpenAIToolArgsBytes)})
						return
					}
					acc.args.WriteString(tc.Function.Arguments)
					totalToolArgsBytes += len(tc.Function.Arguments)
				}
			}

			mappedFinish := mapOpenAIFinishReason(choice.FinishReason)
			if mappedFinish != "" {
				sawFinish = true
			}

			if mappedFinish != "" && len(toolCalls) > 0 && !emittedTools {
				// Emit any text chunk first, then flush reassembled tool calls with finishReason.
				if len(parts) > 0 {
					if !send(ctx, out, StreamEvent{Parts: parts}) {
						return
					}
				}
				if !flushTools(mappedFinish) {
					return
				}
				continue
			}

			if len(parts) > 0 || mappedFinish != "" || (pendingUsage != nil && sawFinish) {
				ev := StreamEvent{
					Parts:        parts,
					FinishReason: mappedFinish,
				}
				if sawFinish && pendingUsage != nil {
					ev.Usage = pendingUsage
					pendingUsage = nil
				}
				if !send(ctx, out, ev) {
					return
				}
			}
		}

		if err := sc.Err(); err != nil {
			send(ctx, out, StreamEvent{Err: err})
			return
		}
		if ctx.Err() != nil {
			return
		}
		// Non-silent truncation check: an SSE response that closed without
		// either a finish_reason or [DONE] was truncated in flight.
		if !sawDone && !sawFinish {
			send(ctx, out, StreamEvent{Err: fmt.Errorf("openai-compat stream truncated before finish_reason or [DONE]")})
		}
	}()
	return out
}

func mapOpenAIFinishReason(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return ""
	case "stop":
		return "STOP"
	case "tool_calls", "function_call":
		return "TOOL_CALLS"
	case "length":
		return "MAX_TOKENS"
	case "content_filter":
		return "SAFETY"
	default:
		return strings.ToUpper(strings.TrimSpace(raw))
	}
}

func classifyOpenAIHTTPError(status int, hdr http.Header, data []byte) error {
	if aip := errs.ParseAIP(data); aip != nil && aip.Reason != errs.ReasonModelBackendError {
		if status == http.StatusTooManyRequests || aip.Reason == errs.ReasonModelRateLimited {
			attachRateLimitHeaders(aip, hdr)
		}
		return aip
	}
	msg := sanitizeForTerminal(extractOpenAIErrorMessage(data))
	if msg == "" {
		msg = fmt.Sprintf("openai-compat gateway returned HTTP %d", status)
	}
	switch status {
	case http.StatusTooManyRequests:
		e := errs.New(errs.ReasonModelRateLimited, msg, map[string]string{"httpStatus": "429"})
		attachRateLimitHeaders(e, hdr)
		return e
	case http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return errs.New(errs.ReasonModelUnavailable, msg, map[string]string{"httpStatus": fmt.Sprintf("%d", status)})
	default:
		return errs.New(errs.ReasonModelBackendError, fmt.Sprintf("openai-compat gateway returned %d: %s", status, msg),
			map[string]string{"httpStatus": fmt.Sprintf("%d", status)})
	}
}

func extractOpenAIErrorMessage(data []byte) string {
	var env struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(data, &env) == nil && strings.TrimSpace(env.Error.Message) != "" {
		return env.Error.Message
	}
	return string(data)
}
