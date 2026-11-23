package model

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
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
	r = r.WithDefaults()
	msgs := make([]gatewayMessage, 0, len(r.Contents)+1)
	if strings.TrimSpace(r.System) != "" {
		msgs = append(msgs, gatewayMessage{Role: "system", Content: r.System})
	}
	for _, c := range r.Contents {
		var text strings.Builder
		for _, p := range c.Parts {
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
// chat-completions endpoint under baseURL, Bearer auth, JSON content type. The
// caller sends it with its own http.Client.
func GatewayRequest(baseURL, apiKey string, body []byte) (*http.Request, error) {
	if strings.TrimSpace(apiKey) == "" {
		return nil, fmt.Errorf("gateway backend needs an API key")
	}
	url := strings.TrimRight(baseURL, "/") + "/chat/completions"
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	return req, nil
}
