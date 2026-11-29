package agyauth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
)

// Token refresh (AUTH-9). An access token is refreshed through Google's token
// endpoint with the refresh token before it expires, and once more on demand
// when the backend rejects it (AUTH-11). Each refresh is reported as its own
// event; a refresh that fails ends the run with SUBSCRIPTION_AUTH_EXPIRED and
// the re-login command, never a fall-through to another credential.

// refreshSkew is how long before expiry a token is refreshed rather than sent.
const refreshSkew = 5 * time.Minute

// ReloginFix is the command that repairs an expired subscription sign-in.
const ReloginFix = "gty auth login (or sign in with agy, then gty auth login --import-agy)"

// RefreshEvent is one refresh attempt, for the session log (AUTH-9).
type RefreshEvent struct {
	Account string
	OK      bool
	Expiry  time.Time
	Err     string
}

// TokenSource hands out a valid access token for one subscription account,
// refreshing it when it is close to expiry.
type TokenSource struct {
	Account string
	// Creds yields the installed-app client pairs to refresh with, scanned from
	// the agy binary (AUTH-6); they are tried in order.
	Creds func() ([]Cred, error)
	// Save persists a refreshed token (Gravity's own keychain item); nil skips it.
	Save func(AgyToken) error
	// OnRefresh is told about every refresh attempt; nil ignores it.
	OnRefresh func(RefreshEvent)
	// Endpoint is the token endpoint; "" is Google's.
	Endpoint string
	Client   *http.Client

	mu  sync.Mutex
	tok AgyToken
}

// NewTokenSource starts a source from a stored token.
func NewTokenSource(account string, tok AgyToken) *TokenSource {
	return &TokenSource{Account: account, tok: tok}
}

// Current is the token as it stands, without refreshing.
func (s *TokenSource) Current() AgyToken {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tok
}

// Token returns an access token valid for at least refreshSkew, refreshing first
// when the stored one is within it (AUTH-9). Prefer TokenContext when a caller
// has a cancellable context.
func (s *TokenSource) Token() (string, error) {
	return s.TokenContext(context.Background())
}

// TokenContext returns an access token valid for at least refreshSkew,
// refreshing with ctx when the stored token is close to expiry (AUTH-9).
// OnRefresh is always invoked after releasing s.mu so callbacks may safely
// inspect s.Current().
func (s *TokenSource) TokenContext(ctx context.Context) (string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.tok.AccessToken != "" && (s.tok.Expiry.IsZero() || time.Until(s.tok.Expiry) > refreshSkew) {
		tok := s.tok.AccessToken
		s.mu.Unlock()
		return tok, nil
	}
	ev, err := s.refreshLocked(ctx)
	tok := s.tok.AccessToken
	onRefresh := s.OnRefresh
	s.mu.Unlock()
	if onRefresh != nil {
		onRefresh(ev)
	}
	if err != nil {
		return "", err
	}
	return tok, nil
}

// Refresh refreshes now, whatever the expiry says: the backend has rejected the
// token (AUTH-11's one bounded refresh before declaring it expired).
func (s *TokenSource) Refresh(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	ev, err := s.refreshLocked(ctx)
	onRefresh := s.OnRefresh
	s.mu.Unlock()
	if onRefresh != nil {
		onRefresh(ev)
	}
	return err
}

func (s *TokenSource) refreshLocked(ctx context.Context) (RefreshEvent, error) {
	err := s.doRefresh(ctx)
	ev := RefreshEvent{Account: s.Account, OK: err == nil, Expiry: s.tok.Expiry}
	if err != nil {
		ev.Err = err.Error()
		return ev, errs.New(errs.ReasonSubscriptionAuthExpired,
			"the subscription sign-in for "+s.Account+" could not be refreshed: "+err.Error(),
			map[string]string{"fix": ReloginFix})
	}
	return ev, nil
}

func expiryFromExpiresIn(now time.Time, expiresIn int) time.Time {
	if expiresIn <= 0 {
		return time.Time{}
	}
	const maxSeconds = int(math.MaxInt64 / int64(time.Second))
	if expiresIn > maxSeconds {
		return now.Add(time.Duration(math.MaxInt64))
	}
	return now.Add(time.Duration(expiresIn) * time.Second)
}

func (s *TokenSource) doRefresh(ctx context.Context) error {
	if s.tok.RefreshToken == "" {
		return fmt.Errorf("no refresh token is stored")
	}
	if s.Creds == nil {
		return fmt.Errorf("no OAuth client to refresh with")
	}
	creds, err := s.Creds()
	if err != nil {
		return err
	}
	if len(creds) == 0 {
		return fmt.Errorf("no OAuth client found in the agy binary")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	var last error
	for _, c := range creds {
		tr, err := postToken(ctx, s.httpClient(), s.tokenURL(), RefreshForm(c, s.tok.RefreshToken))
		if err != nil {
			last = err
			if isInvalidClient(err) {
				continue // a wrong id×secret pairing changes nothing; try the next (AUTH-6)
			}
			return err
		}
		s.tok.AccessToken = tr.AccessToken
		if tr.RefreshToken != "" {
			s.tok.RefreshToken = tr.RefreshToken
		}
		if tr.TokenType != "" {
			s.tok.TokenType = tr.TokenType
		}
		s.tok.Expiry = expiryFromExpiresIn(time.Now(), tr.ExpiresIn)
		if s.Save != nil {
			if err := s.Save(s.tok); err != nil {
				return fmt.Errorf("refreshed, but could not store the new token: %w", err)
			}
		}
		return nil
	}
	return last
}

func (s *TokenSource) tokenURL() string {
	if s.Endpoint != "" {
		return s.Endpoint
	}
	return TokenEndpoint
}

func (s *TokenSource) httpClient() *http.Client {
	return agyHTTPClient(s.Client)
}

// tokenResponse is the token endpoint's JSON reply.
type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	TokenType    string `json:"token_type"`
	ExpiresIn    int    `json:"expires_in"`
	Error        string `json:"error"`
	ErrorDesc    string `json:"error_description"`
}

// tokenError is a refusal from the token endpoint.
type tokenError struct{ code, desc string }

func (e tokenError) Error() string {
	if e.desc != "" {
		return e.code + ": " + e.desc
	}
	return e.code
}

func isInvalidClient(err error) bool {
	te, ok := err.(tokenError)
	return ok && (te.code == "invalid_client" || te.code == "unauthorized_client")
}

// postToken sends a token-endpoint form and decodes the reply. The form carries
// the client secret, so neither it nor the reply body is put in an error.
func postToken(ctx context.Context, c *http.Client, endpoint string, form url.Values) (tokenResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return tokenResponse{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.Do(req)
	if err != nil {
		return tokenResponse{}, fmt.Errorf("token endpoint: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return tokenResponse{}, fmt.Errorf("read token endpoint response: %w", err)
	}
	var tr tokenResponse
	_ = json.Unmarshal(body, &tr)
	if resp.StatusCode != http.StatusOK || tr.Error != "" {
		code := sanitizeRemoteText(tr.Error, 128)
		if code == "" {
			code = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return tokenResponse{}, tokenError{code: code, desc: sanitizeRemoteText(tr.ErrorDesc, 300)}
	}
	if tr.AccessToken == "" {
		return tokenResponse{}, fmt.Errorf("the token endpoint returned no access token")
	}
	return tr, nil
}

// EncodeAgyToken renders a token in the go-keyring-base64 form agy stores, so
// Gravity's own keychain item decodes with DecodeAgyToken.
func EncodeAgyToken(t AgyToken) (string, error) {
	var st storedToken
	st.Token.AccessToken = t.AccessToken
	st.Token.RefreshToken = t.RefreshToken
	st.Token.TokenType = t.TokenType
	if !t.Expiry.IsZero() {
		st.Token.Expiry = t.Expiry.UTC().Format(time.RFC3339)
	}
	st.AuthMethod = string(t.AuthMethod)
	st.IDTokenEmail = t.Email
	b, err := json.Marshal(st)
	if err != nil {
		return "", err
	}
	return goKeyringBase64Prefix + base64.StdEncoding.EncodeToString(b), nil
}
