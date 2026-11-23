package sandbox

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestStateSandboxed(t *testing.T) {
	if !StateBwrap.Sandboxed() || !StatePartial.Sandboxed() {
		t.Error("bwrap/partial should be sandboxed")
	}
	if StateNone.Sandboxed() || StateHostDeclared.Sandboxed() {
		t.Error("none/host-declared are not real boundaries")
	}
}

func TestDecide(t *testing.T) {
	// full sandbox available
	o, err := Decide(Availability{Full: true}, Flags{})
	if err != nil || o.State != StateBwrap || !o.CommandsAllowed {
		t.Errorf("full: %+v err=%v", o, err)
	}
	// only partial
	o, err = Decide(Availability{Partial: true}, Flags{})
	if err != nil || o.State != StatePartial || !o.CommandsAllowed {
		t.Errorf("partial: %+v err=%v", o, err)
	}
	// nothing available, no override → fail closed, no commands, SANDBOX_UNAVAILABLE
	o, err = Decide(Availability{}, Flags{})
	if err == nil || o.CommandsAllowed {
		t.Errorf("fail-closed expected, got %+v err=%v", o, err)
	}
	if err.Reason != "SANDBOX_UNAVAILABLE" {
		t.Errorf("reason = %s", err.Reason)
	}
	// explicit overrides
	o, _ = Decide(Availability{}, Flags{NoSandbox: true})
	if o.State != StateNone || !o.CommandsAllowed {
		t.Errorf("--no-sandbox: %+v", o)
	}
	o, _ = Decide(Availability{}, Flags{HostIsSandboxed: true})
	if o.State != StateHostDeclared || !o.CommandsAllowed {
		t.Errorf("--host-is-sandboxed: %+v", o)
	}
}

func TestWriteDenied(t *testing.T) {
	denied := []string{
		"repo/.git/hooks/pre-commit", ".git/config", "myrepo/.gravity/policy.yaml",
		"/home/u/.config/gravity/policy.yaml",
	}
	for _, p := range denied {
		if !WriteDenied(p) {
			t.Errorf("%q should be write-denied", p)
		}
	}
	for _, p := range []string{"src/main.go", "README.md", "pkg/.gitignore"} {
		if WriteDenied(p) {
			t.Errorf("%q should be writable", p)
		}
	}
}

func TestReadDenied(t *testing.T) {
	home := "/home/u"
	denied := []string{
		filepath.Join(home, ".ssh", "id_rsa"),
		filepath.Join(home, ".aws", "credentials"),
		filepath.Join(home, ".config", "gcloud", "access_tokens.db"),
		filepath.Join(home, ".zsh_history"),
		filepath.Join(home, "Library", "Keychains", "login.keychain"),
	}
	for _, p := range denied {
		if !ReadDenied(p, home) {
			t.Errorf("%q should be read-denied", p)
		}
	}
	for _, p := range []string{filepath.Join(home, "project", "f.go"), "/etc/hosts"} {
		if ReadDenied(p, home) {
			t.Errorf("%q should be readable", p)
		}
	}
}

// case-insensitive filesystems must not let a case variant slip past the deny.
func TestCaseInsensitiveDeny(t *testing.T) {
	if !WriteDenied("repo/.GIT/hooks/pre-commit") {
		t.Error(".GIT/hooks not caught case-insensitively")
	}
	if !ReadDenied("/home/u/.SSH/id_rsa", "/home/u") {
		t.Error(".SSH not caught case-insensitively")
	}
}

// SBX-2: any .git path component is write-denied.
func TestGitPathDenied(t *testing.T) {
	for _, p := range []string{"foo/.git/config", ".git/HEAD", "a/.GIT/x", "sub/.git"} {
		if !WriteDenied(p) {
			t.Errorf("%q should be write-denied", p)
		}
	}
	if WriteDenied("src/gitutil.go") {
		t.Error("a normal file with git in the name must not be denied")
	}
}

// SBX-4: network is off by default; the allowlist is exact.
func TestNetworkPolicy(t *testing.T) {
	var off NetworkPolicy
	if off.NetworkEnabled() || off.Allows("api.example.com") {
		t.Error("default network must be off")
	}
	p := NetworkPolicy{AllowHosts: []string{"api.example.com", "cache.example.com:6379"}}
	if !p.NetworkEnabled() {
		t.Error("policy with hosts should be enabled")
	}
	if !p.Allows("api.example.com") || !p.Allows("api.example.com:443") {
		t.Error("bare host should match any port")
	}
	if !p.Allows("cache.example.com:6379") || p.Allows("cache.example.com:1234") {
		t.Error("host:port should match only that port")
	}
	if p.Allows("evil-api.example.com") {
		t.Error("allowlist must not match a suffix")
	}
}

// SBX-6: an MCP server runs only inside the run's boundary.
func TestMCPAllowedTracksCommands(t *testing.T) {
	if (Outcome{CommandsAllowed: false}).MCPAllowed() {
		t.Error("no commands → no stdio MCP")
	}
	if !(Outcome{CommandsAllowed: true}).MCPAllowed() {
		t.Error("commands allowed → MCP allowed")
	}
}

// SBX-1: a full sandbox wraps the command; partial applies in-process; none/host
// pass through; network off means no net.
func TestWrapCommand(t *testing.T) {
	net := NetworkPolicy{} // off
	argv := []string{"go", "test", "./..."}

	wrapped, inProc, err := WrapCommand(StateBwrap, "/ws", net, argv)
	if err != nil {
		t.Fatal(err)
	}
	if inProc {
		t.Error("full sandbox should not need in-process Landlock")
	}
	head := wrapped[0]
	if head != "bwrap" && head != "sandbox-exec" {
		t.Errorf("full sandbox should prefix a wrapper, got %q", head)
	}
	if wrapped[len(wrapped)-1] != "./..." {
		t.Error("command should be appended after the wrapper")
	}

	bare, inProc2, _ := WrapCommand(StatePartial, "/ws", net, argv)
	if !inProc2 || bare[0] != "go" {
		t.Error("partial state applies in-process and leaves argv bare")
	}

	none, _, _ := WrapCommand(StateNone, "/ws", net, argv)
	if none[0] != "go" {
		t.Error("none state passes argv through")
	}

	if _, _, err := WrapCommand(StateBwrap, "/ws", net, nil); err == nil {
		t.Error("empty argv should error")
	}
}

func TestBwrapNetworkToggle(t *testing.T) {
	off := BwrapArgs("/ws", NetworkPolicy{})
	foundUnshare := false
	for _, a := range off {
		if a == "--unshare-net" {
			foundUnshare = true
		}
	}
	if !foundUnshare {
		t.Error("network off must unshare the net namespace")
	}
	on := BwrapArgs("/ws", NetworkPolicy{AllowHosts: []string{"api.x"}})
	for _, a := range on {
		if a == "--unshare-net" {
			t.Error("network on must keep the net namespace")
		}
	}
}

func TestSeatbeltProfileNetwork(t *testing.T) {
	if !strings.Contains(SeatbeltProfile("/ws", NetworkPolicy{}), "(deny network*)") {
		t.Error("network off should deny network in the profile")
	}
	if !strings.Contains(SeatbeltProfile("/ws", NetworkPolicy{AllowHosts: []string{"x"}}), "(allow network*)") {
		t.Error("network on should allow network in the profile")
	}
}
