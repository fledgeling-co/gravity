package model

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
)

// Dynamic model catalog, near-miss slug auto-correction, /fast routing, and
// fail-closed /zdr Zero Data Retention enforcement (MODEL-14).

// CatalogEntry describes a discovered or statically known model.
type CatalogEntry struct {
	Model
	Provider        string // e.g. "gemini", "openrouter", "openai-compat", "static"
	ContextWindow   int
	MaxOutputTokens int
	SupportsZDR     bool
	FastTier        bool
	Source          string // "live" or "static"
}

// CatalogConfig configures live dynamic model discovery with cached static
// fallback.
type CatalogConfig struct {
	Endpoint          string        // base URL for Gemini API or OpenAI-compat gateway
	APIKey            string        // optional bearer/key header
	Backend           BackendKind   // BackendAPIKey, BackendGateway, etc.
	Client            *http.Client  // nil uses bounded 5s client
	TTL               time.Duration // cache TTL; default 5m
	Static            *Registry     // fallback registry; default NewRegistry()
	Now               func() time.Time
	AllowInsecureHTTP bool // false: non-loopback http:// rejected
}

const (
	defaultCatalogTTL     = 5 * time.Minute
	defaultCatalogTimeout = 5 * time.Second
	maxCatalogResponse    = 2 << 20 // 2 MiB
)

// Catalog fetches live models from the active backend/gateway, caches them for
// TTL, and merges/falls back cleanly to Gravity's static Registry.
type Catalog struct {
	cfg CatalogConfig

	mu        sync.RWMutex
	entries   []CatalogEntry
	fetchedAt time.Time
	fromLive  bool
}

// NewCatalog creates a Catalog backed by cfg.
func NewCatalog(cfg CatalogConfig) *Catalog {
	if cfg.Static == nil {
		cfg.Static = NewRegistry()
	}
	if cfg.TTL <= 0 {
		cfg.TTL = defaultCatalogTTL
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Catalog{cfg: cfg}
}

// List returns the active model catalog. When a fresh cached live catalog
// exists it is served from memory; otherwise List attempts a bounded live fetch
// and falls back to the static Registry while returning the fetch error so
// callers can surface an honest notice rather than silently masking failures.
func (c *Catalog) List(ctx context.Context) (entries []CatalogEntry, fromLive bool, fetchErr error) {
	now := c.cfg.Now()
	c.mu.RLock()
	if len(c.entries) > 0 && now.Sub(c.fetchedAt) < c.cfg.TTL {
		out := append([]CatalogEntry(nil), c.entries...)
		live := c.fromLive
		c.mu.RUnlock()
		return out, live, nil
	}
	c.mu.RUnlock()

	if strings.TrimSpace(c.cfg.Endpoint) == "" {
		static := staticCatalogEntries(c.cfg.Static)
		c.store(static, false, now)
		return static, false, nil
	}

	liveEntries, err := c.fetchLive(ctx)
	if err != nil {
		// Never cache a failed live fetch — keep subsequent calls able to
		// recover immediately and report the fetch error honestly.
		static := staticCatalogEntries(c.cfg.Static)
		return static, false, err
	}
	merged := mergeCatalogEntries(c.cfg.Static, liveEntries)
	c.store(merged, true, now)
	return merged, true, nil
}

// Invalidate clears the cached model list so the next List fetches live again.
func (c *Catalog) Invalidate() {
	c.mu.Lock()
	c.entries = nil
	c.fetchedAt = time.Time{}
	c.fromLive = false
	c.mu.Unlock()
}

func (c *Catalog) store(entries []CatalogEntry, fromLive bool, at time.Time) {
	c.mu.Lock()
	c.entries = append([]CatalogEntry(nil), entries...)
	c.fetchedAt = at
	c.fromLive = fromLive
	c.mu.Unlock()
}

func (c *Catalog) fetchLive(ctx context.Context) ([]CatalogEntry, error) {
	ep, err := validateCatalogURL(c.cfg.Endpoint, c.cfg.AllowInsecureHTTP)
	if err != nil {
		return nil, err
	}

	var fetchURL string
	isGemini := c.cfg.Backend == BackendAPIKey
	if isGemini {
		fetchURL = strings.TrimRight(ep, "/") + "/v1beta/models"
	} else {
		base := strings.TrimRight(ep, "/")
		if strings.HasSuffix(base, "/models") {
			fetchURL = base
		} else if strings.HasSuffix(base, "/v1") {
			fetchURL = base + "/models"
		} else {
			fetchURL = base + "/v1/models"
		}
	}

	client := c.cfg.Client
	if client == nil {
		client = &http.Client{Timeout: defaultCatalogTimeout, CheckRedirect: noRedirect}
	} else if client.CheckRedirect == nil {
		cp := *client
		cp.CheckRedirect = noRedirect
		client = &cp
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fetchURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	if c.cfg.APIKey != "" {
		if isGemini {
			req.Header.Set("x-goog-api-key", c.cfg.APIKey)
		} else {
			req.Header.Set("Authorization", "Bearer "+c.cfg.APIKey)
		}
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetch live model catalog: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCatalogResponse))
	if err != nil {
		return nil, fmt.Errorf("read live model catalog: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("model catalog returned HTTP %d: %q", resp.StatusCode, sanitizeForTerminal(string(data)))
	}

	if isGemini {
		return parseGeminiCatalog(data)
	}
	return parseOpenAICatalog(data, ep)
}

func parseGeminiCatalog(data []byte) ([]CatalogEntry, error) {
	var body struct {
		Models []struct {
			Name             string   `json:"name"`
			DisplayName      string   `json:"displayName"`
			Description      string   `json:"description"`
			InputTokenLimit  int      `json:"inputTokenLimit"`
			OutputTokenLimit int      `json:"outputTokenLimit"`
			Methods          []string `json:"supportedGenerationMethods"`
		} `json:"models"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return nil, fmt.Errorf("decode gemini model catalog: %w", err)
	}
	var out []CatalogEntry
	for _, m := range body.Models {
		id := strings.TrimPrefix(strings.TrimSpace(m.Name), "models/")
		if id == "" {
			continue
		}
		if len(m.Methods) > 0 && !containsString(m.Methods, "generateContent") && !containsString(m.Methods, "streamGenerateContent") {
			continue
		}
		desc := strings.TrimSpace(m.Description)
		if desc == "" {
			desc = strings.TrimSpace(m.DisplayName)
		}
		out = append(out, CatalogEntry{
			Model: Model{
				ID:          id,
				Description: desc,
			},
			Provider:        "gemini",
			ContextWindow:   m.InputTokenLimit,
			MaxOutputTokens: m.OutputTokenLimit,
			FastTier:        looksFastModelID(id),
			Source:          "live",
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func parseOpenAICatalog(data []byte, endpoint string) ([]CatalogEntry, error) {
	var body struct {
		Data []struct {
			ID            string `json:"id"`
			Name          string `json:"name"`
			Description   string `json:"description"`
			ContextLength int    `json:"context_length"`
			MaxOutput     int    `json:"max_completion_tokens"`
			OwnedBy       string `json:"owned_by"`
			TopProvider   *struct {
				ContextLength       int `json:"context_length"`
				MaxCompletionTokens int `json:"max_completion_tokens"`
			} `json:"top_provider"`
			ZDR bool `json:"zdr"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &body); err != nil {
		return nil, fmt.Errorf("decode openai-compat model catalog: %w", err)
	}
	provider := "openai-compat"
	if strings.Contains(strings.ToLower(endpoint), "openrouter.ai") {
		provider = "openrouter"
	}
	var out []CatalogEntry
	for _, m := range body.Data {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			continue
		}
		ctxWin := m.ContextLength
		maxOut := m.MaxOutput
		if m.TopProvider != nil {
			if ctxWin == 0 {
				ctxWin = m.TopProvider.ContextLength
			}
			if maxOut == 0 {
				maxOut = m.TopProvider.MaxCompletionTokens
			}
		}
		desc := strings.TrimSpace(m.Description)
		if desc == "" {
			desc = strings.TrimSpace(m.Name)
		}
		prov := provider
		if m.OwnedBy != "" && prov == "openai-compat" {
			prov = m.OwnedBy
		}
		out = append(out, CatalogEntry{
			Model: Model{
				ID:          id,
				Description: desc,
			},
			Provider:        prov,
			ContextWindow:   ctxWin,
			MaxOutputTokens: maxOut,
			SupportsZDR:     m.ZDR,
			FastTier:        looksFastModelID(id),
			Source:          "live",
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func staticCatalogEntries(reg *Registry) []CatalogEntry {
	if reg == nil {
		reg = NewRegistry()
	}
	models := reg.List()
	out := make([]CatalogEntry, 0, len(models))
	for _, m := range models {
		out = append(out, CatalogEntry{
			Model:    m,
			Provider: "static",
			FastTier: m.Role == "subagent" || looksFastModelID(m.ID),
			Source:   "static",
		})
	}
	return out
}

func mergeCatalogEntries(reg *Registry, live []CatalogEntry) []CatalogEntry {
	byID := make(map[string]CatalogEntry, len(live)+4)
	if reg != nil {
		for _, m := range reg.List() {
			byID[m.ID] = CatalogEntry{
				Model:    m,
				Provider: "static",
				FastTier: m.Role == "subagent" || looksFastModelID(m.ID),
				Source:   "static",
			}
		}
	}
	for _, e := range live {
		if existing, ok := byID[e.ID]; ok {
			// Preserve Gravity's pricing/thinking metadata while adopting live limits.
			if e.Description == "" {
				e.Description = existing.Description
			}
			if e.Role == "" {
				e.Role = existing.Role
			}
			if e.DefaultThinking == "" {
				e.DefaultThinking = existing.DefaultThinking
			}
			if len(e.Levels) == 0 {
				e.Levels = existing.Levels
			}
			if e.Price == (Price{}) {
				e.Price = existing.Price
			}
			e.FastTier = e.FastTier || existing.FastTier
		}
		byID[e.ID] = e
	}
	out := make([]CatalogEntry, 0, len(byID))
	for _, e := range byID {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func looksFastModelID(id string) bool {
	tokens := strings.FieldsFunc(strings.ToLower(id), func(r rune) bool {
		return r == '-' || r == '_' || r == '/' || r == '.' || r == ':'
	})
	for _, tok := range tokens {
		switch tok {
		case "hydrogen", "flash", "mini", "haiku", "fast", "nano", "lite":
			return true
		}
	}
	return false
}

// --- Near-miss slug auto-correction & suggestions (MODEL-14) ----------------

// SlugResolution describes how a user-supplied `--model` slug resolved against
// the known model catalog.
type SlugResolution struct {
	Requested     string
	Resolved      string
	Exact         bool
	AutoCorrected bool
	Suggestions   []string
	Notice        string
}

// ResolveModelSlug matches requested against known model IDs.
//
// Resolution order:
//  1. Exact match (or case-folded / "models/"-stripped canonical match).
//  2. Unique unambiguous short suffix (e.g. "argon" -> "gemini-4-argon").
//  3. Unique near-miss within Levenshtein distance threshold -> AutoCorrected=true
//     with an explicit Notice explaining the correction.
//  4. Ambiguous or farther near-misses -> Resolved="", Suggestions populated.
func ResolveModelSlug(requested string, known []string) SlugResolution {
	req := strings.TrimSpace(requested)
	res := SlugResolution{Requested: req}
	if req == "" || len(known) == 0 {
		return res
	}

	// Deduplicate and sort known IDs for deterministic suggestions.
	uniqMap := make(map[string]bool, len(known))
	uniq := make([]string, 0, len(known))
	for _, k := range known {
		k = strings.TrimSpace(k)
		if k != "" && !uniqMap[k] {
			uniqMap[k] = true
			uniq = append(uniq, k)
		}
	}
	sort.Strings(uniq)

	// 1. Exact match.
	if uniqMap[req] {
		res.Resolved = req
		res.Exact = true
		return res
	}

	stripped := strings.TrimPrefix(req, "models/")
	lowReq := strings.ToLower(stripped)

	// Case-insensitive or "models/"-stripped exact match.
	for _, k := range uniq {
		if strings.ToLower(k) == lowReq {
			res.Resolved = k
			if stripped == req && k == req {
				res.Exact = true
			} else {
				res.AutoCorrected = true
				res.Notice = fmt.Sprintf("model %q resolved to %q", req, k)
			}
			return res
		}
	}

	// 2. Separator-normalized match (e.g. gemini_4_argon -> gemini-4-argon) or
	// unique suffix match (e.g. "argon" -> "gemini-4-argon", "sonnet" -> "anthropic/claude-sonnet-4.6").
	normReq := normalizeSlugSeparators(lowReq)
	var sepMatches []string
	var suffixMatches []string
	for _, k := range uniq {
		lowK := strings.ToLower(k)
		if normalizeSlugSeparators(lowK) == normReq {
			sepMatches = append(sepMatches, k)
		}
		if strings.HasSuffix(lowK, "-"+lowReq) || strings.HasSuffix(lowK, "/"+lowReq) {
			suffixMatches = append(suffixMatches, k)
		}
	}
	if len(sepMatches) == 1 {
		res.Resolved = sepMatches[0]
		res.AutoCorrected = true
		res.Suggestions = sepMatches
		res.Notice = fmt.Sprintf("model %q auto-corrected to %q", req, sepMatches[0])
		return res
	}
	if len(suffixMatches) == 1 {
		res.Resolved = suffixMatches[0]
		res.AutoCorrected = true
		res.Suggestions = suffixMatches
		res.Notice = fmt.Sprintf("model %q auto-corrected to %q", req, suffixMatches[0])
		return res
	}

	// 3. Levenshtein near-miss scoring.
	type cand struct {
		id   string
		dist int
	}
	scored := make([]cand, 0, len(uniq))
	for _, k := range uniq {
		lowK := strings.ToLower(k)
		d := levenshtein(lowReq, lowK)
		// Also consider distance against the model name after provider "/" (e.g. "openai/gpt-4o").
		if idx := strings.LastIndexByte(lowK, '/'); idx >= 0 && !strings.Contains(lowReq, "/") {
			if sd := levenshtein(lowReq, lowK[idx+1:]); sd < d {
				d = sd
			}
		}
		scored = append(scored, cand{id: k, dist: d})
	}
	sort.Slice(scored, func(i, j int) bool {
		if scored[i].dist != scored[j].dist {
			return scored[i].dist < scored[j].dist
		}
		return scored[i].id < scored[j].id
	})

	autoMax := 1
	if len(lowReq) >= 6 {
		autoMax = 2
	}
	if len(lowReq) >= 14 {
		autoMax = 3
	}
	suggestMax := autoMax + 2

	for _, c := range scored {
		if c.dist <= suggestMax || strings.Contains(strings.ToLower(c.id), lowReq) {
			res.Suggestions = append(res.Suggestions, c.id)
			if len(res.Suggestions) == 3 {
				break
			}
		}
	}

	// Auto-correct only when there is a unique best candidate within autoMax.
	if len(scored) > 0 && scored[0].dist <= autoMax {
		unique := len(scored) == 1 || scored[0].dist < scored[1].dist
		if unique {
			res.Resolved = scored[0].id
			res.AutoCorrected = true
			res.Notice = fmt.Sprintf("model %q not found; auto-corrected to %q", req, scored[0].id)
			return res
		}
	}

	if len(res.Suggestions) > 0 {
		res.Notice = fmt.Sprintf("unknown model %q; did you mean %s?", req, strings.Join(res.Suggestions, ", "))
	} else {
		res.Notice = fmt.Sprintf("unknown model %q", req)
	}
	return res
}

func normalizeSlugSeparators(s string) string {
	r := strings.NewReplacer("_", "-", ".", "-", " ", "-")
	return r.Replace(s)
}

func levenshtein(a, b string) int {
	ra := []rune(a)
	rb := []rune(b)
	if len(ra) == 0 {
		return len(rb)
	}
	if len(rb) == 0 {
		return len(ra)
	}
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			del := prev[j] + 1
			ins := cur[j-1] + 1
			sub := prev[j-1] + cost
			m := del
			if ins < m {
				m = ins
			}
			if sub < m {
				m = sub
			}
			cur[j] = m
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}

// --- /fast routing helper (MODEL-14) ----------------------------------------

// SelectFastModel picks the low-latency fast-tier model from reg (preferring
// Role=="subagent" such as gemini-4-hydrogen, then any fast-tier model ID).
// Returns current unchanged if no fast tier is known or current is already fast.
func SelectFastModel(current string, reg *Registry) string {
	if looksFastModelID(current) {
		return current
	}
	if reg == nil {
		reg = NewRegistry()
	}
	models := reg.List()
	for _, m := range models {
		if m.Role == "subagent" {
			return m.ID
		}
	}
	for _, m := range models {
		if looksFastModelID(m.ID) {
			return m.ID
		}
	}
	return current
}

// ApplyFastRouting adjusts req for `/fast` low-latency routing (MODEL-14):
// lowers thinking effort to ThinkingLow and optionally switches to the fast
// model tier when switchModel is true. Returns the modified Request and a short
// human-readable status note.
func ApplyFastRouting(req Request, reg *Registry, enabled, switchModel bool) (Request, string) {
	if !enabled {
		return req, ""
	}
	origModel := req.Model
	origThink := req.Config.Thinking

	req.Config.Thinking = ThinkingLow
	if switchModel {
		if fastID := SelectFastModel(req.Model, reg); fastID != "" {
			req.Model = fastID
		}
	}
	if req.Model != origModel {
		return req, fmt.Sprintf("fast routing active: %s (thinking: low)", req.Model)
	}
	if req.Config.Thinking != origThink {
		return req, fmt.Sprintf("fast routing active: %s (thinking lowered to low)", req.Model)
	}
	return req, fmt.Sprintf("fast routing active: %s (thinking: low)", req.Model)
}

// --- /zdr Zero Data Retention guard (MODEL-14) ------------------------------

// ZDRCapabilities describes the active backend's ZDR guarantees.
type ZDRCapabilities struct {
	Backend         BackendKind
	Endpoint        string // gateway/API base URL (if any)
	ProviderZDR     bool   // true only when the provider/account has a verified ZDR contract
	GatewayEnforces bool   // true when the gateway transport sends ZDR routing enforcement (e.g. OpenRouter provider.zdr=true)
}

// CheckZDR enforces Zero Data Retention routing (MODEL-14). When zdrRequired is
// true and the active backend/endpoint cannot guarantee ZDR, CheckZDR fails
// closed with AIP-193 ZDR_UNAVAILABLE — never silently downgrading.
func CheckZDR(zdrRequired bool, caps ZDRCapabilities) *errs.Error {
	if !zdrRequired {
		return nil
	}
	meta := map[string]string{
		"backend": string(caps.Backend),
	}
	if caps.Endpoint != "" {
		meta["endpoint"] = caps.Endpoint
	}

	switch caps.Backend {
	case BackendSubscription, BackendACP:
		return errs.New(
			errs.ReasonZDRUnavailable,
			fmt.Sprintf("backend %q cannot guarantee Zero Data Retention", caps.Backend),
			meta,
		)
	case BackendGateway:
		if !caps.GatewayEnforces && !caps.ProviderZDR {
			return errs.New(
				errs.ReasonZDRUnavailable,
				"gateway backend does not enforce Zero Data Retention for this request",
				meta,
			)
		}
		if strings.TrimSpace(caps.Endpoint) == "" {
			return errs.New(
				errs.ReasonZDRUnavailable,
				"gateway endpoint must be explicitly configured with HTTPS (or loopback) when Zero Data Retention is required",
				meta,
			)
		}
		if _, err := validateCatalogURL(caps.Endpoint, false); err != nil {
			return errs.New(
				errs.ReasonZDRUnavailable,
				"gateway endpoint must use HTTPS (or loopback) when Zero Data Retention is required",
				meta,
			).Wrap(err)
		}
		return nil
	case BackendVertex, BackendAPIKey:
		if !caps.ProviderZDR {
			return errs.New(
				errs.ReasonZDRUnavailable,
				fmt.Sprintf("backend %q has no verified Zero Data Retention guarantee", caps.Backend),
				meta,
			)
		}
		return nil
	default:
		return errs.New(
			errs.ReasonZDRUnavailable,
			"active model backend cannot guarantee Zero Data Retention",
			meta,
		)
	}
}

func validateCatalogURL(raw string, allowInsecureHTTP bool) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("invalid endpoint URL %q", raw)
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return u.String(), nil
	case "http":
		if allowInsecureHTTP || isLoopbackHost(u.Hostname()) {
			return u.String(), nil
		}
		return "", fmt.Errorf("refusing cleartext HTTP endpoint %q (use HTTPS or loopback)", raw)
	default:
		return "", fmt.Errorf("unsupported URL scheme %q (use https)", u.Scheme)
	}
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func containsString(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}
