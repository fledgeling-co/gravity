package sandbox

import (
	"net"
	"net/netip"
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
// matches only that port. Matching is exact after normalising case, a trailing
// dot and IPv6 brackets — never a suffix, so "api.example.com" never implies
// "evil-api.example.com". A deny entry refuses its host on every port, whatever
// port it names: deny wins (POL-1), and failing closed is its safe reading.
func (p NetworkPolicy) Allows(host string) bool {
	h, port := normHost(host)
	if h == "" {
		return false
	}
	for _, d := range p.DenyHosts {
		if dh, _ := normHost(d); dh != "" && dh == h {
			return false
		}
	}
	for _, a := range p.AllowHosts {
		ah, aport := normHost(a)
		if ah == "" || ah != h {
			continue
		}
		if aport == "" || aport == port {
			return true
		}
	}
	return false
}

// normHost splits host[:port] into a canonical host (lower case, no trailing
// dot, no IPv6 brackets, canonicalized/unmapped IP literals) and its port, ""
// when none was given.
func normHost(s string) (host, port string) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return "", ""
	}
	if hh, pp, err := net.SplitHostPort(s); err == nil {
		s, port = hh, pp
	}
	s = strings.TrimSuffix(strings.Trim(s, "[]"), ".")
	if addr, err := netip.ParseAddr(s); err == nil {
		s = addr.WithZone("").Unmap().String()
	}
	return s, port
}

// deniesIP reports whether ip matches any literal IP in DenyHosts.
func (p NetworkPolicy) deniesIP(ip netip.Addr) bool {
	want := ip.WithZone("").Unmap()
	for _, d := range p.DenyHosts {
		dh, _ := normHost(d)
		if addr, err := netip.ParseAddr(dh); err == nil && addr.WithZone("").Unmap() == want {
			return true
		}
	}
	return false
}

// allowsLiteralIP reports whether ip (and optional port) is explicitly
// allowlisted as a literal IP in AllowHosts and not present in DenyHosts.
func (p NetworkPolicy) allowsLiteralIP(ip netip.Addr, port string) bool {
	if p.deniesIP(ip) {
		return false
	}
	want := ip.WithZone("").Unmap()
	for _, a := range p.AllowHosts {
		ah, aport := normHost(a)
		addr, err := netip.ParseAddr(ah)
		if err != nil || addr.WithZone("").Unmap() != want {
			continue
		}
		if aport == "" || aport == port {
			return true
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
