package gemapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

const defaultHTTPTimeout = 2 * time.Minute

func noRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// defaultHTTPClient is used whenever a caller passes a nil Doer, enforcing a
// bounded timeout and blocking HTTP redirects so x-goog-api-key cannot leak
// cross-origin or across HTTPS->HTTP downgrades.
var defaultHTTPClient = &http.Client{
	Timeout:       defaultHTTPTimeout,
	CheckRedirect: noRedirect,
}

func gemapiHTTPClient(client Doer) Doer {
	if client == nil {
		return defaultHTTPClient
	}
	if hc, ok := client.(*http.Client); ok {
		if hc.CheckRedirect != nil {
			return hc
		}
		cp := *hc
		cp.CheckRedirect = noRedirect
		return &cp
	}
	return client
}

// validatePathSegment rejects empty, dot-segment, separator, query/fragment,
// whitespace, and control-character inputs, then escapes the single segment.
func validatePathSegment(kind, seg string) (string, error) {
	if seg == "" || seg == "." || seg == ".." {
		return "", fmt.Errorf("invalid %s %q", kind, seg)
	}
	for _, r := range seg {
		if r == '/' || r == '\\' || r == '?' || r == '#' || r <= 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) || unicode.IsSpace(r) {
			return "", fmt.Errorf("invalid %s: contains disallowed character", kind)
		}
	}
	return url.PathEscape(seg), nil
}

// Native Go Gemini API helpers for GAPI-1/2/4/5 (generate, analyze, image,
// files, managed agents). Every endpoint uses InteractionsBase (defaulting to
// https://generativelanguage.googleapis.com/v1beta) so tests exercise the exact
// request/response handling against an httptest.Server without a live billing key.

// DefaultGenerateModel is used when the caller does not specify a model.
const DefaultGenerateModel = "gemini-4-hydrogen"

// RetryBase controls the initial backoff delay for transient 429/500/503/504
// retries on Gemini API helper calls; tests may shorten it.
var RetryBase = 500 * time.Millisecond

const maxClientRetries = 3

// DefaultImageModel is used for native image generation when unspecified.
const DefaultImageModel = "gemini-2.5-flash-image"

// FileInfo is one record returned by the Gemini Files API.
type FileInfo struct {
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
	MimeType    string `json:"mimeType"`
	SizeBytes   string `json:"sizeBytes"`
	State       string `json:"state"`
}

func requireAPIKey(apiKey, tool string) error {
	if strings.TrimSpace(apiKey) == "" {
		return fmt.Errorf("%s needs an api-key account with billing (AUTH-16): run gty auth login and select an api-key account, or set GEMINI_API_KEY; see gty usage --explain", tool)
	}
	return nil
}

// Generate runs a single Gemini generateContent text call (GAPI-1).
func Generate(ctx context.Context, client Doer, apiKey, modelID, prompt string) (string, error) {
	if err := requireAPIKey(apiKey, "generate"); err != nil {
		return "", err
	}
	if strings.TrimSpace(prompt) == "" {
		return "", fmt.Errorf("generate needs a non-empty prompt")
	}
	if modelID == "" {
		modelID = DefaultGenerateModel
	}
	payload := map[string]any{
		"contents": []map[string]any{{
			"role":  "user",
			"parts": []map[string]any{{"text": prompt}},
		}},
	}
	return generateContentText(ctx, client, apiKey, modelID, payload)
}

// Analyze sends inline file bytes with a prompt to Gemini generateContent (GAPI-1).
func Analyze(ctx context.Context, client Doer, apiKey, modelID, prompt, filename string, data []byte) (string, error) {
	if err := requireAPIKey(apiKey, "analyze"); err != nil {
		return "", err
	}
	if len(data) == 0 {
		return "", fmt.Errorf("analyze: file %q is empty", filename)
	}
	if modelID == "" {
		modelID = DefaultGenerateModel
	}
	if strings.TrimSpace(prompt) == "" {
		prompt = "Analyze this file and summarize its key contents."
	}
	mimeType := detectMIME(filename, data)
	payload := map[string]any{
		"contents": []map[string]any{{
			"role": "user",
			"parts": []map[string]any{
				{"text": prompt},
				{"inlineData": map[string]any{
					"mimeType": mimeType,
					"data":     base64.StdEncoding.EncodeToString(data),
				}},
			},
		}},
	}
	return generateContentText(ctx, client, apiKey, modelID, payload)
}

// GenerateImage requests an image from Gemini generateContent and returns the
// decoded image bytes, MIME type, and any caption text (GAPI-1/5).
func GenerateImage(ctx context.Context, client Doer, apiKey, modelID, prompt string) ([]byte, string, string, error) {
	if err := requireAPIKey(apiKey, "image"); err != nil {
		return nil, "", "", err
	}
	if strings.TrimSpace(prompt) == "" {
		return nil, "", "", fmt.Errorf("image needs a non-empty prompt")
	}
	if modelID == "" {
		modelID = DefaultImageModel
	}
	payload := map[string]any{
		"contents": []map[string]any{{
			"role":  "user",
			"parts": []map[string]any{{"text": prompt}},
		}},
		"generationConfig": map[string]any{
			"responseModalities": []string{"IMAGE", "TEXT"},
		},
	}
	escModel, err := validatePathSegment("model id", modelID)
	if err != nil {
		return nil, "", "", err
	}
	body, err := postJSON(ctx, client, InteractionsBase+"/models/"+escModel+":generateContent", apiKey, payload)
	if err != nil {
		return nil, "", "", err
	}
	var resp struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text       string `json:"text"`
					InlineData *struct {
						MimeType string `json:"mimeType"`
						Data     string `json:"data"`
					} `json:"inlineData"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, "", "", fmt.Errorf("decode image response: %w", err)
	}
	var caption strings.Builder
	for _, c := range resp.Candidates {
		for _, p := range c.Content.Parts {
			if p.Text != "" {
				caption.WriteString(p.Text)
			}
			if p.InlineData != nil && p.InlineData.Data != "" {
				raw, derr := base64.StdEncoding.DecodeString(p.InlineData.Data)
				if derr != nil {
					return nil, "", "", fmt.Errorf("decode generated image data: %w", derr)
				}
				mt := p.InlineData.MimeType
				if mt == "" {
					mt = "image/png"
				}
				return raw, mt, scrub(caption.String(), true), nil
			}
		}
	}
	return nil, "", scrub(caption.String(), true), fmt.Errorf("no image returned by model %q", modelID)
}

// ListFiles lists uploaded files from the Gemini Files API (GAPI-1).
func ListFiles(ctx context.Context, client Doer, apiKey string) ([]FileInfo, error) {
	if err := requireAPIKey(apiKey, "files"); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, InteractionsBase+"/files", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("x-goog-api-key", apiKey)
	data, err := doRequest(client, req)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Files []FileInfo `json:"files"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("decode files list: %w", err)
	}
	for i := range resp.Files {
		resp.Files[i].Name = scrub(resp.Files[i].Name, false)
		resp.Files[i].DisplayName = scrub(resp.Files[i].DisplayName, false)
		resp.Files[i].MimeType = scrub(resp.Files[i].MimeType, false)
		resp.Files[i].SizeBytes = scrub(resp.Files[i].SizeBytes, false)
		resp.Files[i].State = scrub(resp.Files[i].State, false)
	}
	return resp.Files, nil
}

// DeleteFile deletes an uploaded file from the Gemini Files API (GAPI-1).
func DeleteFile(ctx context.Context, client Doer, apiKey, name string) error {
	if err := requireAPIKey(apiKey, "files"); err != nil {
		return err
	}
	name = strings.TrimPrefix(strings.TrimSpace(name), "/")
	if name == "" {
		return fmt.Errorf("files delete needs a file name (e.g. files/abc123)")
	}
	id := strings.TrimPrefix(name, "files/")
	escID, err := validatePathSegment("file name", id)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, InteractionsBase+"/files/"+escID, nil)
	if err != nil {
		return err
	}
	req.Header.Set("x-goog-api-key", apiKey)
	_, err = doRequest(client, req)
	return err
}

// AgentCall sends a managed-agent resource request (GAPI-4) and returns the
// scrubbed response body.
func AgentCall(ctx context.Context, client Doer, apiKey, method string, resource AgentResource, id, body string) (string, error) {
	req, err := AgentRequest(apiKey, method, resource, id, body)
	if err != nil {
		return "", err
	}
	req = req.WithContext(ctx)
	req.Header.Set("Api-Revision", InteractionsRevision)
	data, err := doRequest(client, req)
	if err != nil {
		return "", err
	}
	return scrub(string(data), true), nil
}

// CancelInteraction cancels an in-flight background interaction (GAPI-3/4).
func CancelInteraction(ctx context.Context, client Doer, apiKey, interactionID string) (string, error) {
	if err := requireAPIKey(apiKey, "agent cancel"); err != nil {
		return "", err
	}
	id := strings.TrimSpace(interactionID)
	if id == "" {
		return "", fmt.Errorf("agent cancel needs an interaction id")
	}
	escID, err := validatePathSegment("interaction id", id)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, InteractionsBase+"/interactions/"+escID+":cancel", strings.NewReader("{}"))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", apiKey)
	req.Header.Set("Api-Revision", InteractionsRevision)
	data, err := doRequest(client, req)
	if err != nil {
		return "", err
	}
	return scrub(string(data), true), nil
}

func generateContentText(ctx context.Context, client Doer, apiKey, modelID string, payload any) (string, error) {
	escModel, err := validatePathSegment("model id", modelID)
	if err != nil {
		return "", err
	}
	body, err := postJSON(ctx, client, InteractionsBase+"/models/"+escModel+":generateContent", apiKey, payload)
	if err != nil {
		return "", err
	}
	var resp struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return "", fmt.Errorf("decode generateContent response: %w", err)
	}
	var b strings.Builder
	for _, c := range resp.Candidates {
		for _, p := range c.Content.Parts {
			b.WriteString(p.Text)
		}
	}
	return scrub(b.String(), true), nil
}

func postJSON(ctx context.Context, client Doer, url, apiKey string, payload any) ([]byte, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-goog-api-key", apiKey)
	return doRequest(client, req)
}

func retryableHTTPStatus(code int) bool {
	return code == http.StatusTooManyRequests || code == http.StatusInternalServerError ||
		code == http.StatusServiceUnavailable || code == http.StatusGatewayTimeout
}

func doRequest(client Doer, req *http.Request) ([]byte, error) {
	client = gemapiHTTPClient(client)
	var bodyBytes []byte
	if req.Body != nil {
		var err error
		bodyBytes, err = io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		_ = req.Body.Close()
	}
	ctx := req.Context()
	delay := RetryBase
	for attempt := 0; ; attempt++ {
		cloned := req.Clone(ctx)
		if bodyBytes != nil {
			cloned.Body = io.NopCloser(bytes.NewReader(bodyBytes))
			cloned.ContentLength = int64(len(bodyBytes))
		}
		resp, err := client.Do(cloned)
		if err != nil {
			return nil, err
		}
		data, rerr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		resp.Body.Close()
		if rerr != nil {
			return nil, fmt.Errorf("read gemini API response: %w", rerr)
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return data, nil
		}
		if !retryableHTTPStatus(resp.StatusCode) || attempt >= maxClientRetries {
			return nil, fmt.Errorf("gemini API returned %d: %s", resp.StatusCode, sanitize(string(data)))
		}
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
			delay *= 2
		}
	}
}

func detectMIME(filename string, data []byte) string {
	if ext := filepath.Ext(filename); ext != "" {
		if mt := mime.TypeByExtension(ext); mt != "" {
			if i := strings.IndexByte(mt, ';'); i >= 0 {
				mt = strings.TrimSpace(mt[:i])
			}
			return mt
		}
	}
	mt := http.DetectContentType(data)
	if i := strings.IndexByte(mt, ';'); i >= 0 {
		mt = strings.TrimSpace(mt[:i])
	}
	return mt
}
