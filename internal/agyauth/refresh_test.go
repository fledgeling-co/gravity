package agyauth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
)

// A token within refreshSkew of expiry is refreshed before it is handed out; the
// refresh re-stores the new token and reports the attempt (AUTH-9).
func TestTokenSourceRefreshesBeforeExpiry(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_ = r.ParseForm()
		if r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("refresh_token") != "refresh-1" {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"access_token":"fresh-access","refresh_token":"refresh-2","token_type":"Bearer","expires_in":3600}`))
	}))
	defer srv.Close()

	var saved AgyToken
	ts := &TokenSource{
		Account:  "me@example.com",
		Endpoint: srv.URL,
		Creds:    func() ([]Cred, error) { return []Cred{{ClientID: "id", ClientSecret: "secret"}}, nil },
		Save:     func(t AgyToken) error { saved = t; return nil },
	}
	ts.tok = AgyToken{AccessToken: "old-access", RefreshToken: "refresh-1", Expiry: time.Now().Add(time.Minute)}

	access, err := ts.Token()
	if err != nil {
		t.Fatal(err)
	}
	if access != "fresh-access" || hits != 1 {
		t.Fatalf("access=%q hits=%d, want a single refresh to fresh-access", access, hits)
	}
	if saved.RefreshToken != "refresh-2" || saved.AccessToken != "fresh-access" {
		t.Fatalf("the refreshed token was not re-stored: %+v", saved)
	}
	// A token with plenty of life left is handed out without another refresh.
	if _, err := ts.Token(); err != nil || hits != 1 {
		t.Fatalf("a valid token should not refresh again: hits=%d err=%v", hits, err)
	}
}

// A wrong client pairing is skipped; a real refusal ends with
// SUBSCRIPTION_AUTH_EXPIRED and the re-login fix (AUTH-6/9/11).
func TestTokenSourceRefreshFailureIsAuthExpired(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("client_id") == "good" {
			http.Error(w, `{"error":"invalid_grant","error_description":"expired or revoked"}`, http.StatusBadRequest)
			return
		}
		http.Error(w, `{"error":"invalid_client"}`, http.StatusUnauthorized)
	}))
	defer srv.Close()

	ts := &TokenSource{
		Account:  "me@example.com",
		Endpoint: srv.URL,
		Creds: func() ([]Cred, error) {
			return []Cred{{ClientID: "bad", ClientSecret: "x"}, {ClientID: "good", ClientSecret: "y"}}, nil
		},
	}
	ts.tok = AgyToken{AccessToken: "old", RefreshToken: "r", Expiry: time.Now().Add(-time.Minute)}
	_, err := ts.Token()
	if err == nil || !strings.Contains(err.Error(), "could not be refreshed") {
		t.Fatalf("err = %v, want an auth-expired refusal", err)
	}
	var ae *errs.Error
	if !errors.As(err, &ae) || ae.Reason != errs.ReasonSubscriptionAuthExpired {
		t.Fatalf("reason = %v, want SUBSCRIPTION_AUTH_EXPIRED", err)
	}
	if !strings.Contains(ae.Metadata["fix"], "gty auth login") {
		t.Fatalf("the refusal should carry the re-login fix: %v", ae.Metadata)
	}
}

// The full browser flow: the authorize URL carries PKCE and the state, the
// loopback completes only on the matching callback GET, and the code is
// exchanged, trying each client pair until one is accepted (AUTH-5/6).
func TestBrowserLoginCompletesThroughLoopback(t *testing.T) {
	token := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("code") != "the-code" {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		if r.Form.Get("client_id") != "right" {
			http.Error(w, `{"error":"invalid_client"}`, http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"access_token":"A","refresh_token":"R","token_type":"Bearer","expires_in":3600}`))
	}))
	defer token.Close()
	userinfo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer A" {
			http.Error(w, "no", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"email":"me@example.com"}`))
	}))
	defer userinfo.Close()

	oldTok, oldInfo := tokenExchangeEndpoint, UserinfoEndpoint
	tokenExchangeEndpoint, UserinfoEndpoint = token.URL, userinfo.URL
	defer func() { tokenExchangeEndpoint, UserinfoEndpoint = oldTok, oldInfo }()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	open := func(raw string) error {
		u, _ := url.Parse(raw)
		q := u.Query()
		if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
			t.Errorf("authorize URL lacks PKCE: %s", raw)
		}
		redirect, state := q.Get("redirect_uri"), q.Get("state")
		go func() {
			// A wrong path and a forged state must not complete the flow; only the
			// callback path with the matching state does.
			resp, _ := http.Get(strings.Replace(redirect, CallbackPath, "/nope", 1) + "?state=" + state + "&code=x")
			if resp != nil {
				resp.Body.Close()
			}
			resp, _ = http.Get(redirect + "?state=forged&code=x")
			if resp != nil {
				resp.Body.Close()
			}
			resp, _ = http.Get(redirect + "?state=" + state + "&code=the-code")
			if resp != nil {
				resp.Body.Close()
			}
		}()
		return nil
	}

	res, err := BrowserLogin(ctx, []Cred{{ClientID: "wrong", ClientSecret: "a"}, {ClientID: "right", ClientSecret: "b"}}, open)
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if res.Email != "me@example.com" || res.Token.AccessToken != "A" || res.Token.RefreshToken != "R" {
		t.Fatalf("login result = %+v", res)
	}
}
