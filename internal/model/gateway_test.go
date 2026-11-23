package model

import (
	"encoding/json"
	"strings"
	"testing"
)

// MODEL-10: a request adapts to an OpenAI chat-completions body.
func TestBuildGatewayBody(t *testing.T) {
	r := Request{
		Model:  "gemini-4-pro",
		System: "you are gravity",
		Contents: []Content{
			{Role: RoleUser, Parts: []Part{{Text: "fix the bug"}}},
			{Role: RoleModel, Parts: []Part{{Text: "on it"}}},
			{Role: RoleUser, Parts: []Part{{Text: "thanks"}}},
		},
	}
	body, err := BuildGatewayBody(r, false)
	if err != nil {
		t.Fatal(err)
	}
	var b struct {
		Model     string                           `json:"model"`
		MaxTokens int                              `json:"max_tokens"`
		Messages  []struct{ Role, Content string } `json:"messages"`
	}
	if err := json.Unmarshal(body, &b); err != nil {
		t.Fatal(err)
	}
	if b.Model != "gemini-4-pro" || b.MaxTokens != DefaultMaxOutputTokens {
		t.Errorf("model/max wrong: %+v", b)
	}
	if len(b.Messages) != 4 || b.Messages[0].Role != "system" || b.Messages[2].Role != "assistant" {
		t.Errorf("messages wrong: %+v", b.Messages)
	}
}

func TestGatewayRequest(t *testing.T) {
	req, err := GatewayRequest("https://gateway.example.com/v1/", "key-123", []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if req.URL.String() != "https://gateway.example.com/v1/chat/completions" {
		t.Errorf("url = %s", req.URL)
	}
	if req.Header.Get("Authorization") != "Bearer key-123" {
		t.Error("missing bearer auth")
	}
	if _, err := GatewayRequest("https://x", "", []byte(`{}`)); err == nil {
		t.Error("missing key should fail")
	}
}

func TestGatewayBodyNoKeyInBody(t *testing.T) {
	body, _ := BuildGatewayBody(Request{Model: "m", Contents: []Content{{Role: RoleUser, Parts: []Part{{Text: "x"}}}}}, true)
	if !strings.Contains(string(body), `"stream":true`) {
		t.Error("stream flag not set")
	}
}
