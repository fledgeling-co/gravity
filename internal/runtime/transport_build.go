package runtime

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/lprhodes/gravity/internal/model"
	"github.com/lprhodes/gravity/internal/tools"
)

// Transport construction (§8.1). BuildAPIKeyTransport wires the public Gemini API
// path: a bare generateContent body (no Cloud Code envelope) with the api key in
// the x-goog-api-key header. The subscription (Cloud Code) path adds the envelope
// and a bearer token; it is built by BuildSubscriptionTransport, which the caller
// supplies a token and agy identity to. Both return the one injectable Transport
// the loop consumes, so the live path and the fake share the loop code (ENG-3).

// apiKeyBody is the public generateContent request body (no envelope).
type apiKeyBody struct {
	Contents          []model.Content `json:"contents"`
	SystemInstruction *sysInstruction `json:"systemInstruction,omitempty"`
	Tools             []apiToolBlock  `json:"tools,omitempty"`
	GenerationConfig  genConfig       `json:"generationConfig"`
}

// apiToolBlock wraps the function declarations as the API expects.
type apiToolBlock struct {
	FunctionDeclarations []tools.FunctionDeclaration `json:"functionDeclarations"`
}

type sysInstruction struct {
	Parts []model.Part `json:"parts"`
}

type genConfig struct {
	MaxOutputTokens int `json:"maxOutputTokens,omitempty"`
}

// BuildAPIKeyTransport builds the transport for an api-key account (AUTH-16). The
// model id is fixed into the URL per the public API's path shape.
func BuildAPIKeyTransport(client *http.Client, host, modelID, apiKey string, extraDecls ...tools.FunctionDeclaration) (*model.HTTPTransport, error) {
	if strings.TrimSpace(apiKey) == "" {
		return nil, fmt.Errorf("the api-key backend needs an API key; run gty auth login and select an api-key account, or set GEMINI_API_KEY")
	}
	if host == "" {
		host = model.GeminiAPIHost
	}
	return &model.HTTPTransport{
		Client:         client,
		URL:            model.APIKeyStreamURL(host, modelID),
		UnwrapResponse: false,
		Build: func(r model.Request) ([]byte, error) {
			r = r.WithDefaults()
			body := apiKeyBody{
				Contents:         r.Contents,
				GenerationConfig: genConfig{MaxOutputTokens: r.Config.MaxOutputTokens},
				Tools:            []apiToolBlock{{FunctionDeclarations: append(tools.FunctionDeclarations(), extraDecls...)}},
			}
			if strings.TrimSpace(r.System) != "" {
				body.SystemInstruction = &sysInstruction{Parts: []model.Part{{Text: r.System}}}
			}
			return json.Marshal(body)
		},
		SetHeaders: func(h http.Header) { h.Set("x-goog-api-key", apiKey) },
	}, nil
}

// BuildSubscriptionTransport builds the transport for the subscription (Cloud
// Code) backend presenting as agy (AUTH-1): the request is wrapped in the Cloud
// Code envelope (AUTH-10), the reply is unwrapped from {"response": …}, and the
// bearer token and agy User-Agent are set per request. token and userAgent come
// from the account/keyring and the agy identity (AUTH-2, AUTH-7); the exact
// envelope wrapper is confirmed against a live capture in M1 (§24 q9).
func BuildSubscriptionTransport(client *http.Client, host, userAgent string, token func() (string, error), sessionIDs func() (session, cascade, trajectory, request string)) *model.HTTPTransport {
	if host == "" {
		host = model.CloudCodeHost
	}
	return &model.HTTPTransport{
		Client:         client,
		URL:            model.StreamGenerateContentURL(host),
		UnwrapResponse: true,
		Build: func(r model.Request) ([]byte, error) {
			r = r.WithDefaults()
			sid, cid, tid, rid := sessionIDs()
			env := model.NewEnvelope(sid, cid, tid, rid, r, 0)
			return json.Marshal(env)
		},
		SetHeaders: func(h http.Header) {
			h.Set("User-Agent", userAgent)
			if token != nil {
				if tok, err := token(); err == nil && tok != "" {
					h.Set("Authorization", "Bearer "+tok)
				}
			}
		},
	}
}
