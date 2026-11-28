package model

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
)

func TestCatalog_LiveGeminiOpenRouterAndFallback(t *testing.T) {
	// 1. Live Gemini /v1beta/models with TTL cache + static merge.
	var calls atomic.Int32
	geminiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1beta/models" {
			t.Errorf("path = %q, want /v1beta/models", r.URL.Path)
		}
		if r.Header.Get("x-goog-api-key") != "test-key" {
			t.Errorf("missing x-goog-api-key header")
		}
		_, _ = w.Write([]byte(`{"models":[
			{"name":"models/gemini-4-argon","displayName":"Argon","inputTokenLimit":1048576,"outputTokenLimit":65536,"supportedGenerationMethods":["generateContent","streamGenerateContent"]},
			{"name":"models/gemini-4-flash-live","description":"Fast live tier","inputTokenLimit":1048576,"outputTokenLimit":32768,"supportedGenerationMethods":["generateContent"]},
			{"name":"models/embedding-001","supportedGenerationMethods":["embedContent"]}
		]}`))
	}))
	defer geminiSrv.Close()

	now := time.Date(2026, 11, 29, 4, 0, 0, 0, time.UTC)
	cat := NewCatalog(CatalogConfig{
		Endpoint: geminiSrv.URL,
		APIKey:   "test-key",
		Backend:  BackendAPIKey,
		Client:   geminiSrv.Client(),
		TTL:      5 * time.Minute,
		Now:      func() time.Time { return now },
	})

	entries, live, err := cat.List(context.Background())
	if err != nil || !live {
		t.Fatalf("List = (live=%v, err=%v), want (true, nil)", live, err)
	}
	foundLive := false
	foundArgon := false
	for _, e := range entries {
		if e.ID == "embedding-001" {
			t.Fatal("non-generateContent embedding model should be filtered out")
		}
		if e.ID == "gemini-4-flash-live" && e.FastTier && e.Source == "live" {
			foundLive = true
		}
		if e.ID == "gemini-4-argon" && e.ContextWindow == 1048576 && e.Price.InputPerM > 0 {
			foundArgon = true
		}
	}
	if !foundLive || !foundArgon {
		t.Fatalf("merged catalog missing expected live/static entries: %+v", entries)
	}

	// Second call within TTL hits cache without hitting HTTP again.
	_, live2, err2 := cat.List(context.Background())
	if err2 != nil || !live2 || calls.Load() != 1 {
		t.Fatalf("expected cached hit: live=%v err=%v calls=%d", live2, err2, calls.Load())
	}

	// 2. Live OpenRouter /v1/models parsing.
	orSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("openrouter path = %q, want /v1/models", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer or-key" {
			t.Errorf("missing bearer auth")
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"anthropic/claude-sonnet-4.6","name":"Claude Sonnet 4.6","context_length":200000,"zdr":true}]}`))
	}))
	defer orSrv.Close()

	orCat := NewCatalog(CatalogConfig{
		Endpoint: orSrv.URL,
		APIKey:   "or-key",
		Backend:  BackendGateway,
		Client:   orSrv.Client(),
	})
	orEntries, orLive, orErr := orCat.List(context.Background())
	if orErr != nil || !orLive {
		t.Fatalf("OpenRouter List = (live=%v, err=%v)", orLive, orErr)
	}
	foundSonnet := false
	for _, e := range orEntries {
		if e.ID == "anthropic/claude-sonnet-4.6" && e.SupportsZDR && e.ContextWindow == 200000 {
			foundSonnet = true
		}
	}
	if !foundSonnet {
		t.Fatalf("OpenRouter catalog missing sonnet entry: %+v", orEntries)
	}

	// 3. Transient HTTP error falls back to static registry, reports fetchErr, and does NOT poison cache.
	var flakyCalls atomic.Int32
	flakySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if flakyCalls.Add(1) == 1 {
			http.Error(w, "upstream down", http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"openai/gpt-5-recovered","name":"Recovered"}]}`))
	}))
	defer flakySrv.Close()

	flakyCat := NewCatalog(CatalogConfig{
		Endpoint: flakySrv.URL,
		Backend:  BackendGateway,
		Client:   flakySrv.Client(),
		TTL:      5 * time.Minute,
	})
	fallbackEntries, fallbackLive, fetchErr := flakyCat.List(context.Background())
	if fallbackLive || fetchErr == nil || len(fallbackEntries) == 0 {
		t.Fatalf("expected static fallback + fetchErr, got len=%d live=%v err=%v", len(fallbackEntries), fallbackLive, fetchErr)
	}
	// Immediate retry recovers live catalog instead of serving a poisoned 5m cache.
	recEntries, recLive, recErr := flakyCat.List(context.Background())
	if recErr != nil || !recLive {
		t.Fatalf("expected live recovery on next call, got live=%v err=%v", recLive, recErr)
	}
	foundRecovered := false
	for _, e := range recEntries {
		if e.ID == "openai/gpt-5-recovered" {
			foundRecovered = true
		}
	}
	if !foundRecovered {
		t.Fatalf("recovered catalog missing live model: %+v", recEntries)
	}

	// 4. Non-loopback cleartext HTTP endpoint is refused.
	cleartextCat := NewCatalog(CatalogConfig{
		Endpoint: "http://api.example.com/v1",
		Backend:  BackendGateway,
	})
	_, cLive, cErr := cleartextCat.List(context.Background())
	if cLive || cErr == nil || !strings.Contains(cErr.Error(), "cleartext HTTP") {
		t.Fatalf("expected cleartext HTTP refusal, got live=%v err=%v", cLive, cErr)
	}
}

func TestResolveModelSlug_ExactAutoCorrectAndSuggestions(t *testing.T) {
	known := []string{
		"gemini-4-argon",
		"gemini-4-carbon",
		"gemini-4-neon",
		"gemini-4-hydrogen",
		"anthropic/claude-sonnet-4.6",
		"openai/gpt-5-mini",
	}

	// 1. Exact match.
	r := ResolveModelSlug("gemini-4-argon", known)
	if !r.Exact || r.AutoCorrected || r.Resolved != "gemini-4-argon" {
		t.Fatalf("exact match failed: %+v", r)
	}

	// 2. Near-miss typo auto-corrected.
	r2 := ResolveModelSlug("gemini-4-argn", known)
	if !r2.AutoCorrected || r2.Resolved != "gemini-4-argon" || r2.Notice == "" {
		t.Fatalf("near-miss auto-correct failed: %+v", r2)
	}

	// 3. Separator normalization.
	r3 := ResolveModelSlug("gemini_4_carbon", known)
	if !r3.AutoCorrected || r3.Resolved != "gemini-4-carbon" {
		t.Fatalf("separator auto-correct failed: %+v", r3)
	}

	// 4. Unambiguous short suffix.
	r4 := ResolveModelSlug("hydrogen", known)
	if !r4.AutoCorrected || r4.Resolved != "gemini-4-hydrogen" {
		t.Fatalf("suffix auto-correct failed: %+v", r4)
	}

	// 5. Provider-prefixed near-miss without provider prefix.
	r5 := ResolveModelSlug("claude-sonet-4.6", known)
	if !r5.AutoCorrected || r5.Resolved != "anthropic/claude-sonnet-4.6" {
		t.Fatalf("provider-stripped near-miss failed: %+v", r5)
	}

	// 6. Far/unknown slug does NOT silently guess; returns suggestions when close or empty resolved.
	r6 := ResolveModelSlug("completely-nonexistent-xyz", known)
	if r6.Exact || r6.AutoCorrected || r6.Resolved != "" {
		t.Fatalf("unknown slug should not auto-correct: %+v", r6)
	}
}

func TestApplyFastRouting(t *testing.T) {
	reg := NewRegistry()
	req := Request{
		Model:  "gemini-4-neon",
		Config: GenerationConfig{Thinking: ThinkingHigh},
	}

	// Disabled leaves request untouched.
	unchanged, note := ApplyFastRouting(req, reg, false, true)
	if unchanged.Model != "gemini-4-neon" || unchanged.Config.Thinking != ThinkingHigh || note != "" {
		t.Fatalf("disabled fast routing mutated request: %+v note=%q", unchanged, note)
	}

	// Enabled without model switch lowers thinking only.
	thinkOnly, note1 := ApplyFastRouting(req, reg, true, false)
	if thinkOnly.Model != "gemini-4-neon" || thinkOnly.Config.Thinking != ThinkingLow || note1 == "" {
		t.Fatalf("fast thinking-only failed: %+v note=%q", thinkOnly, note1)
	}

	// Enabled with model switch selects fast/subagent tier (gemini-4-hydrogen) + ThinkingLow.
	switched, note2 := ApplyFastRouting(req, reg, true, true)
	if switched.Model != "gemini-4-hydrogen" || switched.Config.Thinking != ThinkingLow || !strings.Contains(note2, "gemini-4-hydrogen") {
		t.Fatalf("fast model switch failed: %+v note=%q", switched, note2)
	}
}

func TestCheckZDR_FailClosed(t *testing.T) {
	// ZDR off always passes.
	if err := CheckZDR(false, ZDRCapabilities{Backend: BackendSubscription}); err != nil {
		t.Fatalf("zdrRequired=false returned error: %v", err)
	}

	// All unverified / non-ZDR backends MUST fail closed with ZDR_UNAVAILABLE.
	denied := []struct {
		name string
		caps ZDRCapabilities
	}{
		{"subscription", ZDRCapabilities{Backend: BackendSubscription, ProviderZDR: true}},
		{"acp", ZDRCapabilities{Backend: BackendACP, ProviderZDR: true}},
		{"api-key unattested", ZDRCapabilities{Backend: BackendAPIKey}},
		{"vertex unattested", ZDRCapabilities{Backend: BackendVertex}},
		{"gateway unattested", ZDRCapabilities{Backend: BackendGateway, Endpoint: "https://openrouter.ai/api/v1"}},
		{"gateway empty endpoint", ZDRCapabilities{Backend: BackendGateway, Endpoint: "", GatewayEnforces: true}},
		{"gateway cleartext http", ZDRCapabilities{Backend: BackendGateway, Endpoint: "http://openrouter.ai/api/v1", GatewayEnforces: true}},
		{"unknown backend", ZDRCapabilities{Backend: ""}},
	}
	for _, tc := range denied {
		t.Run("deny_"+tc.name, func(t *testing.T) {
			err := CheckZDR(true, tc.caps)
			var ge *errs.Error
			if !errors.As(err, &ge) || ge.Reason != errs.ReasonZDRUnavailable {
				t.Fatalf("CheckZDR(%s) = %v, want ZDR_UNAVAILABLE", tc.name, err)
			}
		})
	}

	// Verified ZDR backends pass.
	if err := CheckZDR(true, ZDRCapabilities{Backend: BackendGateway, Endpoint: "https://openrouter.ai/api/v1", GatewayEnforces: true}); err != nil {
		t.Fatalf("enforced HTTPS gateway ZDR failed: %v", err)
	}
	if err := CheckZDR(true, ZDRCapabilities{Backend: BackendVertex, ProviderZDR: true}); err != nil {
		t.Fatalf("attested Vertex ZDR failed: %v", err)
	}
}
