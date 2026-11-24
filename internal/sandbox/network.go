package sandbox

import (
	"strings"
)

// Network policy for sandboxed commands (SBX-4) and the MCP server scope model
// (SBX-6). Network is off by default; a policy may allow specific hosts. Gravity's
// own API calls run outside the sandbox and are unaffected. Stdio MCP servers run
// under the same sandbox with their own per-server scopes.

// NetworkPolicy is the sandbox's network allowlist (SBX-4). The zero value denies
// all network. Gravity's own backend calls do not pass through this — it governs
// only model-issued sandboxed commands.
type NetworkPolicy struct {
	// AllowHosts is the exact hostnames (optionally host:port) a sandboxed command
	// may reach. Empty means no network at all.
	AllowHosts []string
	// DenyHosts are hosts a deny rule names; they are refused even when an allow
	// entry matches, because deny wins in policy (POL-1).
	DenyHosts []string
	// ProxyAddr is the loopback allowlist proxy (127.0.0.1:port) that enforces
	// AllowHosts; the OS profile opens exactly this port and nothing else.
	ProxyAddr string
}

// Allows reports whether a sandboxed command may connect to host (SBX-4). A bare
// host in the policy matches that host on any port; a host:port in the policy
// matches only that port. Matching is exact (case-folded), never a suffix, so
// "api.example.com" never implies "evil-api.example.com".
func (p NetworkPolicy) Allows(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return false
	}
	return !hostListMatches(p.DenyHosts, h) && hostListMatches(p.AllowHosts, h)
}

// hostListMatches reports whether h (host or host:port, lower-case) matches an
// entry: a bare host matches it on any port, a host:port only that port.
func hostListMatches(list []string, h string) bool {
	hostOnly := h
	if i := strings.LastIndex(h, ":"); i >= 0 {
		hostOnly = h[:i]
	}
	for _, a := range list {
		a = strings.ToLower(strings.TrimSpace(a))
		if a == "" {
			continue
		}
		if a == h {
			return true // exact host:port (or exact host when the request had none)
		}
		if !strings.Contains(a, ":") && a == hostOnly {
			return true // bare host in policy matches any port
		}
	}
	return false
}

// NetworkEnabled reports whether any network is permitted (SBX-4). Off by default.
func (p NetworkPolicy) NetworkEnabled() bool { return len(p.AllowHosts) > 0 }

// MCPScope is a stdio MCP server's sandbox scope (SBX-6). An MCP server runs under
// the same OS sandbox as model commands, with its own filesystem and network
// scope so one server's grant does not widen another's.
type MCPScope struct {
	Server    string        // the server name this scope belongs to
	ReadPaths []string      // absolute paths the server may read (beyond the workspace)
	Network   NetworkPolicy // the server's own network allowlist
}

// Sandboxed reports whether an MCP server runs inside a boundary given the run's
// sandbox outcome (SBX-6). A server never runs with more than the run's own
// boundary: if commands are not allowed to run, neither is a stdio MCP server.
func (o Outcome) MCPAllowed() bool { return o.CommandsAllowed }
