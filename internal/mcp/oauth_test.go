package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/keyring"
)

func TestOAuthLoginPKCEDynamicRegistrationAndRefresh(t *testing.T) {
	var (
		mu              sync.Mutex
		registeredID    = "dcr-client-42"
		registeredSec   = "dcr-secret-xyz"
		seenChallenge   string
		seenRedirectURI string
		refreshCalls    int
	)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/oauth-protected-resource":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"authorization_servers": []string{srv.URL},
				"scopes_supported":      []string{"mcp:read", "mcp:tools"},
			})
		case "/.well-known/oauth-authorization-server":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                           srv.URL,
				"authorization_endpoint":           srv.URL + "/authorize",
				"token_endpoint":                   srv.URL + "/token",
				"registration_endpoint":            srv.URL + "/register",
				"code_challenge_methods_supported": []string{"S256"},
			})
		case "/register":
			var req map[string]any
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if req["token_endpoint_auth_method"] != "none" {
				http.Error(w, "expected public PKCE client", http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"client_id":     registeredID,
				"client_secret": registeredSec,
			})
		case "/token":
			if err := r.ParseForm(); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			switch r.FormValue("grant_type") {
			case "authorization_code":
				if r.FormValue("client_id") != registeredID || r.FormValue("client_secret") != registeredSec {
					http.Error(w, `{"error":"invalid_client"}`, http.StatusUnauthorized)
					return
				}
				if r.FormValue("redirect_uri") != seenRedirectURI {
					http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
					return
				}
				verifier := r.FormValue("code_verifier")
				sum := sha256.Sum256([]byte(verifier))
				wantChallenge := base64.RawURLEncoding.EncodeToString(sum[:])
				if wantChallenge != seenChallenge {
					http.Error(w, `{"error":"invalid_grant","error_description":"pkce mismatch"}`, http.StatusBadRequest)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token":  "access-tok-initial",
					"refresh_token": "refresh-tok-1",
					"token_type":    "Bearer",
					"expires_in":    3600,
					"scope":         "mcp:read mcp:tools",
				})
			case "refresh_token":
				refreshCalls++
				if r.FormValue("refresh_token") != "refresh-tok-1" || r.FormValue("client_secret") != registeredSec {
					http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token": "access-tok-refreshed",
					"token_type":   "Bearer",
					"expires_in":   3600,
				})
			default:
				http.Error(w, `{"error":"unsupported_grant_type"}`, http.StatusBadRequest)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	kr := keyring.NewMemory()
	sc := ServerConfig{
		Name:      "remote",
		Transport: HTTP,
		URL:       srv.URL + "/mcp",
		OAuth:     &OAuthConfig{DynamicRegistration: true},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	tok, err := OAuthLogin(ctx, sc, OAuthLoginOptions{
		HTTPClient: srv.Client(),
		Keyring:    kr,
		OpenBrowser: func(authURL string) error {
			u, err := url.Parse(authURL)
			if err != nil {
				return err
			}
			q := u.Query()
			if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
				t.Errorf("authorize URL missing S256 PKCE: %s", authURL)
			}
			if q.Get("resource") != sc.URL {
				t.Errorf("authorize URL resource = %q, want %q", q.Get("resource"), sc.URL)
			}
			mu.Lock()
			seenChallenge = q.Get("code_challenge")
			seenRedirectURI = q.Get("redirect_uri")
			mu.Unlock()

			// Drive callback asynchronously: first try forged state (must be rejected with 400),
			// then send the legitimate callback with matching state.
			go func() {
				badResp, err := http.Get(q.Get("redirect_uri") + "?code=evil&state=forged")
				if err == nil {
					if badResp.StatusCode != http.StatusBadRequest {
						t.Errorf("forged state HTTP status = %d, want 400", badResp.StatusCode)
					}
					badResp.Body.Close()
				}
				goodResp, err := http.Get(q.Get("redirect_uri") + "?code=good-code&state=" + url.QueryEscape(q.Get("state")))
				if err == nil {
					goodResp.Body.Close()
				}
			}()
			return nil
		},
	})
	if err != nil {
		t.Fatalf("OAuthLogin failed: %v", err)
	}
	if tok.AccessToken != "access-tok-initial" || tok.RefreshToken != "refresh-tok-1" {
		t.Fatalf("unexpected token: %+v", tok)
	}

	// Token must be persisted in OS keyring (and never in ServerConfig).
	loaded, err := LoadOAuthToken(ctx, kr, sc)
	if err != nil || loaded.AccessToken != "access-tok-initial" {
		t.Fatalf("LoadOAuthToken = %+v err=%v", loaded, err)
	}

	// Simulate expiry and verify LoadValidOAuthToken refreshes and re-stores.
	loaded.ExpiresAt = time.Now().Add(-time.Minute)
	if err := SaveOAuthToken(ctx, kr, sc, loaded); err != nil {
		t.Fatal(err)
	}
	refreshed, err := LoadValidOAuthToken(ctx, kr, srv.Client(), sc)
	if err != nil {
		t.Fatalf("LoadValidOAuthToken refresh failed: %v", err)
	}
	if refreshed.AccessToken != "access-tok-refreshed" || refreshed.RefreshToken != "refresh-tok-1" {
		t.Fatalf("unexpected refreshed token: %+v", refreshed)
	}
	if refreshCalls != 1 {
		t.Errorf("refreshCalls = %d, want 1", refreshCalls)
	}

	// Logout removes both token and DCR client secret from keyring.
	existed, err := DeleteOAuthToken(ctx, kr, sc)
	if err != nil || !existed {
		t.Fatalf("DeleteOAuthToken existed=%v err=%v", existed, err)
	}
	if _, err := LoadOAuthToken(ctx, kr, sc); err == nil {
		t.Fatal("expected LoadOAuthToken to fail after DeleteOAuthToken")
	}
	if _, err := kr.Get(ctx, keyring.Service, oauthClientSecretKeyringAccount(sc)); !errors.Is(err, keyring.ErrNotFound) {
		t.Fatalf("expected DCR client secret deleted, got err=%v", err)
	}
}

func TestOAuthFailuresReturnMCPOAuthFailed(t *testing.T) {
	kr := keyring.NewMemory()

	// 1. Stdio server rejected.
	_, err := OAuthLogin(context.Background(), ServerConfig{Name: "s", Transport: Stdio, Command: "x"}, OAuthLoginOptions{
		Keyring:     kr,
		OpenBrowser: func(string) error { return nil },
	})
	var ge *errs.Error
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonMCPOAuthFailed {
		t.Fatalf("stdio OAuth err = %v, want MCP_OAUTH_FAILED", err)
	}

	// 2. Callback error=access_denied returns MCP_OAUTH_FAILED.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()
	sc := ServerConfig{
		Name:      "denied",
		Transport: HTTP,
		URL:       srv.URL + "/mcp",
		OAuth: &OAuthConfig{
			AuthorizationURL: srv.URL + "/auth",
			TokenURL:         srv.URL + "/token",
			ClientID:         "cid",
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = OAuthLogin(ctx, sc, OAuthLoginOptions{
		HTTPClient: srv.Client(),
		Keyring:    kr,
		OpenBrowser: func(authURL string) error {
			u, _ := url.Parse(authURL)
			q := u.Query()
			go func() {
				resp, e := http.Get(q.Get("redirect_uri") + "?error=access_denied&state=" + url.QueryEscape(q.Get("state")))
				if e == nil {
					resp.Body.Close()
				}
			}()
			return nil
		},
	})
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonMCPOAuthFailed || !strings.Contains(err.Error(), "access_denied") {
		t.Fatalf("access_denied err = %v, want MCP_OAUTH_FAILED", err)
	}

	// 3. Non-HTTPS non-loopback endpoint rejected across discovery, registration, and refresh.
	_, err = DiscoverOAuthMetadata(ctx, srv.Client(), "bad", "http://remote.example.com/mcp", &OAuthConfig{
		AuthorizationURL: "http://remote.example.com/auth",
		TokenURL:         "http://remote.example.com/token",
	})
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonMCPOAuthFailed {
		t.Fatalf("cleartext remote OAuth err = %v, want MCP_OAUTH_FAILED", err)
	}

	// Cleartext serverURL discovery without explicit endpoints must fail before any HTTP call.
	_, err = DiscoverOAuthMetadata(ctx, srv.Client(), "bad-srv", "http://remote.example.com/mcp", nil)
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonMCPOAuthFailed {
		t.Fatalf("cleartext serverURL discovery err = %v, want MCP_OAUTH_FAILED", err)
	}

	// Cleartext issuer discovery must fail before any HTTP call.
	_, err = DiscoverOAuthMetadata(ctx, srv.Client(), "bad-iss", "https://remote.example.com/mcp", &OAuthConfig{
		Issuer: "http://auth.remote.example.com",
	})
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonMCPOAuthFailed {
		t.Fatalf("cleartext issuer discovery err = %v, want MCP_OAUTH_FAILED", err)
	}

	// Cleartext dynamic registration URL must fail closed.
	_, err = RegisterOAuthClient(ctx, srv.Client(), "bad-dcr", "http://remote.example.com/register", "http://127.0.0.1:9999/cb")
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonMCPOAuthFailed {
		t.Fatalf("cleartext RegisterOAuthClient err = %v, want MCP_OAUTH_FAILED", err)
	}

	// Cleartext TokenURL during refresh must fail closed without transmitting refresh_token.
	_, err = RefreshOAuthToken(ctx, kr, srv.Client(), ServerConfig{
		Name:      "bad-refresh",
		Transport: HTTP,
		URL:       "https://remote.example.com/mcp",
	}, OAuthToken{
		AccessToken:  "old",
		RefreshToken: "secret-refresh-token",
		TokenURL:     "http://remote.example.com/token",
		ClientID:     "cid",
	})
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonMCPOAuthFailed {
		t.Fatalf("cleartext RefreshOAuthToken err = %v, want MCP_OAUTH_FAILED", err)
	}
	if strings.Contains(err.Error(), "secret-refresh-token") {
		t.Fatalf("refresh error leaked refresh token: %q", err.Error())
	}
}
