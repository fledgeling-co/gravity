package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/fledgeling-co/gravity/internal/config"
	"github.com/fledgeling-co/gravity/internal/keyring"
	"github.com/fledgeling-co/gravity/internal/mcp"
	"github.com/fledgeling-co/gravity/internal/plugins"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/tui"
)

// Compile-time guarantee that mcpManager satisfies the frozen Phase 0 contract.
var _ tui.MCPManager = (*mcpManager)(nil)

// mcpManager implements tui.MCPManager to drive the interactive `/mcp` Bubble
// Tea modal over user config, installed plugin MCPs, content-hashed project
// trust store, live health probing, and OAuth 2.1 PKCE login (MCP-1..4).
type mcpManager struct {
	cwd           string
	userCfgPath   string
	trustPath     string
	manifestDir   string
	probeTimeout  time.Duration
	baseEnvFn     func() []string
	sandboxOptsFn func(cwd string) mcp.SandboxOptions
	keyringFn     func() (keyring.Keyring, error)
	openBrowserFn func(url string) error
	httpClient    *http.Client
	pluginStoreFn func() (*plugins.Store, error)

	mu        sync.Mutex
	lastProbe map[string]cachedProbe
}

type cachedProbe struct {
	hash   string
	result mcp.ProbeResult
}

// newMCPManager constructs a production tui.MCPManager for cwd.
func newMCPManager(cwd string) *mcpManager {
	return &mcpManager{
		cwd:           cwd,
		userCfgPath:   globalMCPConfigPath(),
		trustPath:     mcp.DefaultTrustPath(),
		manifestDir:   config.ConfigDir(),
		probeTimeout:  mcp.DefaultProbeTimeout,
		baseEnvFn:     os.Environ,
		sandboxOptsFn: mcpSandboxOpts,
		keyringFn:     keyring.OS,
		openBrowserFn: openSystemBrowser,
		pluginStoreFn: openPluginStore,
		lastProbe:     map[string]cachedProbe{},
	}
}

func (m *mcpManager) probeOptions(trust *mcp.TrustStore) mcp.ProbeOptions {
	var kr keyring.Keyring
	if m.keyringFn != nil {
		if k, err := m.keyringFn(); err == nil {
			kr = k
		}
	}
	var env []string
	if m.baseEnvFn != nil {
		env = m.baseEnvFn()
	}
	var sbx mcp.SandboxOptions
	if m.sandboxOptsFn != nil {
		sbx = m.sandboxOptsFn(m.cwd)
	}
	timeout := m.probeTimeout
	if timeout <= 0 {
		timeout = mcp.DefaultProbeTimeout
	}
	return mcp.ProbeOptions{
		Timeout: timeout,
		BaseEnv: env,
		Dial: mcp.DialOptions{
			Sandbox:    sbx,
			Keyring:    kr,
			HTTPClient: m.httpClient,
		},
		ManifestDir: m.manifestDir,
		TrustStore:  trust,
		RepoRoot:    m.cwd,
	}
}

func (m *mcpManager) discoverAll() ([]collectedMCPServer, error) {
	cfgPath := m.userCfgPath
	if cfgPath == "" {
		cfgPath = globalMCPConfigPath()
	}
	cfg, err := mcp.LoadConfig(cfgPath)
	if err != nil {
		return nil, err
	}
	var out []collectedMCPServer
	seen := map[string]int{}
	add := func(item collectedMCPServer) {
		key := item.Config.Scope + ":" + item.Config.Name
		if idx, ok := seen[key]; ok {
			out[idx] = item
			return
		}
		seen[key] = len(out)
		out = append(out, item)
	}
	for _, s := range cfg.Servers {
		if s.Scope == "" {
			s.Scope = mcp.ScopeUser
		}
		add(collectedMCPServer{Config: s, SourcePath: cfgPath})
	}
	if m.pluginStoreFn != nil {
		if store, serr := m.pluginStoreFn(); serr == nil && store != nil {
			for _, c := range store.Contributions() {
				if c.MCPFile == "" {
					continue
				}
				pc, perr := mcp.LoadConfig(c.MCPFile)
				if perr != nil {
					continue
				}
				for _, s := range pc.Servers {
					s.Scope = mcp.ScopePlugin
					add(collectedMCPServer{Config: s, SourcePath: c.MCPFile})
				}
			}
		}
	}
	if m.cwd != "" {
		proj, perr := mcp.DiscoverProjectServers(m.cwd)
		if perr != nil {
			return nil, perr
		}
		for _, ps := range proj {
			add(collectedMCPServer{
				Config:       ps.Config,
				SourcePath:   ps.SourcePath,
				ConfigSHA256: ps.ConfigSHA256,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Config.Name != out[j].Config.Name {
			return out[i].Config.Name < out[j].Config.Name
		}
		return out[i].Config.Scope < out[j].Config.Scope
	})
	return out, nil
}

func (m *mcpManager) loadTrust() *mcp.TrustStore {
	p := m.trustPath
	if p == "" {
		p = mcp.DefaultTrustPath()
	}
	st, _ := mcp.LoadTrustStore(p)
	return st
}

// Snapshot returns point-in-time status rows for all discovered user, plugin,
// and project MCP servers. When probe is true, enabled approved servers are
// actively health-checked under a bounded timeout; unapproved project servers
// are always reported as pending and never dialed.
func (m *mcpManager) Snapshot(ctx context.Context, probe bool) []tui.MCPServerStatus {
	items, err := m.discoverAll()
	if err != nil {
		return []tui.MCPServerStatus{{
			Name:      ".mcp.json",
			Scope:     mcp.ScopeProject,
			State:     tui.MCPStateError,
			LastError: redact.Redact(err.Error()),
		}}
	}
	trust := m.loadTrust()
	opts := m.probeOptions(trust)

	results := make([]mcp.ProbeResult, len(items))
	if probe {
		configs := make([]mcp.ServerConfig, len(items))
		for i, item := range items {
			configs[i] = item.Config
		}
		results = mcp.ProbeAll(ctx, configs, opts)
		m.mu.Lock()
		for i, r := range results {
			key := probeCacheKey(items[i].Config)
			m.lastProbe[key] = cachedProbe{
				hash:   mcp.ProjectConfigHash(items[i].Config),
				result: r,
			}
		}
		m.mu.Unlock()
	} else {
		for i, item := range items {
			inspected := mcp.InspectServer(item.Config, opts)
			if inspected.State == mcp.StateIdle {
				key := probeCacheKey(item.Config)
				hash := mcp.ProjectConfigHash(item.Config)
				m.mu.Lock()
				cached, ok := m.lastProbe[key]
				m.mu.Unlock()
				if ok && cached.hash == hash && !item.Config.Disabled {
					inspected = cached.result
				}
			}
			results[i] = inspected
		}
	}

	out := make([]tui.MCPServerStatus, 0, len(results))
	for _, r := range results {
		out = append(out, toTUIServerStatus(r))
	}
	return out
}

// SetEnabled enables or disables the named MCP server in user config (MCP-1, MCP-4).
func (m *mcpManager) SetEnabled(name string, enabled bool) error {
	cfgPath := m.userCfgPath
	if cfgPath == "" {
		cfgPath = globalMCPConfigPath()
	}
	cfg, err := mcp.LoadConfig(cfgPath)
	if err != nil {
		return err
	}
	if !cfg.SetDisabled(name, !enabled) {
		return fmt.Errorf("MCP server %q is not in user config (only user-scoped servers can be enabled or disabled here)", name)
	}
	if err := cfg.Save(cfgPath); err != nil {
		return err
	}
	m.clearCacheForName(name)
	return nil
}

// Reconnect probes/reconnects the named server under a bounded timeout and
// updates the cached status snapshot (MCP-2, MCP-4). Unapproved project servers
// fail closed with MCP_PROJECT_UNAPPROVED.
func (m *mcpManager) Reconnect(ctx context.Context, name string) error {
	items, err := m.discoverAll()
	if err != nil {
		return err
	}
	item, ok := findCollectedServer(items, name)
	if !ok {
		return fmt.Errorf("no MCP server named %q", name)
	}
	trust := m.loadTrust()
	if item.Config.Scope == mcp.ScopeProject {
		if err := mcp.CheckProjectApproval(trust, m.cwd, item.Config); err != nil {
			return err
		}
	}
	if item.Config.Disabled {
		return fmt.Errorf("%w: %s", mcp.ErrServerDisabled, name)
	}
	opts := m.probeOptions(trust)
	res := mcp.ProbeServer(ctx, item.Config, opts)
	m.mu.Lock()
	m.lastProbe[probeCacheKey(item.Config)] = cachedProbe{
		hash:   mcp.ProjectConfigHash(item.Config),
		result: res,
	}
	m.mu.Unlock()
	if res.Err != nil {
		return res.Err
	}
	return nil
}

// ApproveProjectServer records explicit approval or rejection for a discovered
// project MCP server keyed by (canonical_repo_root, server_name, config_sha256)
// in mcp-trust.json (MCP-3, MCP-4).
func (m *mcpManager) ApproveProjectServer(name string, approve bool) error {
	proj, err := mcp.DiscoverProjectServers(m.cwd)
	if err != nil {
		return err
	}
	var target *mcp.ProjectServer
	for i := range proj {
		if proj[i].Config.Name == name {
			target = &proj[i]
			break
		}
	}
	if target == nil {
		return fmt.Errorf("no project MCP server named %q in %s", name, m.cwd)
	}
	p := m.trustPath
	if p == "" {
		p = mcp.DefaultTrustPath()
	}
	trust, err := mcp.LoadTrustStore(p)
	if err != nil {
		return err
	}
	if approve {
		if err := trust.Approve(m.cwd, target.Config.Name, target.ConfigSHA256); err != nil {
			return err
		}
	} else {
		if err := trust.Reject(m.cwd, target.Config.Name, target.ConfigSHA256); err != nil {
			return err
		}
	}
	m.clearCacheForName(name)
	return nil
}

// Login runs OAuth 2.1 PKCE login for a remote HTTP MCP server and stores the
// resulting token exclusively in the OS keyring (MCP-2, MCP-4).
func (m *mcpManager) Login(ctx context.Context, name string) (string, error) {
	items, err := m.discoverAll()
	if err != nil {
		return "", err
	}
	item, ok := findCollectedServer(items, name)
	if !ok {
		return "", fmt.Errorf("no MCP server named %q", name)
	}
	if item.Config.Scope == mcp.ScopeProject {
		if err := mcp.CheckProjectApproval(m.loadTrust(), m.cwd, item.Config); err != nil {
			return "", err
		}
	}
	var kr keyring.Keyring
	if m.keyringFn != nil {
		kr, err = m.keyringFn()
		if err != nil {
			return "", err
		}
	}
	if _, err := mcp.OAuthLogin(ctx, item.Config, mcp.OAuthLoginOptions{
		HTTPClient:  m.httpClient,
		OpenBrowser: m.openBrowserFn,
		Keyring:     kr,
	}); err != nil {
		return "", err
	}
	m.clearCacheForName(name)
	return fmt.Sprintf("signed in to %s", name), nil
}

// Doctor probes all configured servers and returns structured diagnostic checks
// for the `/mcp` modal's doctor view (MCP-2, MCP-4).
func (m *mcpManager) Doctor(ctx context.Context) []tui.DoctorCheck {
	items, err := m.discoverAll()
	if err != nil {
		return []tui.DoctorCheck{{
			Name:    "mcp",
			Status:  tui.DoctorFail,
			Summary: err.Error(),
			Fix:     "check mcp.json syntax and permissions",
		}}
	}
	configs := make([]mcp.ServerConfig, len(items))
	for i, item := range items {
		configs[i] = item.Config
	}
	trust := m.loadTrust()
	findings := mcp.Doctor(ctx, configs, m.probeOptions(trust))
	out := make([]tui.DoctorCheck, 0, len(findings))
	for _, f := range findings {
		st := tui.DoctorOK
		switch f.Status {
		case "warn":
			st = tui.DoctorWarn
		case "fail":
			st = tui.DoctorFail
		}
		out = append(out, tui.DoctorCheck{
			Name:    f.Name,
			Status:  st,
			Summary: f.Summary,
			Fix:     f.Fix,
		})
	}
	return out
}

func (m *mcpManager) clearCacheForName(name string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k := range m.lastProbe {
		if k == mcp.ScopeUser+":"+name || k == mcp.ScopeProject+":"+name || k == mcp.ScopePlugin+":"+name {
			delete(m.lastProbe, k)
		}
	}
}

func probeCacheKey(s mcp.ServerConfig) string {
	scope := s.Scope
	if scope == "" {
		scope = mcp.ScopeUser
	}
	return scope + ":" + s.Name
}

func toTUIServerStatus(r mcp.ProbeResult) tui.MCPServerStatus {
	tools := make([]string, len(r.Tools))
	for i, t := range r.Tools {
		tools[i] = t.Name
	}
	state := tui.MCPServerState(r.State)
	if state == "" {
		state = tui.MCPStateIdle
	}
	scope := r.Server.Scope
	if scope == "" {
		scope = mcp.ScopeUser
	}
	return tui.MCPServerStatus{
		Name:            r.Server.Name,
		Scope:           scope,
		Transport:       string(r.Server.Transport),
		Endpoint:        mcpEndpointSummary(r.Server),
		State:           state,
		Enabled:         !r.Server.Disabled,
		PendingApproval: r.PendingApproval,
		NeedsAuth:       r.NeedsAuth,
		ToolCount:       r.ToolCount,
		Tools:           tools,
		SchemaTokens:    r.SchemaTokens,
		Latency:         r.Latency,
		LastError:       r.ErrorText,
	}
}
