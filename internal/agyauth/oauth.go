package agyauth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/url"
	"strings"
)

// Google's installed-app OAuth endpoints (AUTH-5).
const (
	AuthorizeEndpoint = "https://accounts.google.com/o/oauth2/auth"
	TokenEndpoint     = "https://oauth2.googleapis.com/token"
	CallbackPath      = "/auth/callback"
)

// DefaultScopes are the scopes the subscription flow requests (AUTH-5) [P3].
var DefaultScopes = []string{
	"https://www.googleapis.com/auth/cloud-platform",
	"https://www.googleapis.com/auth/userinfo.email",
	"https://www.googleapis.com/auth/userinfo.profile",
}

// PKCE is a code verifier and its S256 challenge (AUTH-5).
type PKCE struct {
	Verifier  string
	Challenge string
}

// NewPKCE generates a PKCE pair: a 32-byte base64url verifier and its SHA-256
// challenge, as RFC 7636 specifies.
func NewPKCE() (PKCE, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return PKCE{}, err
	}
	verifier := base64.RawURLEncoding.EncodeToString(b)
	sum := sha256.Sum256([]byte(verifier))
	return PKCE{Verifier: verifier, Challenge: base64.RawURLEncoding.EncodeToString(sum[:])}, nil
}

// RandomState returns an unguessable OAuth state value (AUTH-5).
func RandomState() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// AuthorizeURL builds the installed-app authorization URL (AUTH-5): offline
// access for a refresh token, S256 PKCE, and the state the loopback checks.
func AuthorizeURL(clientID, redirectURI, state, challenge string, scopes []string) string {
	if len(scopes) == 0 {
		scopes = DefaultScopes
	}
	q := url.Values{}
	q.Set("client_id", clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("response_type", "code")
	q.Set("scope", strings.Join(scopes, " "))
	q.Set("state", state)
	q.Set("code_challenge", challenge)
	q.Set("code_challenge_method", "S256")
	q.Set("access_type", "offline")
	q.Set("prompt", "consent")
	return AuthorizeEndpoint + "?" + q.Encode()
}

// TokenExchangeForm builds the form body for the authorization_code exchange
// (AUTH-5): the code, the PKCE verifier, and the installed-app client pair.
func TokenExchangeForm(cred Cred, code, redirectURI, verifier string) url.Values {
	v := url.Values{}
	v.Set("grant_type", "authorization_code")
	v.Set("code", code)
	v.Set("redirect_uri", redirectURI)
	v.Set("client_id", cred.ClientID)
	v.Set("client_secret", cred.ClientSecret)
	v.Set("code_verifier", verifier)
	return v
}

// RefreshForm builds the form body for a refresh-token grant (AUTH-9).
func RefreshForm(cred Cred, refreshToken string) url.Values {
	v := url.Values{}
	v.Set("grant_type", "refresh_token")
	v.Set("refresh_token", refreshToken)
	v.Set("client_id", cred.ClientID)
	v.Set("client_secret", cred.ClientSecret)
	return v
}
