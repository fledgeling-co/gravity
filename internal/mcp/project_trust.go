package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
)

// Opt-in project `.mcp.json` / `.gravity/mcp.json` trust registry (MCP-3).
//
// Checked-out repository MCP configs are NEVER auto-connected (fail-closed
// POL-1). Discovered project servers start in `pending approval` state. Explicit
// approvals and rejections persist in `$XDG_STATE_HOME/gravity/mcp-trust.json`
// (`0600`) keyed by `(canonical_repo_root, server_name, config_sha256)`. Any
// edit to command, args, URL, env, headers, transport, or OAuth metadata
// changes `config_sha256`, invalidating prior approval and failing closed with
// `MCP_PROJECT_UNAPPROVED`.

// TrustDecision records a user's explicit decision for a content-hashed project
// MCP server entry.
type TrustDecision string

const (
	TrustPending  TrustDecision = "pending"
	TrustApproved TrustDecision = "approved"
	TrustRejected TrustDecision = "rejected"
)

// TrustEntry is one persisted approval or rejection in mcp-trust.json.
type TrustEntry struct {
	RepoRoot     string        `json:"repo_root"`
	ServerName   string        `json:"server_name"`
	ConfigSHA256 string        `json:"config_sha256"`
	Decision     TrustDecision `json:"decision"`
	UpdatedAt    time.Time     `json:"updated_at"`
}

// TrustStore manages explicit approvals/rejections for project MCP servers.
type TrustStore struct {
	SchemaVersion int          `json:"schema_version"`
	Entries       []TrustEntry `json:"entries"`
	path          string
	now           func() time.Time
}

// ProjectServer is one MCP server discovered from a repository's `.mcp.json` or
// `.gravity/mcp.json` along with its content hash and source path.
type ProjectServer struct {
	Config       ServerConfig
	SourcePath   string
	ConfigSHA256 string
}

// StateDir returns Gravity's XDG state directory ($XDG_STATE_HOME/gravity or
// ~/.local/state/gravity) (CLI-8).
func StateDir() string {
	if x := os.Getenv("XDG_STATE_HOME"); x != "" {
		return filepath.Join(x, "gravity")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "gravity")
}

// DefaultTrustPath returns `$XDG_STATE_HOME/gravity/mcp-trust.json` (MCP-3).
func DefaultTrustPath() string {
	return filepath.Join(StateDir(), "mcp-trust.json")
}

// CanonicalRepoRoot resolves repoRoot to a cleaned absolute symlink-resolved
// path so trust entries match regardless of relative paths or symlink aliases.
func CanonicalRepoRoot(repoRoot string) string {
	if strings.TrimSpace(repoRoot) == "" {
		return ""
	}
	abs, err := filepath.Abs(repoRoot)
	if err != nil {
		return filepath.Clean(repoRoot)
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real
	}
	return filepath.Clean(abs)
}

// canonicalServerHashPayload captures every execution-relevant field of a
// ServerConfig. JSON marshaling in Go sorts map keys deterministically, so the
// resulting SHA-256 hex digest is stable and sensitive to any change in
// transport, command, args, URL, env, headers, or OAuth metadata.
type canonicalServerHashPayload struct {
	Name      string            `json:"name"`
	Transport Transport         `json:"transport"`
	Command   string            `json:"command"`
	Args      []string          `json:"args"`
	URL       string            `json:"url"`
	Env       map[string]string `json:"env"`
	Headers   map[string]string `json:"headers"`
	OAuth     *OAuthConfig      `json:"oauth"`
}

// ProjectConfigHash returns the full 64-character SHA-256 hex digest of all
// execution-relevant fields of s (MCP-3).
func ProjectConfigHash(s ServerConfig) string {
	payload := canonicalServerHashPayload{
		Name:      s.Name,
		Transport: s.Transport,
		Command:   s.Command,
		Args:      s.Args,
		URL:       s.URL,
		Env:       s.Env,
		Headers:   s.Headers,
		OAuth:     s.OAuth,
	}
	if payload.Args == nil {
		payload.Args = []string{}
	}
	if payload.Env == nil {
		payload.Env = map[string]string{}
	}
	if payload.Headers == nil {
		payload.Headers = map[string]string{}
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// LoadTrustStore reads mcp-trust.json from path; a missing file returns an
// empty store ready to persist.
func LoadTrustStore(path string) (*TrustStore, error) {
	st := &TrustStore{
		SchemaVersion: 1,
		path:          path,
		now:           time.Now,
	}
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return st, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, st); err != nil {
		return nil, fmt.Errorf("parse mcp trust store %s: %w", path, err)
	}
	if st.SchemaVersion > 1 {
		return nil, errs.New(errs.ReasonSchemaTooNew,
			fmt.Sprintf("mcp-trust.json schema version %d is newer than supported version 1", st.SchemaVersion),
			map[string]string{"schemaVersion": fmt.Sprintf("%d", st.SchemaVersion)})
	}
	if st.SchemaVersion == 0 {
		st.SchemaVersion = 1
	}
	st.path = path
	st.now = time.Now
	return st, nil
}

// Save writes the trust store atomically to disk with 0600 permissions inside a
// 0700 directory (MCP-3, CLI-8).
func (st *TrustStore) Save() error {
	if st.path == "" {
		return fmt.Errorf("mcp trust store has no path")
	}
	sort.Slice(st.Entries, func(i, j int) bool {
		if st.Entries[i].RepoRoot != st.Entries[j].RepoRoot {
			return st.Entries[i].RepoRoot < st.Entries[j].RepoRoot
		}
		return st.Entries[i].ServerName < st.Entries[j].ServerName
	})
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(st.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".mcp-trust-*.tmp")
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
	if err := os.Rename(tmpPath, st.path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// Decision returns the stored decision for (canonical_repo_root, server_name,
// config_sha256). If no entry exists OR the stored config_sha256 differs from
// configSHA256 (i.e. the repo config was modified), TrustPending is returned.
func (st *TrustStore) Decision(repoRoot, serverName, configSHA256 string) TrustDecision {
	if st == nil || repoRoot == "" || serverName == "" || configSHA256 == "" {
		return TrustPending
	}
	canon := CanonicalRepoRoot(repoRoot)
	for _, e := range st.Entries {
		if e.RepoRoot == canon && e.ServerName == serverName {
			if e.ConfigSHA256 != configSHA256 {
				return TrustPending
			}
			if e.Decision == TrustApproved || e.Decision == TrustRejected {
				return e.Decision
			}
			return TrustPending
		}
	}
	return TrustPending
}

// Approve records explicit approval for (canonical_repo_root, server_name,
// config_sha256) and persists the trust store.
func (st *TrustStore) Approve(repoRoot, serverName, configSHA256 string) error {
	return st.setDecision(repoRoot, serverName, configSHA256, TrustApproved)
}

// Reject records explicit rejection for (canonical_repo_root, server_name,
// config_sha256) and persists the trust store.
func (st *TrustStore) Reject(repoRoot, serverName, configSHA256 string) error {
	return st.setDecision(repoRoot, serverName, configSHA256, TrustRejected)
}

func (st *TrustStore) setDecision(repoRoot, serverName, configSHA256 string, decision TrustDecision) error {
	canon := CanonicalRepoRoot(repoRoot)
	if canon == "" || serverName == "" || configSHA256 == "" {
		return fmt.Errorf("repo root, server name, and config hash are required")
	}
	now := time.Now
	if st.now != nil {
		now = st.now
	}
	out := st.Entries[:0]
	for _, e := range st.Entries {
		if e.RepoRoot == canon && e.ServerName == serverName {
			continue
		}
		out = append(out, e)
	}
	st.Entries = append(out, TrustEntry{
		RepoRoot:     canon,
		ServerName:   serverName,
		ConfigSHA256: configSHA256,
		Decision:     decision,
		UpdatedAt:    now().UTC(),
	})
	return st.Save()
}

// ResetRepo removes all stored trust decisions for repoRoot and persists.
func (st *TrustStore) ResetRepo(repoRoot string) (int, error) {
	canon := CanonicalRepoRoot(repoRoot)
	removed := 0
	out := st.Entries[:0]
	for _, e := range st.Entries {
		if e.RepoRoot == canon {
			removed++
			continue
		}
		out = append(out, e)
	}
	st.Entries = out
	if err := st.Save(); err != nil {
		return removed, err
	}
	return removed, nil
}

// ResetAll removes every stored trust decision across all repositories.
func (st *TrustStore) ResetAll() (int, error) {
	removed := len(st.Entries)
	st.Entries = nil
	if err := st.Save(); err != nil {
		return removed, err
	}
	return removed, nil
}

// CheckProjectApproval fails closed with ReasonMCPProjectUnapproved unless s
// has an explicit approval in store matching (canonical_repo_root, s.Name,
// ProjectConfigHash(s)). Any edit to command, args, URL, env, headers, or OAuth
// invalidates prior approval and returns ReasonMCPProjectUnapproved (MCP-3).
func CheckProjectApproval(store *TrustStore, repoRoot string, s ServerConfig) error {
	canon := CanonicalRepoRoot(repoRoot)
	sha := ProjectConfigHash(s)
	dec := TrustPending
	if store != nil {
		dec = store.Decision(canon, s.Name, sha)
	}
	if dec == TrustApproved {
		return nil
	}
	return errs.New(errs.ReasonMCPProjectUnapproved,
		fmt.Sprintf("project MCP server %q is not approved for its current configuration", s.Name),
		map[string]string{
			"server":       s.Name,
			"repoRoot":     canon,
			"configSha256": sha,
			"decision":     string(dec),
		})
}

// DialProjectServer verifies explicit hash-matched approval before dialing a
// project-scoped MCP server (MCP-3). Unapproved or modified configs always fail
// closed with ReasonMCPProjectUnapproved without spawning or connecting.
func DialProjectServer(ctx context.Context, store *TrustStore, repoRoot string, s ServerConfig, baseEnv []string, opts DialOptions) (Client, error) {
	if err := CheckProjectApproval(store, repoRoot, s); err != nil {
		return nil, err
	}
	return DialServerWithOptions(ctx, s, baseEnv, opts)
}

// DiscoverProjectServers inspects `<repoRoot>/.mcp.json` and
// `<repoRoot>/.gravity/mcp.json` without connecting to any server (MCP-3).
// Symlinks escaping repoRoot are refused. When a server name appears in both
// files, `.gravity/mcp.json` takes precedence over `.mcp.json`.
func DiscoverProjectServers(repoRoot string) ([]ProjectServer, error) {
	if strings.TrimSpace(repoRoot) == "" {
		return nil, nil
	}
	canonRoot := CanonicalRepoRoot(repoRoot)
	candidates := []string{
		filepath.Join(canonRoot, ".mcp.json"),
		filepath.Join(canonRoot, ".gravity", "mcp.json"),
	}
	byName := map[string]ProjectServer{}
	for _, p := range candidates {
		data, ok, err := readContainedRepoFile(canonRoot, p)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		servers, err := ParseMCPConfigJSON(data)
		if err != nil {
			return nil, fmt.Errorf("parse project MCP config %s: %w", p, err)
		}
		for _, s := range servers {
			s.Scope = ScopeProject
			byName[s.Name] = ProjectServer{
				Config:       s,
				SourcePath:   p,
				ConfigSHA256: ProjectConfigHash(s),
			}
		}
	}
	out := make([]ProjectServer, 0, len(byName))
	for _, ps := range byName {
		out = append(out, ps)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Config.Name < out[j].Config.Name })
	return out, nil
}

// readContainedRepoFile reads target only if it exists and its symlink-resolved
// path stays strictly inside canonRoot.
func readContainedRepoFile(canonRoot, target string) ([]byte, bool, error) {
	info, err := os.Lstat(target)
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	real, err := filepath.EvalSymlinks(target)
	if err != nil {
		return nil, false, fmt.Errorf("resolve project MCP file %s: %w", target, err)
	}
	rel, err := filepath.Rel(canonRoot, real)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, false, errs.New(errs.ReasonPathOutsideWorkspace,
			fmt.Sprintf("project MCP config %s points outside repository root", target),
			map[string]string{"path": target})
	}
	if info.IsDir() {
		return nil, false, nil
	}
	if st, err := os.Stat(real); err == nil && st.IsDir() {
		return nil, false, nil
	}
	data, err := os.ReadFile(real)
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}

// ParseMCPConfigJSON parses both Gravity's `{"servers": [...]}` shape and the
// standard `{"mcpServers": {"name": {...}}}` shape used by `.mcp.json` and
// other MCP clients.
func ParseMCPConfigJSON(data []byte) ([]ServerConfig, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	var out []ServerConfig
	seen := map[string]int{}
	add := func(s ServerConfig) {
		if idx, exists := seen[s.Name]; exists {
			out[idx] = s
			return
		}
		seen[s.Name] = len(out)
		out = append(out, s)
	}

	if serversRaw, ok := raw["servers"]; ok && len(serversRaw) > 0 {
		var list []ServerConfig
		if err := json.Unmarshal(serversRaw, &list); err != nil {
			return nil, err
		}
		for _, s := range list {
			s = normalizeParsedServer(s)
			if s.Name != "" {
				add(s)
			}
		}
	}
	if mcpMapRaw, ok := raw["mcpServers"]; ok && len(mcpMapRaw) > 0 {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(mcpMapRaw, &m); err != nil {
			return nil, err
		}
		names := make([]string, 0, len(m))
		for name := range m {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			s, err := ParseServerEntryJSON(name, m[name])
			if err != nil {
				return nil, fmt.Errorf("server %q: %w", name, err)
			}
			add(s)
		}
	}
	return out, nil
}

// ParseServerEntryJSON parses a single MCP server JSON object (supporting both
// Gravity's ServerConfig schema and Claude/agy/MCP `command`/`url`/`serverUrl`/
// `httpUrl`/`type` aliases).
func ParseServerEntryJSON(name string, data []byte) (ServerConfig, error) {
	var wire struct {
		Name      string            `json:"name"`
		Transport string            `json:"transport"`
		Type      string            `json:"type"`
		Command   string            `json:"command"`
		Args      []string          `json:"args"`
		URL       string            `json:"url"`
		ServerURL string            `json:"serverUrl"`
		HTTPURL   string            `json:"httpUrl"`
		Env       map[string]string `json:"env"`
		Headers   map[string]string `json:"headers"`
		OAuth     *OAuthConfig      `json:"oauth"`
		Disabled  bool              `json:"disabled"`
		Scope     string            `json:"scope"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return ServerConfig{}, err
	}
	if name == "" {
		name = wire.Name
	}
	u := wire.URL
	if u == "" {
		u = wire.ServerURL
	}
	if u == "" {
		u = wire.HTTPURL
	}
	tr := Transport(strings.ToLower(strings.TrimSpace(wire.Transport)))
	if tr == "" {
		switch strings.ToLower(strings.TrimSpace(wire.Type)) {
		case "stdio":
			tr = Stdio
		case "http", "sse", "streamable-http", "streamablehttp":
			tr = HTTP
		}
	}
	s := ServerConfig{
		Name:      name,
		Transport: tr,
		Command:   wire.Command,
		Args:      wire.Args,
		URL:       u,
		Env:       wire.Env,
		Headers:   wire.Headers,
		OAuth:     wire.OAuth,
		Disabled:  wire.Disabled,
		Scope:     wire.Scope,
	}
	return normalizeParsedServer(s), nil
}

func normalizeParsedServer(s ServerConfig) ServerConfig {
	if s.Transport == "" {
		if s.Command != "" {
			s.Transport = Stdio
		} else if s.URL != "" {
			s.Transport = HTTP
		}
	}
	return s
}
