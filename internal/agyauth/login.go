package agyauth

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

// The installed-app sign-in (AUTH-5): authorize in the browser with PKCE, catch
// the redirect on a one-shot loopback listener, exchange the code, and read the
// signed-in email. The loopback is strict: only a GET of the callback path that
// carries the expected state completes it; anything else is answered and
// ignored, so a stray or forged request cannot end the flow.

// UserinfoEndpoint returns the signed-in account's email. A var, not a const, so
// a test can point the exchange at a local server.
var UserinfoEndpoint = "https://www.googleapis.com/oauth2/v2/userinfo"

// tokenExchangeEndpoint is Google's token endpoint by default; a test overrides it.
var tokenExchangeEndpoint = TokenEndpoint

// LoginResult is a completed sign-in: the token and the email it belongs to.
type LoginResult struct {
	Token AgyToken
	Email string
}

// callback is what the loopback listener captured.
type callback struct {
	code string
	err  string
}

// BrowserLogin runs the full installed-app flow (AUTH-5): it opens a one-shot
// loopback listener, calls openBrowser with the authorize URL, waits for the
// redirect carrying the matching state, exchanges the code with each scanned
// client pair until one works (AUTH-6), reads the email, and returns the token.
// openBrowser is injected so a test drives the redirect without a real browser.
func BrowserLogin(ctx context.Context, creds []Cred, openBrowser func(url string) error) (LoginResult, error) {
	if len(creds) == 0 {
		return LoginResult{}, fmt.Errorf("no OAuth client was found in the agy binary; install agy, or use an api-key account")
	}
	pkce, err := NewPKCE()
	if err != nil {
		return LoginResult{}, err
	}
	state, err := RandomState()
	if err != nil {
		return LoginResult{}, err
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return LoginResult{}, fmt.Errorf("could not open the loopback listener: %w", err)
	}
	defer ln.Close()
	redirectURI := fmt.Sprintf("http://127.0.0.1:%d%s", ln.Addr().(*net.TCPAddr).Port, CallbackPath)

	got := make(chan callback, 1)
	srv := &http.Server{Handler: loopbackHandler(state, got), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	// The authorize URL uses the first client id; the id is not secret, and the
	// exchange below tries every pair, so the browser step is pair-independent.
	if err := openBrowser(AuthorizeURL(creds[0].ClientID, redirectURI, state, pkce.Challenge, DefaultScopes)); err != nil {
		return LoginResult{}, fmt.Errorf("could not open the browser for sign-in: %w", err)
	}

	select {
	case <-ctx.Done():
		return LoginResult{}, ctx.Err()
	case cb := <-got:
		if cb.err != "" {
			return LoginResult{}, fmt.Errorf("sign-in was refused: %s", sanitizeRemoteText(cb.err, 200))
		}
		return exchangeAndIdentify(ctx, creds, cb.code, redirectURI, pkce.Verifier)
	}
}

// loopbackHandler answers the OAuth redirect. It completes the flow only on a GET
// of the callback path whose state matches, compared in constant time; every
// other request gets a 404 and does not end the flow (AUTH-5, strict parse).
func loopbackHandler(wantState string, got chan<- callback) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != CallbackPath {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(wantState)) != 1 {
			http.Error(w, "unexpected state", http.StatusBadRequest)
			return
		}
		cb := callback{code: q.Get("code"), err: q.Get("error")}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, signedInPage)
		select {
		case got <- cb:
		default: // a second redirect after the first completed: ignore it
		}
	})
}

// exchangeAndIdentify trades the code for a token, trying each client pair until
// one is accepted, then reads the account email (AUTH-5/6).
func exchangeAndIdentify(ctx context.Context, creds []Cred, code, redirectURI, verifier string) (LoginResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var last error
	for _, c := range creds {
		tr, err := postToken(ctx, defaultHTTPClient, tokenExchangeEndpoint, TokenExchangeForm(c, code, redirectURI, verifier))
		if err != nil {
			last = err
			if isInvalidClient(err) {
				continue // a wrong id×secret pairing; try the next (AUTH-6)
			}
			return LoginResult{}, err
		}
		tok := AgyToken{
			AccessToken:  tr.AccessToken,
			RefreshToken: tr.RefreshToken,
			TokenType:    tr.TokenType,
			Expiry:       expiryFromExpiresIn(time.Now(), tr.ExpiresIn),
			AuthMethod:   DefaultAuthMethod,
		}
		tok.Email = fetchEmail(ctx, tok.AccessToken)
		return LoginResult{Token: tok, Email: tok.Email}, nil
	}
	if last == nil {
		last = fmt.Errorf("every OAuth client the agy binary carries was rejected")
	}
	return LoginResult{}, last
}

// fetchEmail reads the signed-in account's email; "" when it cannot, which only
// leaves the account unlabelled, never blocks the sign-in.
func fetchEmail(ctx context.Context, accessToken string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, UserinfoEndpoint, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := defaultHTTPClient.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	var info struct {
		Email string `json:"email"`
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<10))
	if err != nil {
		return ""
	}
	_ = json.Unmarshal(body, &info)
	return info.Email
}

const signedInPage = `<!doctype html><html><head><meta charset="utf-8"><title>Signed in</title>
<style>body{font:16px -apple-system,system-ui,sans-serif;color:#c7cbd1;background:#111317;
display:grid;place-items:center;height:100vh;margin:0}div{text-align:center}</style></head>
<body><div><h1>Signed in</h1><p>You can close this tab and return to Gravity.</p></div></body></html>`
