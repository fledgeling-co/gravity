package runtime

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/tools"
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
	Tools             []any           `json:"tools,omitempty"`
	ToolConfig        *toolConfig     `json:"toolConfig,omitempty"`
	GenerationConfig  genConfig       `json:"generationConfig"`
}

// toolConfig carries the flag the API requires when built-in tools (google_search,
// url_context) are combined with function declarations: without
// includeServerSideToolInvocations the endpoint rejects the request
// ("Please enable tool_config.include_server_side_tool_invocations to use Built-in
// tools with Function calling", observed live 2026-11-24). Set only when web
// search is on, so a functions-only request is unchanged (TOOL-3).
// FunctionCallingConfig carries the tool-choice mode when it is not the default
// (TOOL-6).
type toolConfig struct {
	IncludeServerSideToolInvocations bool                   `json:"includeServerSideToolInvocations,omitempty"`
	FunctionCallingConfig            *functionCallingConfig `json:"functionCallingConfig,omitempty"`
}

// apiToolBlock wraps the function declarations as the API expects.
type apiToolBlock struct {
	FunctionDeclarations []tools.FunctionDeclaration `json:"functionDeclarations"`
}

type sysInstruction struct {
	Parts []model.Part `json:"parts"`
}

type genConfig struct {
	MaxOutputTokens int             `json:"maxOutputTokens,omitempty"`
	ThinkingConfig  *apiThinkConfig `json:"thinkingConfig,omitempty"`
}

// apiThinkConfig is generationConfig.thinkingConfig on the public API (MODEL-5):
// the same field the Cloud Code envelope carries, with the level as an uppercase
// enum name. Sent only when the user picked a level; otherwise the model's own
// default applies and the field is omitted.
type apiThinkConfig struct {
	ThinkingLevel string `json:"thinkingLevel"`
}

// apiThinking maps a thinking level to the public-API config, or nil when unset
// or not accepted by the public API (xhigh is subscription-only, MODEL-5).
func apiThinking(l model.ThinkingLevel) *apiThinkConfig {
	if l == "" || !l.PublicAPIValid() {
		return nil
	}
	return &apiThinkConfig{ThinkingLevel: strings.ToUpper(string(l))}
}

// BuildAPIKeyTransport builds the transport for an api-key account (AUTH-16). The
// model id is fixed into the URL per the public API's path shape. surface
// decides the declared tools and the calling mode (TOOL-6/7, PLAN-2). webSearch
// adds the Gemini built-in google_search and url_context tool blocks alongside
// the function declarations (TOOL-3); Gemini 3/4 combine built-in tools with
// custom functions.
func BuildAPIKeyTransport(client *http.Client, host, modelID, apiKey string, webSearch bool, surface ToolSurface) (*model.HTTPTransport, error) {
	if strings.TrimSpace(apiKey) == "" {
		return nil, fmt.Errorf("the api-key backend needs an API key; run gty auth login and select an api-key account, or set GEMINI_API_KEY")
	}
	if host == "" {
		host = model.GeminiAPIHost
	}
	endpointURL, err := model.BuildAPIKeyStreamURL(host, modelID)
	if err != nil {
		return nil, fmt.Errorf("invalid Gemini API stream URL for model %q: %w", modelID, err)
	}
	decls := surface.Declarations()
	return &model.HTTPTransport{
		Client:         client,
		URL:            endpointURL,
		UnwrapResponse: false,
		Build: func(r model.Request) ([]byte, error) {
			r = r.WithDefaults()
			toolBlocks := []any{apiToolBlock{FunctionDeclarations: decls}}
			body := apiKeyBody{
				Contents:         r.Contents,
				GenerationConfig: genConfig{MaxOutputTokens: r.Config.MaxOutputTokens, ThinkingConfig: apiThinking(r.Config.Thinking)},
			}
			tc := toolConfig{FunctionCallingConfig: surface.callingConfig()}
			if webSearch {
				for _, b := range tools.WebSearchToolBlocks() {
					toolBlocks = append(toolBlocks, b)
				}
				// combining built-ins with functions requires this flag (TOOL-3)
				tc.IncludeServerSideToolInvocations = true
			}
			if tc.IncludeServerSideToolInvocations || tc.FunctionCallingConfig != nil {
				body.ToolConfig = &tc
			}
			body.Tools = toolBlocks
			if strings.TrimSpace(r.System) != "" {
				body.SystemInstruction = &sysInstruction{Parts: []model.Part{{Text: r.System}}}
			}
			return json.Marshal(body)
		},
		SetHeaders: func(h http.Header) error { h.Set("x-goog-api-key", apiKey); return nil },
	}, nil
}

// SubscriptionTools shapes a surface's declarations as the tool block the agy
// envelope carries ([{functionDeclarations: […]}]). The subscription path sends
// no tool config: agy's measured request has none, and a field it never sends
// would mark the request as not agy's (AUTH-2), so TOOL-6's validated mode
// applies on the api-key path only.
func SubscriptionTools(surface ToolSurface) any {
	return []any{apiToolBlock{FunctionDeclarations: surface.Declarations()}}
}

// SubscriptionConfig carries the per-conversation identity and the bootstrap
// facts the agy envelope needs (AUTH-10). The three ids are stable for one
// conversation, so Google keeps one session and the server-side prompt cache is
// reached across turns. Project and ModelEnum come from the loadCodeAssist /
// fetchAvailableModels bootstrap; Tools is the pre-shaped tool block. EpochMs
// defaults to the wall clock when nil.
type SubscriptionConfig struct {
	Host         string
	UserAgent    string
	Token        func() (string, error)
	TokenContext func(context.Context) (string, error)
	SessionID    string
	CascadeID    string
	TrajectoryID string
	Project      string
	ModelEnum    string
	Tools        any
	EpochMs      func() int64
}

// BuildSubscriptionTransport builds the transport for the subscription (Cloud
// Code) backend presenting as agy (AUTH-1): the request is wrapped in the agy
// envelope (AUTH-10, shape measured 2026-11-22), the reply is unwrapped from
// {"response": …}, and the bearer token and agy User-Agent are the only identity
// headers set (nothing else, so the caller looks exactly like agy — AUTH-2). The
// per-call transcript counters (content count, prior model calls) are derived
// from the request so requestId and the labels number the way agy's do.
func BuildSubscriptionTransport(client *http.Client, cfg SubscriptionConfig) *model.HTTPTransport {
	host := cfg.Host
	if host == "" {
		host = model.CloudCodeHost
	}
	httpClient := client
	if cfg.TokenContext != nil {
		// Resolve the bearer token inside a RoundTripper so the request's
		// context (cancellation / deadline) flows directly into TokenContext(ctx).
		var cp http.Client
		if client != nil {
			cp = *client
		} else {
			cp = http.Client{Timeout: model.HTTPTimeout}
		}
		cp.Transport = &tokenContextRoundTripper{
			base:  cp.Transport,
			token: cfg.TokenContext,
		}
		httpClient = &cp
	}
	return &model.HTTPTransport{
		Client:         httpClient,
		URL:            model.StreamGenerateContentURL(host),
		UnwrapResponse: true,
		Build: func(r model.Request) ([]byte, error) {
			// Match agy's maxOutputTokens on the wire (AUTH-2), not gravity's smaller
			// api-key default, so the subscription request is indistinguishable.
			if r.Config.MaxOutputTokens == 0 || r.Config.MaxOutputTokens == model.DefaultMaxOutputTokens {
				r.Config.MaxOutputTokens = model.SubscriptionMaxOutputTokens
			}
			r = r.WithDefaults()
			epoch := time.Now().UnixMilli()
			if cfg.EpochMs != nil {
				epoch = cfg.EpochMs()
			}
			r.Model = agyModelID(r.Model, r.Config.Thinking) // agy sends the effort-suffixed id (AUTH-2)
			env := model.NewEnvelope(r, model.EnvelopeParams{
				Project:         cfg.Project,
				SessionID:       cfg.SessionID,
				CascadeID:       cfg.CascadeID,
				TrajectoryID:    cfg.TrajectoryID,
				EpochMs:         epoch,
				ContentCount:    len(r.Contents),
				PriorModelCalls: priorModelCalls(r.Contents),
				ModelEnum:       cfg.ModelEnum,
				Tools:           cfg.Tools,
			})
			return json.Marshal(env)
		},
		SetHeaders: func(h http.Header) error {
			// Resolve the bearer first: if the token cannot be produced (a failed
			// refresh), abort rather than send an unauthenticated request presenting
			// as agy. The caller maps this to SUBSCRIPTION_AUTH_EXPIRED (AUTH-11).
			// When TokenContext is configured, tokenContextRoundTripper attaches the
			// bearer using req.Context() before the request hits the wire.
			if cfg.TokenContext == nil && cfg.Token != nil {
				tok, err := cfg.Token()
				if err != nil {
					return fmt.Errorf("subscription token unavailable (sign in again): %w", err)
				}
				if tok == "" {
					return fmt.Errorf("subscription token is empty (sign in again)")
				}
				h.Set("Authorization", "Bearer "+tok)
			}
			h.Set("User-Agent", cfg.UserAgent)
			return nil
		},
	}
}

type tokenContextRoundTripper struct {
	base  http.RoundTripper
	token func(context.Context) (string, error)
}

func (rt *tokenContextRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	tok, err := rt.token(req.Context())
	if err != nil {
		return nil, fmt.Errorf("subscription token unavailable (sign in again): %w", err)
	}
	if tok == "" {
		return nil, fmt.Errorf("subscription token is empty (sign in again)")
	}
	r2 := req.Clone(req.Context())
	r2.Header.Set("Authorization", "Bearer "+tok)
	base := rt.base
	if base == nil {
		base = http.DefaultTransport
	}
	return base.RoundTrip(r2)
}

// priorModelCalls counts the model turns already in the transcript, which agy
// uses to number labels.request_id (0, 1, 2 across successive calls).
func priorModelCalls(contents []model.Content) int {
	n := 0
	for _, c := range contents {
		if c.Role == model.RoleModel {
			n++
		}
	}
	return n
}

// agyModelID returns the model id agy puts in the envelope: the base id with the
// thinking level as a suffix (e.g. gemini-4-neon + xhigh -> gemini-4-neon-xhigh),
// matching agy's wire form (AUTH-2). A base id that already carries a known
// suffix, or no thinking level, is returned unchanged.
func agyModelID(base string, think model.ThinkingLevel) string {
	if think == "" {
		return base
	}
	suffix := "-" + string(think)
	if len(base) >= len(suffix) && base[len(base)-len(suffix):] == suffix {
		return base
	}
	for _, s := range []string{"-low", "-medium", "-high", "-xhigh"} {
		if len(base) >= len(s) && base[len(base)-len(s):] == s {
			return base // already suffixed with some level
		}
	}
	return base + suffix
}
