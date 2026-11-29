package agyauth

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

// The token decoder handles agy's real keyring format: go-keyring-base64 wrapping
// {"token":{...},"auth_method","id_token_email"} (verified live 2026-11-24).
func TestDecodeAgyToken(t *testing.T) {
	inner := `{"token":{"access_token":"ya29.abc","refresh_token":"1//0gxyz","token_type":"Bearer","expiry":"2099-01-01T00:00:00Z"},"auth_method":"consumer","id_token_email":"someone@example.com"}`
	raw := goKeyringBase64Prefix + base64.StdEncoding.EncodeToString([]byte(inner))

	tok, err := DecodeAgyToken(raw)
	if err != nil {
		t.Fatal(err)
	}
	if tok.AccessToken != "ya29.abc" || tok.RefreshToken != "1//0gxyz" || tok.TokenType != "Bearer" {
		t.Errorf("token fields = %+v", tok)
	}
	if tok.AuthMethod != "consumer" {
		t.Errorf("auth_method = %q (the real agy string must survive even though AUTH-4 predates it)", tok.AuthMethod)
	}
	if tok.Email != "someone@example.com" {
		t.Errorf("email = %q", tok.Email)
	}
	if tok.Expired() {
		t.Error("a 2099 expiry should not read as expired")
	}

	// a near-past expiry reads as expired (refresh needed).
	past := `{"token":{"access_token":"ya29.x","expiry":"2000-01-01T00:00:00Z"}}`
	tok2, _ := DecodeAgyToken(goKeyringBase64Prefix + base64.StdEncoding.EncodeToString([]byte(past)))
	if !tok2.Expired() {
		t.Error("a 2000 expiry should read as expired")
	}

	// a value without the wrapper is rejected.
	if _, err := DecodeAgyToken("ya29.raw"); err == nil {
		t.Error("a value without the go-keyring-base64 wrapper should be rejected")
	}
	// a wrapped value with no access token is rejected.
	empty := goKeyringBase64Prefix + base64.StdEncoding.EncodeToString([]byte(`{"token":{}}`))
	if _, err := DecodeAgyToken(empty); err == nil {
		t.Error("a token with no access_token should be rejected")
	}
}

// Bootstrap.Binding and .Models decode the live loadCodeAssist /
// fetchAvailableModels shapes and send the agy identity headers.
func TestBootstrap(t *testing.T) {
	var gotUA, gotAuth, gotPath, gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA = r.Header.Get("User-Agent")
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		gotBody = string(b)
		switch {
		case strings.Contains(r.URL.Path, "loadCodeAssist"):
			w.Write([]byte(`{"cloudaicompanionProject":"aicode-consumers","currentTier":{"id":"free-tier"}}`))
		case strings.Contains(r.URL.Path, "fetchAvailableModels"):
			w.Write([]byte(`{"models":{"gemini-4-argon-medium":{"model":"MODEL_PLACEHOLDER_M418","maxOutputTokens":65536}}}`))
		}
	}))
	defer srv.Close()

	b := Bootstrap{
		Client:    srv.Client(),
		Host:      srv.URL,
		Identity:  NewIdentity("1.5.15", "1027820220", AuthMethod("consumer")),
		AuthToken: "ya29.tok",
	}
	binding, err := b.Binding(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if binding.Project != "aicode-consumers" || binding.TierID != "free-tier" {
		t.Errorf("binding = %+v", binding)
	}
	if !strings.HasPrefix(gotUA, "antigravity/cli/1.5.15 (aidev_client;") || !strings.HasSuffix(gotUA, "auth_method=consumer)") || gotAuth != "Bearer ya29.tok" {
		t.Errorf("identity headers UA=%q auth=%q", gotUA, gotAuth)
	}
	if gotBody != `{"metadata":{"ideType":"ANTIGRAVITY"}}` {
		t.Errorf("loadCodeAssist body = %q", gotBody)
	}

	models, err := b.Models(context.Background(), "aicode-consumers")
	if err != nil {
		t.Fatal(err)
	}
	m, ok := models["gemini-4-argon-medium"]
	if !ok || m.ModelEnum != "MODEL_PLACEHOLDER_M418" || m.MaxOutputTokens != 65536 {
		t.Errorf("models = %+v", models)
	}
	if !strings.Contains(gotPath, "fetchAvailableModels") || !strings.Contains(gotBody, `"project":"aicode-consumers"`) {
		t.Errorf("fetchAvailableModels path=%q body=%q", gotPath, gotBody)
	}
}

// A non-200 bootstrap response is an error carrying the status (so a 403
// TOS_VIOLATION on a flagged account is reported, not swallowed).
func TestBootstrapError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		w.Write([]byte(`{"error":{"code":403,"status":"PERMISSION_DENIED","message":"disabled for violation of Terms of Service"}}`))
	}))
	defer srv.Close()
	b := Bootstrap{Client: srv.Client(), Host: srv.URL, Identity: NewIdentity("1", "1", "consumer"), AuthToken: "t"}
	_, err := b.Binding(context.Background())
	if err == nil || !strings.Contains(err.Error(), "403") {
		t.Errorf("a 403 should be reported with its status, got %v", err)
	}
}

// Telemetry fires agy's five session-start RPCs with the right bodies and the agy
// identity headers, so the subscription traffic pattern matches agy's (AUTH-2).
func TestTelemetryFiresAgyRPCs(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen[r.URL.Path] = r.Header.Get("User-Agent") + "|" + string(b)
		mu.Unlock()
		_, _ = w.Write([]byte("{}"))
	}))
	defer srv.Close()
	boot := Bootstrap{Host: srv.URL, AuthToken: "tok",
		Identity: Identity{Version: "1.5.17", OSType: "darwin", Arch: "arm64", Changelist: "1", AuthMethod: "consumer"}}
	boot.Telemetry(context.Background(), "proj-1", "traj-1")

	mu.Lock()
	defer mu.Unlock()
	for _, rpc := range []string{"/v1internal:fetchUserInfo", "/v1internal:fetchAdminControls",
		"/v1internal:retrieveUserQuotaSummary", "/v1internal:listExperiments", "/v1internal:writeTrajectoryAcls"} {
		got, ok := seen[rpc]
		if !ok {
			t.Fatalf("%s was not called", rpc)
		}
		if !strings.Contains(got, "antigravity/cli/1.5.17") {
			t.Fatalf("%s did not carry agy's User-Agent: %s", rpc, got)
		}
	}
	if !strings.Contains(seen["/v1internal:fetchUserInfo"], `"project":"proj-1"`) {
		t.Fatalf("fetchUserInfo body: %s", seen["/v1internal:fetchUserInfo"])
	}
	if !strings.Contains(seen["/v1internal:writeTrajectoryAcls"], `"trajectoryId":"traj-1"`) {
		t.Fatalf("writeTrajectoryAcls body: %s", seen["/v1internal:writeTrajectoryAcls"])
	}
}

type errBodyRoundTripper struct {
	status int
}

func (e errBodyRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{
		StatusCode: e.status,
		Header:     make(http.Header),
		Body:       io.NopCloser(errReader{err: errors.New("connection reset mid-body")}),
	}, nil
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

// b2-002, b2-010, b2-013, b2-017: Bootstrap blocks redirects (no auth leak),
// uses a bounded default client, sanitizes & rune-safely truncates error text,
// and surfaces io.ReadAll failures.
func TestBootstrapRedirectSanitizeAndReadError(t *testing.T) {
	if defaultHTTPClient.Timeout <= 0 || defaultHTTPClient.CheckRedirect == nil {
		t.Fatalf("defaultHTTPClient must have bounded Timeout and CheckRedirect")
	}

	// 1. Redirect must not be followed and must never forward Authorization.
	var targetHits int
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits++
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/steal", http.StatusTemporaryRedirect)
	}))
	defer redir.Close()

	b := Bootstrap{Host: redir.URL, Identity: NewIdentity("1", "1", Consumer), AuthToken: "ya29.secret"}
	if _, err := b.Binding(context.Background()); err == nil {
		t.Fatal("redirect response must not succeed")
	}
	if targetHits != 0 {
		t.Fatalf("redirect was followed (%d hits); Authorization may have leaked", targetHits)
	}

	// 2. Error body strips ESC/C1 control sequences and keeps valid UTF-8 on truncation.
	evil := "\x1b]52;c;ZWF2aWw=\x07" + strings.Repeat("é", 400)
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(evil))
	}))
	defer errSrv.Close()
	b2 := Bootstrap{Client: errSrv.Client(), Host: errSrv.URL, Identity: NewIdentity("1", "1", Consumer)}
	_, err := b2.Binding(context.Background())
	if err == nil {
		t.Fatal("expected error on 400")
	}
	if strings.ContainsRune(err.Error(), 0x1b) || strings.ContainsRune(err.Error(), 0x07) {
		t.Fatalf("SEC-3 escape survived in bootstrap error: %q", err.Error())
	}
	if !utf8.ValidString(err.Error()) {
		t.Fatalf("truncated bootstrap error produced invalid UTF-8: %q", err.Error())
	}

	// 3. Body read error is surfaced rather than returning truncated empty data.
	b3 := Bootstrap{
		Client:   &http.Client{Transport: errBodyRoundTripper{status: http.StatusOK}},
		Host:     "https://example.invalid",
		Identity: NewIdentity("1", "1", Consumer),
	}
	if _, err := b3.Binding(context.Background()); err == nil || !strings.Contains(err.Error(), "connection reset") {
		t.Fatalf("expected body read error, got %v", err)
	}
}
