package sandbox

import (
	"bufio"
	"bytes"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	neturl "net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The allowlist proxy forwards an allowed host and refuses others.
func TestProxyAllowsOnlyListedHosts(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("hello")) }))
	defer up.Close()
	upHost := strings.TrimPrefix(up.URL, "http://")
	p, err := StartProxy(NetworkPolicy{AllowHosts: []string{upHost}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(mustURL(t, "http://"+p.Addr))}}
	resp, err := client.Get(up.URL)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("allowed host: resp=%v err=%v", resp, err)
	}
	resp.Body.Close()
	resp, err = client.Get("http://not-allowed.invalid/")
	if err != nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("denied host should be 403 from the proxy, got resp=%v err=%v", resp, err)
	}
	resp.Body.Close()
	if d := p.Denied(); len(d) != 1 || !strings.Contains(d[0], "not-allowed.invalid") {
		t.Fatalf("denials = %v", d)
	}
}

// Under the real seatbelt profile, a sandboxed curl reaches an allowed host only
// through the proxy, and a direct connection is blocked by the OS (SBX-4).
func TestSeatbeltOpensOnlyTheProxyPort(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("seatbelt is macOS")
	}
	if _, err := exec.LookPath("sandbox-exec"); err != nil {
		t.Skip("no sandbox-exec")
	}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("through")) }))
	defer up.Close()
	upHost := strings.TrimPrefix(up.URL, "http://")
	p, err := StartProxy(NetworkPolicy{AllowHosts: []string{upHost}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	ws := t.TempDir()
	home, _ := os.UserHomeDir()
	pol := NetworkPolicy{AllowHosts: []string{upHost}, ProxyAddr: p.Addr}
	run := func(env []string, args ...string) (string, error) {
		argv, _, err := WrapCommand(StateBwrap, ws, home, pol, append([]string{"curl", "-sS", "--max-time", "5"}, args...))
		if err != nil {
			return "", err
		}
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Env = append(os.Environ(), env...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	// through the proxy: allowed
	out, err := run(pol.ProxyEnv(), up.URL)
	if err != nil || !strings.Contains(out, "through") {
		t.Fatalf("allowed host via proxy failed: %v\n%s", err, out)
	}
	// direct, bypassing the proxy: the OS denies it
	out, err = run([]string{"NO_PROXY=*", "no_proxy=*"}, "--noproxy", "*", up.URL)
	if err == nil && strings.Contains(out, "through") {
		t.Fatalf("a direct connection bypassed the proxy:\n%s", out)
	}
	_ = net.IPv4len
}

func mustURL(t *testing.T, s string) *url { return parseURL(t, s) }

type url = neturl.URL

func parseURL(t *testing.T, s string) *url {
	u, err := neturl.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// A deny rule naming a host wins over an allow entry for it (POL-1).
func TestNetworkDenyWins(t *testing.T) {
	np := NetworkPolicy{AllowHosts: []string{"api.example.com", "cdn.example.com"}, DenyHosts: []string{"cdn.example.com"}}
	if !np.Allows("api.example.com:443") {
		t.Fatal("an allowed host was refused")
	}
	if np.Allows("cdn.example.com:443") || np.Allows("cdn.example.com") {
		t.Fatal("a denied host was allowed because an allow entry also named it")
	}
}

// The running proxy follows a policy change on the next request.
func TestProxySetPolicyTakesEffect(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) }))
	defer up.Close()
	upHost := strings.TrimPrefix(up.URL, "http://")
	p, err := StartProxy(NetworkPolicy{AllowHosts: []string{upHost}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	client := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(mustURL(t, "http://"+p.Addr))}}
	p.SetPolicy(NetworkPolicy{AllowHosts: []string{upHost}, DenyHosts: []string{upHost}})
	resp, err := client.Get(up.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("after SetPolicy denied the host, the proxy still forwarded it (status %d)", resp.StatusCode)
	}
}

// Host spellings that reach the same server match the same rules: case, a
// trailing dot, IPv6 brackets, and a request with no port against a deny that
// names one (SBX-4).
func TestNetworkHostNormalisation(t *testing.T) {
	np := NetworkPolicy{AllowHosts: []string{"api.example.com", "pinned.example.com:443", "::1"},
		DenyHosts: []string{"blocked.example.com:443"}}
	for host, want := range map[string]bool{
		"API.Example.com.:443":   true,
		"pinned.example.com:443": true,
		"pinned.example.com:80":  false,
		"[::1]:8080":             true,
		"blocked.example.com:80": false,
		"evil-api.example.com":   false,
	} {
		if got := np.Allows(host); got != want {
			t.Errorf("Allows(%q) = %v, want %v", host, got, want)
		}
	}
	np.AllowHosts = append(np.AllowHosts, "blocked.example.com")
	if np.Allows("blocked.example.com:80") {
		t.Error("a deny naming port 443 left port 80 open")
	}
}

// Panel #8: CONNECT tunnels half-close cleanly and wait for both directions to
// drain so buffered responses are never truncated when the client closes write.
func TestProxyConnectTunnelDrainsFullPayload(t *testing.T) {
	want := bytes.Repeat([]byte("GRAVITY-TUNNEL-PAYLOAD-0123456789\n"), 8000) // ~272 KiB
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		// Wait until client finishes writing (half-close EOF), then write the full payload.
		_, _ = io.ReadAll(conn)
		_, _ = conn.Write(want)
	}()

	p, err := StartProxy(NetworkPolicy{AllowHosts: []string{ln.Addr().String()}})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()

	conn, err := net.DialTimeout("tcp", p.Addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))

	if _, err := conn.Write([]byte("CONNECT " + ln.Addr().String() + " HTTP/1.1\r\nHost: " + ln.Addr().String() + "\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(conn)
	statusLine, err := br.ReadString('\n')
	if err != nil || !strings.Contains(statusLine, "200") {
		t.Fatalf("CONNECT status = %q err=%v", statusLine, err)
	}
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if line == "\r\n" {
			break
		}
	}
	// Send client data and half-close client->upstream while expecting the full 272 KiB reply.
	if _, err := conn.Write([]byte("request-body")); err != nil {
		t.Fatal(err)
	}
	if tc, ok := conn.(*net.TCPConn); ok {
		_ = tc.CloseWrite()
	}
	got, err := io.ReadAll(br)
	if err != nil {
		t.Fatalf("reading tunneled response: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("tunneled response truncated: got %d bytes, want %d bytes", len(got), len(want))
	}
}
