package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// The SBX-4 allowlist proxy. Sandboxed commands have no OS network; the
// seatbelt profile lets them reach exactly one loopback port, this proxy's, and
// the proxy forwards only to hosts the user's policy allows. HTTPS goes through
// CONNECT (the proxy never sees the plaintext); plain HTTP is forwarded by
// absolute URI. Anything else gets a 403 that names the host and the fix.

const maxDeniedHosts = 1024

var errBlockedIP = errors.New("gravity sandbox: resolved address is in a blocked local/private range (SBX-4)")

// Proxy is a running allowlist proxy.
type Proxy struct {
	Addr     string // 127.0.0.1:port
	ln       net.Listener
	srv      *http.Server
	tr       *http.Transport
	policy   NetworkPolicy
	lookupIP func(ctx context.Context, host string) ([]netip.Addr, error)

	mu      sync.Mutex
	denied  []string
	allowed int
	tunnels map[net.Conn]struct{}
	closed  bool
}

// SetPolicy replaces the allowlist the proxy enforces, so an edit to the user's
// policy takes effect on the next request rather than at the next process start.
func (p *Proxy) SetPolicy(np NetworkPolicy) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.policy = np
}

func (p *Proxy) policySnapshot() NetworkPolicy {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.policy
}

func (p *Proxy) allows(host string) bool {
	return p.policySnapshot().Allows(host)
}

// StartProxy listens on an OS-assigned loopback port and serves the allowlist.
func StartProxy(policy NetworkPolicy) (*Proxy, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	p := &Proxy{
		Addr:    ln.Addr().String(),
		ln:      ln,
		policy:  policy,
		tunnels: map[net.Conn]struct{}{},
	}
	p.tr = &http.Transport{
		Proxy:               nil,
		DialContext:         p.dialSafe,
		MaxIdleConns:        32,
		IdleConnTimeout:     60 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
	}
	p.srv = &http.Server{Handler: http.HandlerFunc(p.serve), ReadHeaderTimeout: 30 * time.Second}
	go func() { _ = p.srv.Serve(ln) }()
	return p, nil
}

// Close stops the proxy, closes all active hijacked CONNECT tunnels, and
// releases idle upstream transport connections.
func (p *Proxy) Close() error {
	p.mu.Lock()
	p.closed = true
	active := make([]net.Conn, 0, len(p.tunnels))
	for c := range p.tunnels {
		active = append(active, c)
	}
	clear(p.tunnels)
	p.mu.Unlock()

	for _, c := range active {
		_ = c.Close()
	}
	if p.tr != nil {
		p.tr.CloseIdleConnections()
	}
	return p.srv.Close()
}

// Denied lists the hosts the proxy refused, for reporting.
func (p *Proxy) Denied() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.denied...)
}

func (p *Proxy) recordDenied(host string) {
	p.mu.Lock()
	if len(p.denied) < maxDeniedHosts {
		p.denied = append(p.denied, host)
	}
	p.mu.Unlock()
}

func (p *Proxy) refuse(w http.ResponseWriter, host string) {
	p.recordDenied(host)
	http.Error(w, "gravity sandbox: "+host+" is not in the network allowlist (SBX-4); "+
		`add {"effect":"allow","host":"`+hostOnly(host)+`"} to ~/.config/gravity/policy.json to allow it`, http.StatusForbidden)
}

func hostOnly(h string) string {
	if host, _, err := net.SplitHostPort(h); err == nil {
		return host
	}
	return h
}

// isBlockedResolvedIP reports whether ip targets loopback, link-local (including
// cloud IMDS 169.254.169.254), private RFC1918/ULA, unspecified, or multicast
// ranges that an allowlisted hostname must never reach via DNS rebinding.
func isBlockedResolvedIP(ip netip.Addr) bool {
	ip = ip.WithZone("").Unmap()
	return ip.IsLoopback() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() ||
		ip.IsPrivate() ||
		ip.IsMulticast()
}

func (p *Proxy) resolveIPs(ctx context.Context, host string) ([]netip.Addr, error) {
	if p.lookupIP != nil {
		return p.lookupIP(ctx, host)
	}
	return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
}

// dialSafe resolves host once, blocks loopback/link-local/private/unspecified
// IPs (unless explicitly allowlisted as literal IPs), and dials the validated
// literal IP directly so DNS rebinding between check and connect is impossible.
func (p *Proxy) dialSafe(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	pol := p.policySnapshot()
	dialer := &net.Dialer{Timeout: 15 * time.Second}

	bare := strings.TrimSuffix(strings.Trim(strings.TrimSpace(host), "[]"), ".")
	if lit, perr := netip.ParseAddr(bare); perr == nil {
		ip := lit.WithZone("").Unmap()
		if isBlockedResolvedIP(ip) {
			if !pol.allowsLiteralIP(ip, port) {
				p.recordDenied(addr)
				return nil, fmt.Errorf("%w: %s", errBlockedIP, ip)
			}
		} else if pol.deniesIP(ip) {
			p.recordDenied(addr)
			return nil, fmt.Errorf("%w: %s", errBlockedIP, ip)
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
	}

	ips, err := p.resolveIPs(ctx, bare)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("no IP addresses resolved for %q", bare)
	}
	validated := make([]netip.Addr, 0, len(ips))
	for _, raw := range ips {
		ip := raw.WithZone("").Unmap()
		if isBlockedResolvedIP(ip) || pol.deniesIP(ip) {
			p.recordDenied(addr)
			return nil, fmt.Errorf("%w: %s resolved to %s", errBlockedIP, bare, ip)
		}
		validated = append(validated, ip)
	}
	var lastErr error
	for _, ip := range validated {
		conn, derr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if derr == nil {
			return conn, nil
		}
		lastErr = derr
	}
	return nil, lastErr
}

func (p *Proxy) registerTunnel(conns ...net.Conn) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return false
	}
	for _, c := range conns {
		p.tunnels[c] = struct{}{}
	}
	return true
}

func (p *Proxy) unregisterTunnel(conns ...net.Conn) {
	p.mu.Lock()
	for _, c := range conns {
		delete(p.tunnels, c)
	}
	p.mu.Unlock()
}

func (p *Proxy) serve(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodConnect {
		p.tunnel(w, r)
		return
	}
	if r.URL == nil || !r.URL.IsAbs() {
		http.Error(w, "gravity sandbox proxy: expected an absolute URL", http.StatusBadRequest)
		return
	}
	target := r.URL.Host
	if r.URL.Port() == "" { // match the port the request will actually reach
		def := "80"
		if r.URL.Scheme == "https" {
			def = "443"
		}
		target = net.JoinHostPort(r.URL.Hostname(), def)
	}
	if !p.allows(target) {
		p.refuse(w, r.URL.Host)
		return
	}
	out, err := http.NewRequestWithContext(r.Context(), r.Method, r.URL.String(), r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	for k, vs := range r.Header {
		if strings.EqualFold(k, "Proxy-Connection") || strings.EqualFold(k, "Proxy-Authorization") {
			continue
		}
		for _, v := range vs {
			out.Header.Add(k, v)
		}
	}
	resp, err := p.tr.RoundTrip(out)
	if err != nil {
		if errors.Is(err, errBlockedIP) {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	for k, vs := range resp.Header {
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
	p.mu.Lock()
	p.allowed++
	p.mu.Unlock()
}

func (p *Proxy) tunnel(w http.ResponseWriter, r *http.Request) {
	if !p.allows(r.Host) {
		p.refuse(w, r.Host)
		return
	}
	upstream, err := p.dialSafe(r.Context(), "tcp", r.Host)
	if err != nil {
		if errors.Is(err, errBlockedIP) {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		upstream.Close()
		http.Error(w, "gravity sandbox proxy: cannot tunnel", http.StatusInternalServerError)
		return
	}
	client, brw, err := hj.Hijack()
	if err != nil {
		upstream.Close()
		return
	}
	if !p.registerTunnel(upstream, client) {
		_ = upstream.Close()
		_ = client.Close()
		return
	}
	defer p.unregisterTunnel(upstream, client)

	_, _ = client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
	p.mu.Lock()
	p.allowed++
	p.mu.Unlock()

	// Drain any pipelined bytes already buffered in net/http's bufio.Reader
	// before copying directly from the raw hijacked socket.
	var clientSrc io.Reader = client
	if brw != nil && brw.Reader != nil && brw.Reader.Buffered() > 0 {
		clientSrc = io.MultiReader(io.LimitReader(brw.Reader, int64(brw.Reader.Buffered())), client)
	}

	// Half-close each direction cleanly and wait for both directions to drain so
	// closing one end never truncates buffered TLS/HTTP bytes in flight.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(upstream, clientSrc)
		closeWrite(upstream)
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(client, upstream)
		closeWrite(client)
	}()
	wg.Wait()
	_ = upstream.Close()
	_ = client.Close()
}

func closeWrite(c net.Conn) {
	if cw, ok := c.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
}

// ProxyEnv is the environment that points a command's HTTP clients at the
// proxy (SBX-4). Empty when no proxy runs.
func (p NetworkPolicy) ProxyEnv() []string {
	if p.ProxyAddr == "" {
		return nil
	}
	u := "http://" + p.ProxyAddr
	return []string{"HTTP_PROXY=" + u, "HTTPS_PROXY=" + u, "http_proxy=" + u, "https_proxy=" + u,
		"ALL_PROXY=" + u, "all_proxy=" + u, "NO_PROXY=", "no_proxy="}
}
