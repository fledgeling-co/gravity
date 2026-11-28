package mcp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/keyring"
	"github.com/fledgeling-co/gravity/internal/redact"
)

// OAuth 2.1 PKCE + Dynamic Client Registration for remote HTTP/SSE MCP servers
// (MCP-2). Tokens and any dynamically registered client secret are stored
// exclusively in the OS keyring (`internal/keyring`), never in `mcp.json`
// (SEC-1). All auth failures return structured `MCP_OAUTH_FAILED` errors.

const (
	defaultOAuthCallbackPath = "/oauth/callback"
	oauthClientName          = "Gravity CLI"
	oauthExpirySkew          = 30 * time.Second
)

// OAuthToken is the credential set stored exclusively in the OS keyring.
type OAuthToken struct {
	AccessToken  string    `json:"access_token"`
	RefreshToken string    `json:"refresh_token,omitempty"`
	TokenType    string    `json:"token_type,omitempty"`
	Scope        string    `json:"scope,omitempty"`
	ExpiresAt    time.Time `json:"expires_at,omitempty"`
	ClientID     string    `json:"client_id,omitempty"`
	TokenURL     string    `json:"token_url,omitempty"`
}

// Expired reports whether the token is expired (with a 30s safety skew) at now.
// A zero ExpiresAt is treated as non-expiring.
func (t OAuthToken) Expired(now time.Time) bool {
	if t.ExpiresAt.IsZero() {
		return false
	}
	return !now.Add(oauthExpirySkew).Before(t.ExpiresAt)
}

// OAuthMetadata holds RFC 8414 / RFC 9728 authorization server discovery fields.
type OAuthMetadata struct {
	Issuer                string   `json:"issuer,omitempty"`
	AuthorizationEndpoint string   `json:"authorization_endpoint"`
	TokenEndpoint         string   `json:"token_endpoint"`
	RegistrationEndpoint  string   `json:"registration_endpoint,omitempty"`
	ScopesSupported       []string `json:"scopes_supported,omitempty"`
	CodeChallengeMethods  []string `json:"code_challenge_methods_supported,omitempty"`
}

// DynamicClientRegistration is the RFC 7591 client registration response.
type DynamicClientRegistration struct {
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret,omitempty"`
}

// OAuthLoginOptions configures an OAuth 2.1 PKCE login flow.
type OAuthLoginOptions struct {
	HTTPClient   *http.Client
	OpenBrowser  func(authURL string) error
	Keyring      keyring.Keyring
	CallbackPath string
	Now          func() time.Time
}

// OAuthTokenKeyringAccount returns the OS keyring account name for s's token.
func OAuthTokenKeyringAccount(s ServerConfig) string {
	if s.OAuth != nil && strings.TrimSpace(s.OAuth.KeyringAccount) != "" {
		return strings.TrimSpace(s.OAuth.KeyringAccount)
	}
	return "mcp-oauth:" + s.Name
}

func oauthClientSecretKeyringAccount(s ServerConfig) string {
	return "mcp-oauth-client:" + s.Name
}

func oauthFailed(server, stage, msg string, cause error) error {
	meta := map[string]string{"stage": stage}
	if server != "" {
		meta["server"] = server
	}
	e := errs.New(errs.ReasonMCPOAuthFailed, redact.Redact(msg), meta)
	if cause != nil {
		return e.Wrap(errors.New(redact.Redact(cause.Error())))
	}
	return e
}

// SaveOAuthToken writes tok as compact single-line JSON into the OS keyring.
func SaveOAuthToken(ctx context.Context, kr keyring.Keyring, s ServerConfig, tok OAuthToken) error {
	if kr == nil {
		return oauthFailed(s.Name, "keyring", "OS keyring is unavailable; refusing to persist OAuth token outside keyring", nil)
	}
	if tok.AccessToken == "" {
		return oauthFailed(s.Name, "keyring", "OAuth token response had an empty access_token", nil)
	}
	raw, err := json.Marshal(tok)
	if err != nil {
		return oauthFailed(s.Name, "keyring", "could not encode OAuth token", err)
	}
	if err := kr.Set(ctx, keyring.Service, OAuthTokenKeyringAccount(s), string(raw)); err != nil {
		return oauthFailed(s.Name, "keyring", "could not save OAuth token to OS keyring", err)
	}
	return nil
}

// LoadOAuthToken reads s's OAuth token from the OS keyring.
func LoadOAuthToken(ctx context.Context, kr keyring.Keyring, s ServerConfig) (OAuthToken, error) {
	if kr == nil {
		var err error
		kr, err = keyring.OS()
		if err != nil {
			return OAuthToken{}, oauthFailed(s.Name, "keyring", "OS keyring is unavailable", err)
		}
	}
	raw, err := kr.Get(ctx, keyring.Service, OAuthTokenKeyringAccount(s))
	if err != nil {
		return OAuthToken{}, oauthFailed(s.Name, "keyring", fmt.Sprintf("no stored OAuth token for MCP server %q", s.Name), err)
	}
	var tok OAuthToken
	if err := json.Unmarshal([]byte(raw), &tok); err != nil {
		return OAuthToken{}, oauthFailed(s.Name, "keyring", fmt.Sprintf("stored OAuth token for %q is malformed", s.Name), err)
	}
	if tok.AccessToken == "" {
		return OAuthToken{}, oauthFailed(s.Name, "keyring", fmt.Sprintf("stored OAuth token for %q is empty", s.Name), nil)
	}
	return tok, nil
}

// DeleteOAuthToken removes s's OAuth token and any dynamically registered
// client secret from the OS keyring (`gty mcp logout`). Returns existed=true if
// a token entry was removed.
func DeleteOAuthToken(ctx context.Context, kr keyring.Keyring, s ServerConfig) (existed bool, err error) {
	if kr == nil {
		kr, err = keyring.OS()
		if err != nil {
			return false, oauthFailed(s.Name, "keyring", "OS keyring is unavailable", err)
		}
	}
	if derr := kr.Delete(ctx, keyring.Service, OAuthTokenKeyringAccount(s)); derr == nil {
		existed = true
	} else if !errors.Is(derr, keyring.ErrNotFound) {
		return false, oauthFailed(s.Name, "keyring", fmt.Sprintf("could not remove OAuth token for %q", s.Name), derr)
	}
	if derr := kr.Delete(ctx, keyring.Service, oauthClientSecretKeyringAccount(s)); derr != nil && !errors.Is(derr, keyring.ErrNotFound) {
		return existed, oauthFailed(s.Name, "keyring", fmt.Sprintf("could not remove OAuth client secret for %q", s.Name), derr)
	}
	return existed, nil
}

// HasValidOAuthToken reports whether a non-expired (or refreshable) OAuth token
// exists in kr for server s.
func HasValidOAuthToken(ctx context.Context, kr keyring.Keyring, s ServerConfig) bool {
	if kr == nil {
		return false
	}
	tok, err := LoadOAuthToken(ctx, kr, s)
	if err != nil {
		return false
	}
	return !tok.Expired(time.Now()) || tok.RefreshToken != ""
}

// LoadValidOAuthToken loads s's token from the keyring, refreshing it via the
// token endpoint if expired and a refresh token is present.
func LoadValidOAuthToken(ctx context.Context, kr keyring.Keyring, httpClient *http.Client, s ServerConfig) (OAuthToken, error) {
	if kr == nil {
		var err error
		kr, err = keyring.OS()
		if err != nil {
			return OAuthToken{}, oauthFailed(s.Name, "keyring", "OS keyring is unavailable", err)
		}
	}
	tok, err := LoadOAuthToken(ctx, kr, s)
	if err != nil {
		return OAuthToken{}, err
	}
	if !tok.Expired(time.Now()) {
		return tok, nil
	}
	if tok.RefreshToken == "" {
		return OAuthToken{}, oauthFailed(s.Name, "refresh", fmt.Sprintf("OAuth token for %q expired and has no refresh token", s.Name), nil)
	}
	return RefreshOAuthToken(ctx, kr, httpClient, s, tok)
}

// DiscoverOAuthMetadata resolves authorization, token, and registration
// endpoints from explicit OAuthConfig overrides or RFC 9728 / RFC 8414
// well-known discovery documents.
func DiscoverOAuthMetadata(ctx context.Context, httpClient *http.Client, serverName, serverURL string, cfg *OAuthConfig) (OAuthMetadata, error) {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	var meta OAuthMetadata
	if cfg != nil {
		meta.Issuer = cfg.Issuer
		meta.AuthorizationEndpoint = cfg.AuthorizationURL
		meta.TokenEndpoint = cfg.TokenURL
		meta.RegistrationEndpoint = cfg.RegistrationURL
	}
	if meta.AuthorizationEndpoint != "" && meta.TokenEndpoint != "" {
		if err := validateMetadataEndpoints(serverName, meta); err != nil {
			return OAuthMetadata{}, err
		}
		return meta, nil
	}

	issuerBase := strings.TrimRight(meta.Issuer, "/")
	if issuerBase != "" {
		if _, err := validateOAuthEndpointURL(serverName, "discovery", "issuer", issuerBase); err != nil {
			return OAuthMetadata{}, err
		}
	} else {
		u, err := validateOAuthEndpointURL(serverName, "discovery", "server_url", serverURL)
		if err != nil {
			return OAuthMetadata{}, err
		}
		origin := u.Scheme + "://" + u.Host
		// Try RFC 9728 Protected Resource Metadata first.
		prmURL := origin + "/.well-known/oauth-protected-resource"
		var prm struct {
			AuthorizationServers []string `json:"authorization_servers"`
			ScopesSupported      []string `json:"scopes_supported"`
		}
		if fetchJSON(ctx, httpClient, prmURL, &prm) == nil && len(prm.AuthorizationServers) > 0 {
			cand := strings.TrimRight(prm.AuthorizationServers[0], "/")
			if _, cerr := validateOAuthEndpointURL(serverName, "discovery", "authorization_server", cand); cerr != nil {
				return OAuthMetadata{}, cerr
			}
			issuerBase = cand
			if len(meta.ScopesSupported) == 0 {
				meta.ScopesSupported = prm.ScopesSupported
			}
		} else {
			issuerBase = origin
		}
	}

	// Try RFC 8414 Authorization Server Metadata, then OIDC well-known fallback.
	var discovered OAuthMetadata
	var lastErr error
	for _, candidate := range []string{
		issuerBase + "/.well-known/oauth-authorization-server",
		issuerBase + "/.well-known/openid-configuration",
	} {
		if err := fetchJSON(ctx, httpClient, candidate, &discovered); err == nil &&
			discovered.AuthorizationEndpoint != "" && discovered.TokenEndpoint != "" {
			lastErr = nil
			break
		} else if err != nil {
			lastErr = err
		}
	}
	if meta.AuthorizationEndpoint == "" {
		meta.AuthorizationEndpoint = discovered.AuthorizationEndpoint
	}
	if meta.TokenEndpoint == "" {
		meta.TokenEndpoint = discovered.TokenEndpoint
	}
	if meta.RegistrationEndpoint == "" {
		meta.RegistrationEndpoint = discovered.RegistrationEndpoint
	}
	if meta.Issuer == "" {
		meta.Issuer = discovered.Issuer
	}
	if len(meta.ScopesSupported) == 0 {
		meta.ScopesSupported = discovered.ScopesSupported
	}
	meta.CodeChallengeMethods = discovered.CodeChallengeMethods

	if meta.AuthorizationEndpoint == "" || meta.TokenEndpoint == "" {
		return OAuthMetadata{}, oauthFailed(serverName, "discovery",
			fmt.Sprintf("OAuth discovery for %q did not provide authorization and token endpoints", serverName), lastErr)
	}
	if err := validateMetadataEndpoints(serverName, meta); err != nil {
		return OAuthMetadata{}, err
	}
	if len(meta.CodeChallengeMethods) > 0 && !containsString(meta.CodeChallengeMethods, "S256") {
		return OAuthMetadata{}, oauthFailed(serverName, "discovery",
			fmt.Sprintf("OAuth server for %q does not advertise PKCE S256 support", serverName), nil)
	}
	return meta, nil
}

func validateOAuthEndpointURL(serverName, stage, field, raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && !isLoopbackHTTP(u)) {
		return nil, oauthFailed(serverName, stage,
			fmt.Sprintf("OAuth %s for %q must use https (or loopback http)", field, serverName), err)
	}
	return u, nil
}

func validateMetadataEndpoints(serverName string, meta OAuthMetadata) error {
	for _, ep := range []struct {
		name string
		raw  string
	}{
		{"authorization_endpoint", meta.AuthorizationEndpoint},
		{"token_endpoint", meta.TokenEndpoint},
		{"registration_endpoint", meta.RegistrationEndpoint},
	} {
		if ep.raw == "" {
			continue
		}
		if _, err := validateOAuthEndpointURL(serverName, "discovery", ep.name, ep.raw); err != nil {
			return err
		}
	}
	return nil
}

// RegisterOAuthClient performs RFC 7591 Dynamic Client Registration for a
// public PKCE loopback client (MCP-2).
func RegisterOAuthClient(ctx context.Context, httpClient *http.Client, serverName, registrationURL, redirectURI string) (DynamicClientRegistration, error) {
	if _, err := validateOAuthEndpointURL(serverName, "registration", "registration_endpoint", registrationURL); err != nil {
		return DynamicClientRegistration{}, err
	}
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	payload := map[string]any{
		"client_name":                oauthClientName,
		"redirect_uris":              []string{redirectURI},
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
		"token_endpoint_auth_method": "none",
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return DynamicClientRegistration{}, oauthFailed(serverName, "registration", "could not encode client registration request", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, registrationURL, bytes.NewReader(body))
	if err != nil {
		return DynamicClientRegistration{}, oauthFailed(serverName, "registration", "invalid OAuth registration endpoint", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return DynamicClientRegistration{}, oauthFailed(serverName, "registration", "dynamic client registration request failed", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return DynamicClientRegistration{}, oauthFailed(serverName, "registration", "could not read dynamic client registration response", err)
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return DynamicClientRegistration{}, oauthFailed(serverName, "registration",
			fmt.Sprintf("dynamic client registration returned HTTP %d", resp.StatusCode), nil)
	}
	var reg DynamicClientRegistration
	if err := json.Unmarshal(data, &reg); err != nil {
		return DynamicClientRegistration{}, oauthFailed(serverName, "registration", "could not parse dynamic client registration response", err)
	}
	if strings.TrimSpace(reg.ClientID) == "" {
		return DynamicClientRegistration{}, oauthFailed(serverName, "registration", "dynamic client registration returned empty client_id", nil)
	}
	return reg, nil
}

// OAuthLogin runs the full OAuth 2.1 PKCE (S256) flow with optional RFC 7591
// dynamic client registration, catches the redirect on a strict loopback
// listener, exchanges the authorization code, and stores the resulting token
// exclusively in the OS keyring (MCP-2, SEC-1).
func OAuthLogin(ctx context.Context, s ServerConfig, opts OAuthLoginOptions) (OAuthToken, error) {
	if s.Transport != HTTP || strings.TrimSpace(s.URL) == "" {
		return OAuthToken{}, oauthFailed(s.Name, "validate",
			fmt.Sprintf("MCP server %q must use http transport for OAuth login", s.Name), nil)
	}
	if opts.OpenBrowser == nil {
		return OAuthToken{}, oauthFailed(s.Name, "browser", "no browser opener provided for OAuth login", nil)
	}
	kr := opts.Keyring
	if kr == nil {
		var err error
		kr, err = keyring.OS()
		if err != nil {
			return OAuthToken{}, oauthFailed(s.Name, "keyring", "OS keyring is unavailable; cannot store OAuth tokens safely", err)
		}
	}
	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	cbPath := opts.CallbackPath
	if cbPath == "" {
		cbPath = defaultOAuthCallbackPath
	}

	meta, err := DiscoverOAuthMetadata(ctx, httpClient, s.Name, s.URL, s.OAuth)
	if err != nil {
		return OAuthToken{}, err
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return OAuthToken{}, oauthFailed(s.Name, "loopback", "could not open loopback callback listener", err)
	}
	defer ln.Close()
	redirectURI := fmt.Sprintf("http://127.0.0.1:%d%s", ln.Addr().(*net.TCPAddr).Port, cbPath)

	var clientID, clientSecret string
	if s.OAuth != nil && strings.TrimSpace(s.OAuth.ClientID) != "" {
		clientID = strings.TrimSpace(s.OAuth.ClientID)
	} else if meta.RegistrationEndpoint != "" {
		reg, rerr := RegisterOAuthClient(ctx, httpClient, s.Name, meta.RegistrationEndpoint, redirectURI)
		if rerr != nil {
			return OAuthToken{}, rerr
		}
		clientID = reg.ClientID
		clientSecret = reg.ClientSecret
	} else {
		return OAuthToken{}, oauthFailed(s.Name, "registration",
			fmt.Sprintf("MCP server %q has no client_id and does not advertise dynamic client registration", s.Name), nil)
	}

	verifier, challenge, err := generatePKCE()
	if err != nil {
		return OAuthToken{}, oauthFailed(s.Name, "pkce", "could not generate PKCE verifier", err)
	}
	state, err := generateRandomState()
	if err != nil {
		return OAuthToken{}, oauthFailed(s.Name, "state", "could not generate OAuth state", err)
	}

	type cbResult struct {
		code string
		err  string
		desc string
	}
	got := make(chan cbResult, 1)
	srv := &http.Server{
		ReadHeaderTimeout: 10 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != cbPath {
				http.NotFound(w, r)
				return
			}
			q := r.URL.Query()
			if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(state)) != 1 {
				http.Error(w, "unexpected OAuth state", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, oauthCallbackHTML)
			select {
			case got <- cbResult{code: q.Get("code"), err: q.Get("error"), desc: q.Get("error_description")}:
			default:
			}
		}),
	}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	scopes := meta.ScopesSupported
	if s.OAuth != nil && len(s.OAuth.Scopes) > 0 {
		scopes = s.OAuth.Scopes
	}
	authURL, err := buildAuthorizeURL(meta.AuthorizationEndpoint, clientID, redirectURI, state, challenge, s.URL, scopes)
	if err != nil {
		return OAuthToken{}, oauthFailed(s.Name, "authorize", "could not construct authorization URL", err)
	}
	if err := opts.OpenBrowser(authURL); err != nil {
		return OAuthToken{}, oauthFailed(s.Name, "browser", "could not open browser for MCP OAuth login", err)
	}

	var cb cbResult
	select {
	case <-ctx.Done():
		return OAuthToken{}, oauthFailed(s.Name, "callback", "OAuth login timed out or was cancelled", ctx.Err())
	case cb = <-got:
	}
	if cb.err != "" {
		msg := fmt.Sprintf("OAuth authorization refused: %s", cb.err)
		if cb.desc != "" {
			msg += " (" + cb.desc + ")"
		}
		return OAuthToken{}, oauthFailed(s.Name, "callback", msg, nil)
	}
	if cb.code == "" {
		return OAuthToken{}, oauthFailed(s.Name, "callback", "OAuth callback did not include an authorization code", nil)
	}

	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", cb.code)
	form.Set("redirect_uri", redirectURI)
	form.Set("client_id", clientID)
	form.Set("code_verifier", verifier)
	form.Set("resource", s.URL)
	if clientSecret != "" {
		form.Set("client_secret", clientSecret)
	}

	tok, err := exchangeOAuthToken(ctx, httpClient, s.Name, meta.TokenEndpoint, form, clientID, nowFn())
	if err != nil {
		return OAuthToken{}, err
	}
	if err := SaveOAuthToken(ctx, kr, s, tok); err != nil {
		return OAuthToken{}, err
	}
	if clientSecret != "" {
		if err := kr.Set(ctx, keyring.Service, oauthClientSecretKeyringAccount(s), clientSecret); err != nil {
			return OAuthToken{}, oauthFailed(s.Name, "keyring", "could not save dynamically registered client secret to OS keyring", err)
		}
	}
	return tok, nil
}

// RefreshOAuthToken exchanges a stored refresh token for a fresh access token
// and persists the refreshed token back to the OS keyring.
func RefreshOAuthToken(ctx context.Context, kr keyring.Keyring, httpClient *http.Client, s ServerConfig, prev OAuthToken) (OAuthToken, error) {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	tokenURL := prev.TokenURL
	if tokenURL == "" && s.OAuth != nil {
		tokenURL = s.OAuth.TokenURL
	}
	if tokenURL == "" {
		meta, err := DiscoverOAuthMetadata(ctx, httpClient, s.Name, s.URL, s.OAuth)
		if err != nil {
			return OAuthToken{}, err
		}
		tokenURL = meta.TokenEndpoint
	}
	clientID := prev.ClientID
	if clientID == "" && s.OAuth != nil {
		clientID = s.OAuth.ClientID
	}
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("refresh_token", prev.RefreshToken)
	if clientID != "" {
		form.Set("client_id", clientID)
	}
	if kr != nil {
		if secret, err := kr.Get(ctx, keyring.Service, oauthClientSecretKeyringAccount(s)); err == nil && secret != "" {
			form.Set("client_secret", secret)
		}
	}
	tok, err := exchangeOAuthToken(ctx, httpClient, s.Name, tokenURL, form, clientID, time.Now())
	if err != nil {
		return OAuthToken{}, err
	}
	if tok.RefreshToken == "" {
		tok.RefreshToken = prev.RefreshToken
	}
	if err := SaveOAuthToken(ctx, kr, s, tok); err != nil {
		return OAuthToken{}, err
	}
	return tok, nil
}

func exchangeOAuthToken(ctx context.Context, httpClient *http.Client, serverName, tokenURL string, form url.Values, clientID string, now time.Time) (OAuthToken, error) {
	if _, err := validateOAuthEndpointURL(serverName, "token", "token_endpoint", tokenURL); err != nil {
		return OAuthToken{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return OAuthToken{}, oauthFailed(serverName, "token", "invalid OAuth token endpoint", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := httpClient.Do(req)
	if err != nil {
		return OAuthToken{}, oauthFailed(serverName, "token", "OAuth token exchange request failed", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return OAuthToken{}, oauthFailed(serverName, "token", "could not read OAuth token response", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errBody struct {
			Error       string `json:"error"`
			Description string `json:"error_description"`
		}
		_ = json.Unmarshal(data, &errBody)
		msg := fmt.Sprintf("OAuth token endpoint returned HTTP %d", resp.StatusCode)
		if errBody.Error != "" {
			msg += ": " + errBody.Error
		}
		return OAuthToken{}, oauthFailed(serverName, "token", msg, nil)
	}
	var tr struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		TokenType    string `json:"token_type"`
		Scope        string `json:"scope"`
		ExpiresIn    int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(data, &tr); err != nil {
		return OAuthToken{}, oauthFailed(serverName, "token", "could not decode OAuth token response", err)
	}
	if tr.AccessToken == "" {
		return OAuthToken{}, oauthFailed(serverName, "token", "OAuth token response missing access_token", nil)
	}
	tokType := tr.TokenType
	if tokType == "" {
		tokType = "Bearer"
	}
	tok := OAuthToken{
		AccessToken:  tr.AccessToken,
		RefreshToken: tr.RefreshToken,
		TokenType:    tokType,
		Scope:        tr.Scope,
		ClientID:     clientID,
		TokenURL:     tokenURL,
	}
	if tr.ExpiresIn > 0 {
		tok.ExpiresAt = now.Add(time.Duration(tr.ExpiresIn) * time.Second).UTC()
	}
	return tok, nil
}

func fetchJSON(ctx context.Context, client *http.Client, target string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	return json.Unmarshal(data, dst)
}

func generatePKCE() (verifier, challenge string, err error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", "", err
	}
	verifier = base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(verifier))
	challenge = base64.RawURLEncoding.EncodeToString(sum[:])
	return verifier, challenge, nil
}

func generateRandomState() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func buildAuthorizeURL(endpoint, clientID, redirectURI, state, challenge, resource string, scopes []string) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("state", state)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	if resource != "" {
		q.Set("resource", resource)
	}
	if len(scopes) > 0 {
		q.Set("scope", strings.Join(scopes, " "))
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

const oauthCallbackHTML = `<!doctype html><html><head><meta charset="utf-8"><title>MCP Sign-in Complete</title>
<style>body{font:16px -apple-system,system-ui,sans-serif;color:#c7cbd1;background:#111317;
display:grid;place-items:center;height:100vh;margin:0}div{text-align:center}</style></head>
<body><div><h1>MCP sign-in complete</h1><p>You can close this tab and return to Gravity.</p></div></body></html>`
