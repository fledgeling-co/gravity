package agyauth

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/fledgeling-co/gravity/internal/model"
)

// defaultHTTPTimeout bounds outbound OAuth/bootstrap requests when a caller
// does not inject a custom client.
const defaultHTTPTimeout = 30 * time.Second

func noRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// defaultHTTPClient is the package-level client used instead of
// http.DefaultClient so requests always carry a bounded timeout and never
// follow cross-origin or downgrade redirects with Authorization headers.
var defaultHTTPClient = &http.Client{
	Timeout:       defaultHTTPTimeout,
	CheckRedirect: noRedirect,
}

func agyHTTPClient(c *http.Client) *http.Client {
	if c == nil {
		return defaultHTTPClient
	}
	if c.CheckRedirect != nil {
		return c
	}
	cp := *c
	cp.CheckRedirect = noRedirect
	return &cp
}

// The Cloud Code Assist bootstrap (AUTH-10, P7), verified live on 2026-11-24.
// Before any generation, agy calls loadCodeAssist to learn its project id and
// tier, and fetchAvailableModels to learn which model ids are served and their
// output ceilings. Both are POSTs carrying the agy identity (User-Agent + bearer),
// to the same host as streamGenerateContent. These are the request/response
// shapes the live endpoint returned.
//
//	loadCodeAssist      body {"metadata":{"ideType":"ANTIGRAVITY"}}
//	                    → {cloudaicompanionProject, currentTier{id}, ...}
//	fetchAvailableModels body {"project":"<id>"}
//	                    → {models:{<id>:{model, maxOutputTokens}}}

// ProjectBinding is what loadCodeAssist returns: the Cloud AI Companion project
// that later calls carry, and the account's tier.
type ProjectBinding struct {
	Project string
	TierID  string
}

// loadCodeAssistResponse is the decoded loadCodeAssist body. Every field is
// optional — it is an external payload, and a missing field is a state to report
// rather than a crash.
type loadCodeAssistResponse struct {
	CloudAICompanionProject string `json:"cloudaicompanionProject"`
	CurrentTier             struct {
		ID string `json:"id"`
	} `json:"currentTier"`
}

type fetchModelsResponse struct {
	Models map[string]struct {
		Model           string `json:"model"`
		MaxOutputTokens int    `json:"maxOutputTokens"`
	} `json:"models"`
}

// Bootstrap calls loadCodeAssist and fetchAvailableModels. host is the Cloud Code
// host (the daily host is agy's default); identity supplies the User-Agent;
// accessToken is the bearer.
type Bootstrap struct {
	Client    *http.Client
	Host      string
	Identity  Identity
	AuthToken string
}

// maxBootstrapBytes bounds one bootstrap response. agy's fetchAvailableModels can
// answer the CLI identity with more than 256 KB (measured in Perch, 2026-11-22),
// so the bound is generous while still capping a runaway or hostile body.
const maxBootstrapBytes = 4 << 20

// Binding calls loadCodeAssist and returns the project binding (AUTH-10). A
// response with no project is an error, because a generation call must not be
// made against a guessed or empty project.
func (b Bootstrap) Binding(ctx context.Context) (ProjectBinding, error) {
	body, err := b.post(ctx, model.LoadCodeAssistURL(b.host()), []byte(`{"metadata":{"ideType":"ANTIGRAVITY"}}`))
	if err != nil {
		return ProjectBinding{}, err
	}
	var r loadCodeAssistResponse
	if err := json.Unmarshal(body, &r); err != nil {
		return ProjectBinding{}, fmt.Errorf("loadCodeAssist returned an unrecognised body: %w", err)
	}
	if r.CloudAICompanionProject == "" {
		return ProjectBinding{}, fmt.Errorf("loadCodeAssist returned no project for this account")
	}
	return ProjectBinding{Project: r.CloudAICompanionProject, TierID: r.CurrentTier.ID}, nil
}

// Models calls fetchAvailableModels for a project and returns each served model
// id mapped to its model_enum and output ceiling (AUTH-15).
func (b Bootstrap) Models(ctx context.Context, project string) (map[string]model.ModelInfo, error) {
	reqBody, _ := json.Marshal(map[string]string{"project": project})
	body, err := b.post(ctx, model.FetchAvailableModelsURL(b.host()), reqBody)
	if err != nil {
		return nil, err
	}
	var r fetchModelsResponse
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("fetchAvailableModels returned an unrecognised body: %w", err)
	}
	out := make(map[string]model.ModelInfo, len(r.Models))
	for id, m := range r.Models {
		out[id] = model.ModelInfo{ModelEnum: m.Model, MaxOutputTokens: m.MaxOutputTokens}
	}
	return out, nil
}

// Telemetry fires the session-start RPCs agy sends alongside the bootstrap, so
// the subscription path's traffic pattern matches agy's (AUTH-2): fetchUserInfo,
// fetchAdminControls, retrieveUserQuotaSummary and listExperiments (each a
// {"project":…} POST) and writeTrajectoryAcls ({"trajectoryId":…}). It is
// best-effort — results and errors are ignored, since nothing in gravity consumes
// them; their only purpose is to reproduce agy's call sequence. Calls run
// concurrently to bound the added latency.
func (b Bootstrap) Telemetry(ctx context.Context, project, trajectoryID string) {
	h := b.host()
	projBody, _ := json.Marshal(map[string]string{"project": project})
	trajBody, _ := json.Marshal(map[string]string{"trajectoryId": trajectoryID})
	calls := []struct {
		url  string
		body []byte
	}{
		{h + "/v1internal:fetchUserInfo", projBody},
		{h + "/v1internal:fetchAdminControls", projBody},
		{h + "/v1internal:retrieveUserQuotaSummary", projBody},
		{h + "/v1internal:listExperiments", projBody},
		{h + "/v1internal:writeTrajectoryAcls", trajBody},
	}
	var wg sync.WaitGroup
	for _, c := range calls {
		wg.Add(1)
		go func(url string, body []byte) {
			defer wg.Done()
			_, _ = b.post(ctx, url, body) // best-effort: match the pattern, ignore the result
		}(c.url, c.body)
	}
	wg.Wait()
}

func (b Bootstrap) host() string {
	if b.Host != "" {
		return b.Host
	}
	return model.CloudCodeDailyHost
}

// post sends one bootstrap POST with the agy identity headers — the same exact
// set streamGenerateContent uses (AUTH-2), nothing more.
func (b Bootstrap) post(ctx context.Context, url string, reqBody []byte) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(reqBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", b.Identity.UserAgent())
	if b.AuthToken != "" {
		req.Header.Set("Authorization", "Bearer "+b.AuthToken)
	}
	client := agyHTTPClient(b.Client)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBootstrapBytes))
	if err != nil {
		return nil, fmt.Errorf("read bootstrap %s response: %w", url, err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("bootstrap %s returned %d: %s", url, resp.StatusCode, sanitizeRemoteText(string(data), 300))
	}
	return data, nil
}

// sanitizeRemoteText strips C0/C1 control characters (including ESC) and caps
// the output by rune count so remote error bodies cannot inject terminal escape
// sequences or split multi-byte UTF-8 sequences (SEC-3).
func sanitizeRemoteText(s string, maxRunes int) string {
	var b strings.Builder
	count := 0
	for _, r := range s {
		if r == '\n' || r == '\t' {
			r = ' '
		} else if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			continue
		}
		if maxRunes > 0 && count >= maxRunes {
			b.WriteString("…")
			break
		}
		b.WriteRune(r)
		count++
	}
	return strings.TrimSpace(b.String())
}
