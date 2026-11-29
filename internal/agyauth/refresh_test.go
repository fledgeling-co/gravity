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

// b2-015: TokenContext honours ctx cancellation, invokes OnRefresh outside s.mu
// (so calling Current() does not deadlock), and leaves Expiry zero when
// expires_in <= 0.
func TestTokenSourceContextOnRefreshAndZeroExpiresIn(t *testing.T) {
	// 1. Cancellation aborts slow refresh promptly.
	blockCh := make(chan struct{})
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-blockCh:
		}
	}))
	defer func() {
		close(blockCh)
		slowSrv.Close()
	}()

	tsSlow := &TokenSource{
		Account:  "slow@example.com",
		Endpoint: slowSrv.URL,
		Creds:    func() ([]Cred, error) { return []Cred{{ClientID: "id", ClientSecret: "sec"}}, nil },
	}
	tsSlow.tok = AgyToken{AccessToken: "old", RefreshToken: "r", Expiry: time.Now().Add(-time.Minute)}
	cctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := tsSlow.TokenContext(cctx); err == nil {
		t.Fatal("expected error when TokenContext ctx is cancelled")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("TokenContext took too long to abort: %v", time.Since(start))
	}

	// 2. OnRefresh calling Current() must not deadlock, and expires_in=0 yields zero Expiry.
	var hits int
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = w.Write([]byte(`{"access_token":"tok-no-exp","token_type":"Bearer","expires_in":0}`))
	}))
	defer okSrv.Close()

	var currentInCallback AgyToken
	ts := &TokenSource{
		Account:  "me@example.com",
		Endpoint: okSrv.URL,
		Creds:    func() ([]Cred, error) { return []Cred{{ClientID: "id", ClientSecret: "sec"}}, nil },
	}
	ts.OnRefresh = func(ev RefreshEvent) {
		currentInCallback = ts.Current() // would deadlock if s.mu were still held
	}
	ts.tok = AgyToken{AccessToken: "old", RefreshToken: "r", Expiry: time.Now().Add(-time.Minute)}

	tok, err := ts.TokenContext(context.Background())
	if err != nil || tok != "tok-no-exp" {
		t.Fatalf("TokenContext = %q, err=%v", tok, err)
	}
	if currentInCallback.AccessToken != "tok-no-exp" {
		t.Fatalf("Current() in OnRefresh = %+v", currentInCallback)
	}
	if !ts.Current().Expiry.IsZero() {
		t.Fatalf("expires_in=0 must leave Expiry zero, got %v", ts.Current().Expiry)
	}
	// Subsequent call must reuse token rather than refreshing on every call.
	if _, err := ts.TokenContext(context.Background()); err != nil || hits != 1 {
		t.Fatalf("zero-expiry token caused redundant refresh: hits=%d err=%v", hits, err)
	}
}

// b2-002, b2-013, b2-017: postToken and BrowserLogin sanitize remote error
// strings against terminal escapes, block redirects, and report body read errors.
func TestOAuthErrorsSanitizeBlockRedirectsAndCheckReadError(t *testing.T) {
	// 1. Redirect from token endpoint is not followed.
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

	ts := &TokenSource{
		Account:  "a",
		Endpoint: redir.URL,
		Creds:    func() ([]Cred, error) { return []Cred{{ClientID: "id", ClientSecret: "sec"}}, nil },
	}
	ts.tok = AgyToken{RefreshToken: "r", Expiry: time.Now().Add(-time.Minute)}
	if _, err := ts.TokenContext(context.Background()); err == nil {
		t.Fatal("expected error when token endpoint redirects")
	}
	if targetHits != 0 {
		t.Fatalf("token endpoint redirect was followed (%d hits)", targetHits)
	}

	// 2. postToken strips ESC from error_description and reports body read errors.
	escSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"bad\u001b]52;c;eA==\u0007desc"}`))
	}))
	defer escSrv.Close()
	_, err := postToken(context.Background(), agyHTTPClient(escSrv.Client()), escSrv.URL, url.Values{})
	if err == nil {
		t.Fatal("expected tokenError")
	}
	if strings.ContainsRune(err.Error(), 0x1b) || strings.ContainsRune(err.Error(), 0x07) {
		t.Fatalf("SEC-3 escape survived in postToken error: %q", err.Error())
	}

	_, rerr := postToken(context.Background(), &http.Client{Transport: errBodyRoundTripper{status: http.StatusOK}}, "https://example.invalid", url.Values{})
	if rerr == nil || !strings.Contains(rerr.Error(), "connection reset") {
		t.Fatalf("expected read error from postToken, got %v", rerr)
	}

	// 3. BrowserLogin sanitizes cb.err from callback query string.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, lerr := BrowserLogin(ctx, []Cred{{ClientID: "id", ClientSecret: "sec"}}, func(raw string) error {
		u, _ := url.Parse(raw)
		q := u.Query()
		go func() {
			cbURL := q.Get("redirect_uri") + "?state=" + url.QueryEscape(q.Get("state")) + "&error=" + url.QueryEscape("access_denied\x1b[31m")
			if resp, err := http.Get(cbURL); err == nil {
				resp.Body.Close()
			}
		}()
		return nil
	})
	if lerr == nil {
		t.Fatal("expected sign-in refused error")
	}
	if strings.ContainsRune(lerr.Error(), 0x1b) {
		t.Fatalf("SEC-3 escape survived in BrowserLogin error: %q", lerr.Error())
	}
}
