package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/keyring"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/sandbox"
)

// KeyringSecretService is the dedicated OS keyring service name for MCP
// `keyring:<entry>` header and stdio env secret references (SEC-1). It is
// structurally separate from keyring.Service ("dev.gravity.cli"), preventing
// any plugin, project, or user MCP config from reading Gravity's own Gemini
// API key, Google OAuth subscription tokens, or cross-server mcp-oauth:* entries.
const KeyringSecretService = "dev.gravity.cli.mcp"

// MCP server configuration (§15.1, EXT-1, MCP-1). Servers are declared in a
// JSON file so `gty mcp` manages them and a run connects to them. No secret is
// stored here — HTTP auth header values MUST be `${ENV_VAR}` or
// `keyring:<entry>` references (optionally preceded by Bearer/Basic/Token),
// never literal tokens (SEC-1, CFG-5).

// Server scopes (MCP-1).
const (
	ScopeUser    = "user"
	ScopeProject = "project"
	ScopePlugin  = "plugin"
)

// ErrServerDisabled is returned when attempting to dial a disabled server (MCP-1).
var ErrServerDisabled = errors.New("mcp: server is disabled")

// OAuthConfig holds non-secret OAuth 2.1 PKCE metadata for a remote HTTP MCP
// server (MCP-1, MCP-2). Tokens and any dynamically registered client secret
// are stored exclusively in the OS keyring, never in mcp.json (SEC-1).
type OAuthConfig struct {
	Issuer              string   `json:"issuer,omitempty"`
	AuthorizationURL    string   `json:"authorization_url,omitempty"`
	TokenURL            string   `json:"token_url,omitempty"`
	RegistrationURL     string   `json:"registration_url,omitempty"`
	ClientID            string   `json:"client_id,omitempty"`
	Scopes              []string `json:"scopes,omitempty"`
	KeyringAccount      string   `json:"keyring_account,omitempty"`
	DynamicRegistration bool     `json:"dynamic_registration,omitempty"`
}

// ServerConfig is one configured MCP server (EXT-1, MCP-1).
type ServerConfig struct {
	Name      string            `json:"name"`
	Transport Transport         `json:"transport"`         // "stdio" or "http"
	Command   string            `json:"command,omitempty"` // stdio
	Args      []string          `json:"args,omitempty"`    // stdio
	URL       string            `json:"url,omitempty"`     // http
	Env       map[string]string `json:"env,omitempty"`     // stdio env (names→values; no secrets)
	Headers   map[string]string `json:"headers,omitempty"` // http headers (${ENV_VAR} or keyring:<entry> only)
	OAuth     *OAuthConfig      `json:"oauth,omitempty"`   // http OAuth 2.1 PKCE metadata
	Disabled  bool              `json:"disabled,omitempty"`
	Scope     string            `json:"scope,omitempty"` // "user", "project", or "plugin"
}

// Config is the set of configured servers.
type Config struct {
	Servers []ServerConfig `json:"servers"`
}

var (
	headerNameRe     = regexp.MustCompile(`^[!#$%&'*+\-.^_` + "`" + `|~0-9A-Za-z]+$`)
	envRefRe         = regexp.MustCompile(`^\$\{([A-Za-z_][A-Za-z0-9_]*)\}$`)
	keyringAccountRe = regexp.MustCompile(`^[A-Za-z0-9._:@/\-]+$`)
	keyringRefRe     = regexp.MustCompile(`^keyring:([A-Za-z0-9._:@/\-]+)$`)
	authHeaderRe     = regexp.MustCompile(`(?i)^(Bearer|Basic|Token)\s+(\$\{[A-Za-z_][A-Za-z0-9_]*\}|keyring:[A-Za-z0-9._:@/\-]+)$`)
)

// validateKeyringSecretAccount enforces that a `keyring:<entry>` reference
// cannot target reserved Gravity or MCP OAuth keyring namespaces (SEC-1).
func validateKeyringSecretAccount(account string) error {
	if account == "" || !keyringAccountRe.MatchString(account) || hasControlRune(account) {
		return errs.New(errs.ReasonInvalidConfigValue,
			"invalid MCP keyring secret account name", nil)
	}
	lower := strings.ToLower(account)
	if lower == "gemini-api-key" ||
		strings.HasPrefix(lower, "mcp-oauth:") ||
		strings.HasPrefix(lower, "mcp-oauth-client:") {
		return errs.New(errs.ReasonInvalidConfigValue,
			fmt.Sprintf("MCP keyring reference %q targets a reserved credential namespace", sanitizeMeta(account)),
			map[string]string{"account": sanitizeMeta(account)})
	}
	return nil
}

// IsSecretRef reports whether val is strictly an anchored `${ENV_VAR}` or
// `keyring:<entry>` secret reference (with no surrounding literal text or
// reserved Gravity credential account).
func IsSecretRef(val string) bool {
	trimmed := strings.TrimSpace(val)
	if envRefRe.MatchString(trimmed) {
		return true
	}
	if m := keyringRefRe.FindStringSubmatch(trimmed); len(m) == 2 {
		return validateKeyringSecretAccount(m[1]) == nil
	}
	return false
}

// ValidateHeaderName verifies that name is a legal HTTP header field name
// without control characters or whitespace.
func ValidateHeaderName(name string) error {
	if !headerNameRe.MatchString(name) {
		return errs.New(errs.ReasonInvalidConfigValue,
			fmt.Sprintf("invalid MCP header name %q", name),
			map[string]string{"header": sanitizeMeta(name)})
	}
	return nil
}

// ValidateHeaderValue enforces SEC-1 / CFG-5 / MCP-1: header values persisted
// in ServerConfig MUST be `${ENV_VAR}` or `keyring:<entry>` references
// (optionally prefixed with Bearer, Basic, or Token). Any literal value or
// token is refused with ReasonSecretInConfig without echoing the value.
func ValidateHeaderValue(name, val string) error {
	if strings.ContainsAny(val, "\r\n\x00") {
		return errs.New(errs.ReasonInvalidConfigValue,
			fmt.Sprintf("MCP header %q contains unsupported control characters", name),
			map[string]string{"header": sanitizeMeta(name)})
	}
	trimmed := strings.TrimSpace(val)
	if envRefRe.MatchString(trimmed) {
		return nil
	}
	if m := keyringRefRe.FindStringSubmatch(trimmed); len(m) == 2 {
		return validateKeyringSecretAccount(m[1])
	}
	if m := authHeaderRe.FindStringSubmatch(trimmed); len(m) == 3 {
		if km := keyringRefRe.FindStringSubmatch(m[2]); len(km) == 2 {
			return validateKeyringSecretAccount(km[1])
		}
		return nil
	}
	return errs.New(errs.ReasonSecretInConfig,
		fmt.Sprintf("MCP header %q must use ${ENV_VAR} or keyring:<entry> reference; literal values are forbidden", name),
		map[string]string{"header": sanitizeMeta(name)})
}

// ValidateHeaders checks every key and value in headers against SEC-1 / MCP-1.
func ValidateHeaders(headers map[string]string) error {
	keys := make([]string, 0, len(headers))
	for k := range headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if err := ValidateHeaderName(k); err != nil {
			return err
		}
		if err := ValidateHeaderValue(k, headers[k]); err != nil {
			return err
		}
	}
	return nil
}

// ValidateServerConfig validates a ServerConfig's transport, scope, headers,
// OAuth metadata, and secret hygiene (EXT-1, SEC-1, CFG-5, MCP-1).
func ValidateServerConfig(s ServerConfig) error {
	if strings.TrimSpace(s.Name) == "" {
		return errs.New(errs.ReasonInvalidConfigValue, "MCP server name must not be empty", nil)
	}
	if strings.ContainsAny(s.Name, "\r\n\t\x00/\\") || hasControlRune(s.Name) || s.Name == "." || s.Name == ".." {
		return errs.New(errs.ReasonInvalidConfigValue,
			fmt.Sprintf("MCP server name %q contains invalid characters", sanitizeMeta(s.Name)),
			map[string]string{"server": sanitizeMeta(s.Name)})
	}
	switch s.Scope {
	case "", ScopeUser, ScopeProject, ScopePlugin:
	default:
		return errs.New(errs.ReasonInvalidConfigValue,
			fmt.Sprintf("unknown MCP scope %q (use user, project, or plugin)", s.Scope),
			map[string]string{"server": s.Name, "scope": s.Scope})
	}
	switch s.Transport {
	case Stdio:
		if strings.TrimSpace(s.Command) == "" {
			return fmt.Errorf("a stdio MCP server needs a command")
		}
		if s.OAuth != nil {
			return errs.New(errs.ReasonInvalidConfigValue,
				fmt.Sprintf("stdio MCP server %q cannot use OAuth (OAuth is for http servers)", s.Name),
				map[string]string{"server": s.Name})
		}
	case HTTP:
		if strings.TrimSpace(s.URL) == "" {
			return fmt.Errorf("an http MCP server needs a url")
		}
		u, err := url.Parse(s.URL)
		if err != nil || u.Host == "" || (u.Scheme != "https" && !isLoopbackHTTP(u)) {
			return errs.New(errs.ReasonInvalidConfigValue,
				fmt.Sprintf("http MCP server %q must use https (or loopback http)", s.Name),
				map[string]string{"server": s.Name})
		}
		if u.User != nil {
			return errs.New(errs.ReasonSecretInConfig,
				fmt.Sprintf("http MCP server %q URL must not embed credentials; use ${ENV_VAR} or keyring:<entry> headers", s.Name),
				map[string]string{"server": s.Name})
		}
		if redact.Matches(s.URL) {
			return errs.New(errs.ReasonSecretInConfig,
				fmt.Sprintf("http MCP server %q URL appears to contain a secret", s.Name),
				map[string]string{"server": s.Name})
		}
	default:
		return fmt.Errorf("unknown transport %q (use stdio or http)", s.Transport)
	}
	if err := ValidateHeaders(s.Headers); err != nil {
		return err
	}
	for k, v := range s.Env {
		if strings.TrimSpace(k) == "" || strings.ContainsAny(k, "=\r\n\x00") {
			return errs.New(errs.ReasonInvalidConfigValue,
				fmt.Sprintf("invalid env variable name %q on server %q", sanitizeMeta(k), s.Name),
				map[string]string{"server": s.Name})
		}
		trimmed := strings.TrimSpace(v)
		if m := keyringRefRe.FindStringSubmatch(trimmed); len(m) == 2 {
			if err := validateKeyringSecretAccount(m[1]); err != nil {
				return err
			}
			continue
		}
		if envRefRe.MatchString(trimmed) {
			continue
		}
		if redact.Matches(v) || (trimmed != "" && LooksLikeSecretEnvKey(k)) {
			return errs.New(errs.ReasonSecretInConfig,
				fmt.Sprintf("env variable %q on server %q looks like a secret and must not be stored in mcp.json; use ${ENV_VAR} or keyring:<entry>", k, s.Name),
				map[string]string{"server": s.Name, "key": k})
		}
	}
	for _, a := range s.Args {
		if redact.Matches(a) {
			return errs.New(errs.ReasonSecretInConfig,
				fmt.Sprintf("arguments for server %q appear to contain a secret and must not be stored in mcp.json", s.Name),
				map[string]string{"server": s.Name})
		}
	}
	if s.OAuth != nil {
		if err := validateOAuthConfig(s.Name, s.Scope, s.URL, s.OAuth); err != nil {
			return err
		}
	}
	return nil
}

func validateOAuthConfig(serverName, scope, serverURL string, oc *OAuthConfig) error {
	allowLoopback := isLoopbackURL(serverURL)
	for _, pair := range []struct {
		field string
		val   string
	}{
		{"issuer", oc.Issuer},
		{"authorizationUrl", oc.AuthorizationURL},
		{"tokenUrl", oc.TokenURL},
		{"registrationUrl", oc.RegistrationURL},
	} {
		if pair.val == "" {
			continue
		}
		u, err := url.Parse(pair.val)
		if err != nil || u.Host == "" || (u.Scheme != "https" && !(allowLoopback && isLoopbackHTTP(u))) {
			return errs.New(errs.ReasonInvalidConfigValue,
				fmt.Sprintf("OAuth %s for server %q must be an https URL (or loopback http for loopback servers)", pair.field, serverName),
				map[string]string{"server": serverName, "field": pair.field})
		}
		if !allowLoopback && isLoopbackOrLinkLocalHost(u.Hostname()) {
			return errs.New(errs.ReasonInvalidConfigValue,
				fmt.Sprintf("OAuth %s for remote server %q cannot target loopback or link-local addresses", pair.field, serverName),
				map[string]string{"server": serverName, "field": pair.field})
		}
		if u.User != nil || redact.Matches(pair.val) {
			return errs.New(errs.ReasonSecretInConfig,
				fmt.Sprintf("OAuth %s for server %q must not contain credentials", pair.field, serverName),
				map[string]string{"server": serverName, "field": pair.field})
		}
	}
	if redact.Matches(oc.ClientID) {
		return errs.New(errs.ReasonSecretInConfig,
			fmt.Sprintf("OAuth client_id for server %q looks like a secret", serverName),
			map[string]string{"server": serverName})
	}
	if acct := strings.TrimSpace(oc.KeyringAccount); acct != "" {
		if scope == ScopeProject || scope == ScopePlugin {
			return errs.New(errs.ReasonInvalidConfigValue,
				fmt.Sprintf("OAuth keyring_account override is not allowed on %s-scoped server %q", scope, serverName),
				map[string]string{"server": serverName})
		}
		if !isValidOAuthKeyringAccount(acct) {
			return errs.New(errs.ReasonInvalidConfigValue,
				fmt.Sprintf("OAuth keyring_account for server %q must use the mcp-oauth: namespace", serverName),
				map[string]string{"server": serverName})
		}
	}
	return nil
}

func isValidOAuthKeyringAccount(acct string) bool {
	if acct == "" || strings.ContainsAny(acct, "\r\n\x00") || hasControlRune(acct) {
		return false
	}
	if !strings.HasPrefix(acct, "mcp-oauth:") || len(acct) <= len("mcp-oauth:") {
		return false
	}
	return keyringAccountRe.MatchString(acct)
}

func isLoopbackHost(h string) bool {
	h = strings.ToLower(strings.TrimSpace(h))
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func isLoopbackOrLinkLocalHost(h string) bool {
	if isLoopbackHost(h) {
		return true
	}
	if ip := net.ParseIP(strings.TrimSpace(h)); ip != nil {
		return ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified()
	}
	return false
}

func isPrivateOrLocalHost(h string) bool {
	if isLoopbackOrLinkLocalHost(h) {
		return true
	}
	if ip := net.ParseIP(strings.TrimSpace(h)); ip != nil {
		return ip.IsPrivate()
	}
	return false
}

func isLoopbackURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return false
	}
	return isLoopbackHost(u.Hostname())
}

func isLoopbackHTTP(u *url.URL) bool {
	if u == nil || u.Scheme != "http" {
		return false
	}
	return isLoopbackHost(u.Hostname())
}

func hasControlRune(s string) bool {
	for _, r := range s {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			return true
		}
	}
	return false
}

func sanitizeMeta(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 0x20 && (r < 0x7f || r > 0x9f) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ResolveHeaders expands `${ENV_VAR}` and `keyring:<entry>` references in
// headers at dial time without mutating or persisting the resolved secrets
// (MCP-1, SEC-1). Every header is re-validated first so a hand-edited file
// cannot sneak literal credentials past config-write checks.
func ResolveHeaders(ctx context.Context, headers map[string]string, baseEnv []string, kr keyring.Keyring) (map[string]string, error) {
	if len(headers) == 0 {
		return nil, nil
	}
	if err := ValidateHeaders(headers); err != nil {
		return nil, err
	}
	envMap := parseEnvSlice(baseEnv)
	resolved := make(map[string]string, len(headers))
	keys := make([]string, 0, len(headers))
	for k := range headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		raw := strings.TrimSpace(headers[k])
		prefix := ""
		ref := raw
		if m := authHeaderRe.FindStringSubmatch(raw); len(m) == 3 {
			prefix = m[1] + " "
			ref = m[2]
		}
		val, err := resolveSecretRef(ctx, ref, envMap, baseEnv != nil, &kr)
		if err != nil {
			return nil, fmt.Errorf("resolve header %q: %w", k, err)
		}
		if strings.ContainsAny(val, "\r\n\x00") {
			return nil, fmt.Errorf("resolved value for header %q contains unsupported control characters", k)
		}
		resolved[k] = prefix + val
	}
	return resolved, nil
}

func resolveEnvRefs(ctx context.Context, envCfg map[string]string, baseEnv []string, kr keyring.Keyring) (map[string]string, error) {
	if len(envCfg) == 0 {
		return nil, nil
	}
	envMap := parseEnvSlice(baseEnv)
	out := make(map[string]string, len(envCfg))
	keys := make([]string, 0, len(envCfg))
	for k := range envCfg {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := envCfg[k]
		if envRefRe.MatchString(v) || keyringRefRe.MatchString(v) {
			resolved, err := resolveSecretRef(ctx, v, envMap, baseEnv != nil, &kr)
			if err != nil {
				return nil, fmt.Errorf("resolve env %q: %w", k, err)
			}
			out[k] = resolved
			continue
		}
		out[k] = v
	}
	return out, nil
}

func resolveSecretRef(ctx context.Context, ref string, envMap map[string]string, useEnvMap bool, kr *keyring.Keyring) (string, error) {
	if m := envRefRe.FindStringSubmatch(ref); len(m) == 2 {
		name := m[1]
		var val string
		var ok bool
		if useEnvMap {
			val, ok = envMap[name]
		} else {
			val, ok = os.LookupEnv(name)
		}
		if !ok || val == "" {
			return "", fmt.Errorf("environment variable %s is not set", name)
		}
		return val, nil
	}
	if m := keyringRefRe.FindStringSubmatch(ref); len(m) == 2 {
		account := m[1]
		if err := validateKeyringSecretAccount(account); err != nil {
			return "", err
		}
		if *kr == nil {
			osKR, err := keyring.OS()
			if err != nil {
				return "", fmt.Errorf("OS keyring unavailable for %q: %w", ref, err)
			}
			*kr = osKR
		}
		val, err := (*kr).Get(ctx, KeyringSecretService, account)
		if err != nil {
			return "", fmt.Errorf("keyring lookup %q failed: %w", account, err)
		}
		if val == "" {
			return "", fmt.Errorf("keyring entry %q is empty", account)
		}
		return val, nil
	}
	return "", errs.New(errs.ReasonSecretInConfig,
		"reference must be ${ENV_VAR} or keyring:<entry>", nil)
}

func parseEnvSlice(env []string) map[string]string {
	m := make(map[string]string, len(env))
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			m[k] = v
		}
	}
	return m
}

// LoadConfig reads the MCP config at path; a missing file is an empty config.
// Supports both Gravity's `{"servers":[...]}` format and standard
// `{"mcpServers":{...}}` plugin/client configs.
func LoadConfig(path string) (*Config, error) {
	c := &Config{}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	servers, err := ParseMCPConfigJSON(data)
	if err != nil {
		return nil, err
	}
	c.Servers = servers
	return c, nil
}

// Save writes the config to path atomically (0600), validating every server
// first so a literal secret can never be persisted (SEC-1, MCP-1).
func (c *Config) Save(path string) error {
	for _, s := range c.Servers {
		if err := ValidateServerConfig(s); err != nil {
			return err
		}
	}
	sort.Slice(c.Servers, func(i, j int) bool { return c.Servers[i].Name < c.Servers[j].Name })
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".mcp-config-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// AddServer adds or replaces a server after full validation (EXT-1, SEC-1, MCP-1).
func (c *Config) AddServer(s ServerConfig) error {
	if err := ValidateServerConfig(s); err != nil {
		return err
	}
	out := c.Servers[:0]
	for _, e := range c.Servers {
		if e.Name != s.Name {
			out = append(out, e)
		}
	}
	c.Servers = append(out, s)
	return nil
}

// RemoveServer removes a server by name, reporting whether it existed.
func (c *Config) RemoveServer(name string) bool {
	out := c.Servers[:0]
	found := false
	for _, e := range c.Servers {
		if e.Name == name {
			found = true
			continue
		}
		out = append(out, e)
	}
	c.Servers = out
	return found
}

// GetServer returns a copy of the named server if configured.
func (c *Config) GetServer(name string) (ServerConfig, bool) {
	if c == nil {
		return ServerConfig{}, false
	}
	for _, e := range c.Servers {
		if e.Name == name {
			return e, true
		}
	}
	return ServerConfig{}, false
}

// SetDisabled sets the Disabled flag on the named server, reporting whether it existed.
func (c *Config) SetDisabled(name string, disabled bool) bool {
	if c == nil {
		return false
	}
	for i := range c.Servers {
		if c.Servers[i].Name == name {
			c.Servers[i].Disabled = disabled
			return true
		}
	}
	return false
}

// EnabledServers returns all servers whose Disabled flag is false.
func (c *Config) EnabledServers() []ServerConfig {
	if c == nil {
		return nil
	}
	out := make([]ServerConfig, 0, len(c.Servers))
	for _, s := range c.Servers {
		if !s.Disabled {
			out = append(out, s)
		}
	}
	return out
}

// SandboxOptions configures OS sandboxing for spawned stdio MCP servers (SBX-6).
type SandboxOptions struct {
	Enforce   bool
	Outcome   sandbox.Outcome
	Workspace string
	Home      string
	Network   sandbox.NetworkPolicy
}

// DialOptions configures dialing an MCP server with sandbox enforcement,
// keyring-backed header/OAuth resolution, and an optional HTTP client.
type DialOptions struct {
	Sandbox    SandboxOptions
	Keyring    keyring.Keyring
	HTTPClient *http.Client
}

// filteredStdioEnv removes Gravity's own API keys from the inherited ambient
// environment before passing it to a stdio MCP child; a server only receives
// those keys if explicitly configured in s.Env.
func filteredStdioEnv(baseEnv []string, overrides map[string]string) []string {
	blocked := map[string]bool{
		"GEMINI_API_KEY":     true,
		"GOOGLE_API_KEY":     true,
		"AI_GATEWAY_API_KEY": true,
	}
	env := make([]string, 0, len(baseEnv)+len(overrides))
	for _, kv := range baseEnv {
		if k, _, ok := strings.Cut(kv, "="); ok && blocked[k] {
			continue
		}
		env = append(env, kv)
	}
	keys := make([]string, 0, len(overrides))
	for k := range overrides {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		env = append(env, k+"="+overrides[k])
	}
	return env
}

// DialServer connects to a configured server without extra OS sandbox options.
func DialServer(ctx context.Context, s ServerConfig, baseEnv []string) (Client, error) {
	return DialServerSandboxed(ctx, s, baseEnv, SandboxOptions{})
}

// DialServerSandboxed connects to a configured server: disabled servers are
// refused (MCP-1), stdio spawns inside the active OS sandbox when opts.Enforce
// is true (SBX-6), and HTTP resolves secret-safe headers and OAuth tokens at
// dial time without persisting secrets.
func DialServerSandboxed(ctx context.Context, s ServerConfig, baseEnv []string, opts SandboxOptions) (Client, error) {
	return DialServerWithOptions(ctx, s, baseEnv, DialOptions{Sandbox: opts})
}

// DialServerWithOptions connects to a configured server with explicit sandbox,
// keyring, and HTTP client options.
func DialServerWithOptions(ctx context.Context, s ServerConfig, baseEnv []string, opts DialOptions) (Client, error) {
	if s.Disabled {
		return nil, fmt.Errorf("%w: %s", ErrServerDisabled, s.Name)
	}
	if err := ValidateServerConfig(s); err != nil {
		return nil, err
	}
	switch s.Transport {
	case HTTP:
		resolvedHeaders, err := ResolveHeaders(ctx, s.Headers, baseEnv, opts.Keyring)
		if err != nil {
			return nil, err
		}
		if !hasAuthHeader(resolvedHeaders) {
			if s.OAuth != nil {
				tok, err := LoadValidOAuthToken(ctx, opts.Keyring, opts.HTTPClient, s)
				if err != nil {
					return nil, err
				}
				hdrVal, err := formatOAuthAuthorizationHeader(s.Name, tok)
				if err != nil {
					return nil, err
				}
				if resolvedHeaders == nil {
					resolvedHeaders = map[string]string{}
				}
				resolvedHeaders["Authorization"] = hdrVal
			} else if opts.Keyring != nil {
				// Support `gty mcp add --http` + `gty mcp login` where s.OAuth is nil
				// in mcp.json: LoadValidOAuthToken strictly enforces canonical
				// ResourceURL/origin + ServerScope binding and scope-isolated keyring
				// accounts, so name-colliding plugin/project servers or URL changes
				// can never inherit another server's token.
				if tok, err := LoadValidOAuthToken(ctx, opts.Keyring, opts.HTTPClient, s); err == nil {
					hdrVal, herr := formatOAuthAuthorizationHeader(s.Name, tok)
					if herr != nil {
						return nil, herr
					}
					if resolvedHeaders == nil {
						resolvedHeaders = map[string]string{}
					}
					resolvedHeaders["Authorization"] = hdrVal
				}
			}
		}
		return DialHTTPWithHeaders(s.URL, resolvedHeaders, opts.HTTPClient), nil
	case Stdio:
		overrides, err := resolveEnvRefs(ctx, s.Env, baseEnv, opts.Keyring)
		if err != nil {
			return nil, err
		}
		env := filteredStdioEnv(baseEnv, overrides)
		cmd, args := s.Command, s.Args
		if opts.Sandbox.Enforce {
			if !opts.Sandbox.Outcome.MCPAllowed() {
				return nil, errs.New(errs.ReasonSandboxUnavailable,
					fmt.Sprintf("stdio MCP server %q refused: no sandbox available (SBX-6)", s.Name),
					map[string]string{"server": s.Name})
			}
			argv := append([]string{s.Command}, s.Args...)
			wrapped, inProcessLandlock, err := sandbox.WrapCommand(opts.Sandbox.Outcome.State, opts.Sandbox.Workspace, opts.Sandbox.Home, opts.Sandbox.Network, argv)
			if err != nil {
				return nil, errs.New(errs.ReasonSandboxUnavailable,
					fmt.Sprintf("sandbox stdio MCP server %q failed (SBX-6)", s.Name),
					map[string]string{"server": s.Name}).Wrap(err)
			}
			if inProcessLandlock {
				return nil, errs.New(errs.ReasonSandboxUnavailable,
					fmt.Sprintf("stdio MCP server %q refused: in-process Landlock sandbox (StatePartial) is not implemented on this build; refusing to run unwrapped (SBX-6)", s.Name),
					map[string]string{"server": s.Name})
			}
			cmd, args = wrapped[0], wrapped[1:]
		}
		return DialStdio(ctx, cmd, args, env)
	default:
		return nil, fmt.Errorf("unknown transport %q", s.Transport)
	}
}

func hasAuthHeader(headers map[string]string) bool {
	for k := range headers {
		if strings.EqualFold(k, "Authorization") {
			return true
		}
	}
	return false
}
