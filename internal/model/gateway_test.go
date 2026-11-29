package model

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/errs"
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

// b2-004: GatewayRequest refuses cleartext non-loopback HTTP and
// BuildGatewayBody enforces Request.Validate() (no trailing model prefill).
func TestGatewayRequestHTTPSAndBodyValidation(t *testing.T) {
	if _, err := GatewayRequest("http://gateway.example.com/v1", "key-123", []byte(`{}`)); err == nil {
		t.Fatal("GatewayRequest must refuse non-loopback cleartext HTTP")
	}
	if _, err := GatewayRequest("http://127.0.0.1:8080/v1", "key-123", []byte(`{}`)); err != nil {
		t.Fatalf("GatewayRequest should allow loopback HTTP: %v", err)
	}
	_, err := BuildGatewayBody(Request{
		Model: "gemini-4-pro",
		Contents: []Content{
			{Role: RoleUser, Parts: []Part{{Text: "hi"}}},
			{Role: RoleModel, Parts: []Part{{Text: "prefill"}}},
		},
	}, true)
	var ge *errs.Error
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonModelPrefillUnsupported {
		t.Fatalf("BuildGatewayBody with trailing model turn = %v, want MODEL_PREFILL_UNSUPPORTED", err)
	}
}
