package main

import (
	"context"
	"os"
	"time"

	"github.com/fledgeling-co/gravity/internal/keyring"
	"github.com/fledgeling-co/gravity/internal/model"
)

// apiHost is the host the api-key backend posts to. It defaults to the public
// Gemini API and can be pointed at a compatible endpoint — a proxy, an
// enterprise gateway, or a local server — with GRAVITY_API_HOST (the full scheme
// and host, e.g. https://proxy.example.com). The streaming path shape is appended
// by model.APIKeyStreamURL, so the override names the origin only.
func apiHost() string {
	if h := os.Getenv("GRAVITY_API_HOST"); h != "" {
		return h
	}
	return model.GeminiAPIHost
}

// apiKeyAccount is the keyring account the Gemini api-key credential is stored
// under (AUTH-7). `security add-generic-password -s dev.gravity.cli -a
// gemini-api-key` writes it; gty reads it here.
const apiKeyAccount = "gemini-api-key"

// resolveAPIKey finds the Gemini api key: the GEMINI_API_KEY environment variable
// first (an explicit override), then the OS keychain under Gravity's own service
// (AUTH-7, SEC-1 — the key lives in the keychain, never a config file). It
// returns "" when neither has it.
func resolveAPIKey() string {
	if k := os.Getenv("GEMINI_API_KEY"); k != "" {
		return k
	}
	kr, err := keyring.OS()
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	k, err := kr.Get(ctx, keyring.Service, apiKeyAccount)
	if err != nil {
		return ""
	}
	return k
}
