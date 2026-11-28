package sandbox

import (
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// The SBX-4 allowlist proxy. Sandboxed commands have no OS network; the
// seatbelt profile lets them reach exactly one loopback port, this proxy's, and
// the proxy forwards only to hosts the user's policy allows. HTTPS goes through
// CONNECT (the proxy never sees the plaintext); plain HTTP is forwarded by
// absolute URI. Anything else gets a 403 that names the host and the fix.

// Proxy is a running allowlist proxy.
type Proxy struct {
	Addr   string // 127.0.0.1:port
	ln     net.Listener
	srv    *http.Server
	tr     *http.Transport
	policy NetworkPolicy

	mu      sync.Mutex
	denied  []string
	allowed int
}

// SetPolicy replaces the allowlist the proxy enforces, so an edit to the user's
// policy takes effect on the next request rather than at the next process start.
func (p *Proxy) SetPolicy(np NetworkPolicy) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.policy = np
}

func (p *Proxy) allows(host string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.policy.Allows(host)
}

// StartProxy listens on an OS-assigned loopback port and serves the allowlist.
func StartProxy(policy NetworkPolicy) (*Proxy, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	tr := &http.Transport{
		Proxy:               nil,
		DialContext:         (&net.Dialer{Timeout: 15 * time.Second}).DialContext,
		MaxIdleConns:        32,
		IdleConnTimeout:     60 * time.Second,
		TLSHandshakeTimeout: 10 * time.Second,
	}
	p := &Proxy{Addr: ln.Addr().String(), ln: ln, tr: tr, policy: policy}
	p.srv = &http.Server{Handler: http.HandlerFunc(p.serve), ReadHeaderTimeout: 30 * time.Second}
	go func() { _ = p.srv.Serve(ln) }()
	return p, nil
}

// Close stops the proxy and releases idle upstream transport connections.
func (p *Proxy) Close() error {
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

func (p *Proxy) refuse(w http.ResponseWriter, host string) {
	p.mu.Lock()
	p.denied = append(p.denied, host)
	p.mu.Unlock()
	http.Error(w, "gravity sandbox: "+host+" is not in the network allowlist (SBX-4); "+
		`add {"effect":"allow","host":"`+hostOnly(host)+`"} to ~/.config/gravity/policy.json to allow it`, http.StatusForbidden)
}

func hostOnly(h string) string {
	if host, _, err := net.SplitHostPort(h); err == nil {
		return host
	}
	return h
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
	upstream, err := net.DialTimeout("tcp", r.Host, 15*time.Second)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	hj, ok := w.(http.Hijacker)
	if !ok {
		upstream.Close()
		http.Error(w, "gravity sandbox proxy: cannot tunnel", http.StatusInternalServerError)
		return
	}
	client, _, err := hj.Hijack()
	if err != nil {
		upstream.Close()
		return
	}
	_, _ = client.Write([]byte("HTTP/1.1 200 Connection Established\r\n\r\n"))
	p.mu.Lock()
	p.allowed++
	p.mu.Unlock()
	// Half-close each direction cleanly and wait for both directions to drain so
	// closing one end never truncates buffered TLS/HTTP bytes in flight.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(upstream, client)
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
