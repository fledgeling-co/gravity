package agyauth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/fledgeling-co/gravity/internal/keyring"
)

// Reading agy's stored OAuth token (AUTH-7, AUTH-8). agy stores its credential in
// the OS keychain under service "gemini", account "antigravity" — NOT the
// per-email item the earlier import path assumed. The value is wrapped by
// zalando/go-keyring's large-secret encoding: the literal prefix
// "go-keyring-base64:" followed by base64 of a JSON object
//
//	{"token":{"access_token","refresh_token","token_type","expiry","expires_in"},
//	 "auth_method":"consumer","id_token_email":"<account>"}
//
// This shape was confirmed against the live keychain on 2026-11-24. auth_method is
// the tier string the User-Agent carries (AUTH-2/4), and expiry decides whether a
// refresh is needed before a call (MODEL-8).

// AgyTokenService and AgyTokenAccount are where agy's go-keyring item lives.
const (
	AgyTokenService = "gemini"
	AgyTokenAccount = "antigravity"

	goKeyringBase64Prefix = "go-keyring-base64:"
)

// AgyToken is agy's decoded stored credential.
type AgyToken struct {
	AccessToken  string
	RefreshToken string
	TokenType    string
	Expiry       time.Time
	AuthMethod   AuthMethod
	Email        string
}

// Expired reports whether the access token is at or past its expiry (with a small
// skew so a token about to expire is refreshed rather than sent).
func (t AgyToken) Expired() bool {
	if t.Expiry.IsZero() {
		return false // no expiry recorded: treat as usable, let the endpoint decide
	}
	return time.Now().Add(30 * time.Second).After(t.Expiry)
}

// storedToken is the JSON agy base64-wraps in its keyring item.
type storedToken struct {
	Token struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		TokenType    string `json:"token_type"`
		Expiry       string `json:"expiry"`
	} `json:"token"`
	AuthMethod   string `json:"auth_method"`
	IDTokenEmail string `json:"id_token_email"`
}

// ReadAgyToken reads and decodes agy's stored token from the keyring (AUTH-7). A
// missing item returns keyring.ErrNotFound so the caller can fall back to a fresh
// sign-in.
func ReadAgyToken(ctx context.Context, kr keyring.Keyring) (AgyToken, error) {
	raw, err := kr.Get(ctx, AgyTokenService, AgyTokenAccount)
	if err != nil {
		return AgyToken{}, err
	}
	return DecodeAgyToken(raw)
}

// DecodeAgyToken decodes the keyring value: the go-keyring-base64 wrapper, then
// the JSON. It is separate from the read so it can be tested without a keychain.
func DecodeAgyToken(raw string) (AgyToken, error) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, goKeyringBase64Prefix) {
		return AgyToken{}, fmt.Errorf("agy token is not in the expected go-keyring-base64 form")
	}
	decoded, err := base64.StdEncoding.DecodeString(raw[len(goKeyringBase64Prefix):])
	if err != nil {
		return AgyToken{}, fmt.Errorf("decode agy token base64: %w", err)
	}
	var st storedToken
	if err := json.Unmarshal(decoded, &st); err != nil {
		return AgyToken{}, fmt.Errorf("parse agy token json: %w", err)
	}
	if st.Token.AccessToken == "" {
		return AgyToken{}, fmt.Errorf("agy token has no access_token")
	}
	// Keep agy's real auth_method string even when it is outside AUTH-4's known set
	// (the live account read "consumer", which that set predates), so the
	// User-Agent matches agy rather than a forced default. Empty falls back.
	method := AuthMethod(st.AuthMethod)
	if method == "" {
		method = DefaultAuthMethod
	}
	tok := AgyToken{
		AccessToken:  st.Token.AccessToken,
		RefreshToken: st.Token.RefreshToken,
		TokenType:    st.Token.TokenType,
		AuthMethod:   method,
		Email:        st.IDTokenEmail,
	}
	if st.Token.Expiry != "" {
		if exp, err := time.Parse(time.RFC3339, st.Token.Expiry); err == nil {
			tok.Expiry = exp
		}
	}
	return tok, nil
}
