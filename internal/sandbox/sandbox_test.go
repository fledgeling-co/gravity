package sandbox

import (
	"os"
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
// pass through.
func TestWrapCommand(t *testing.T) {
	net := NetworkPolicy{} // off
	argv := []string{"go", "test", "./..."}

	wrapped, inProc, err := WrapCommand(StateBwrap, "/ws", "/home/u", net, argv)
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

	bare, inProc2, _ := WrapCommand(StatePartial, "/ws", "/home/u", net, argv)
	if !inProc2 || bare[0] != "go" {
		t.Error("partial state applies in-process and leaves argv bare")
	}

	none, _, _ := WrapCommand(StateNone, "/ws", "/home/u", net, argv)
	if none[0] != "go" {
		t.Error("none state passes argv through")
	}

	if _, _, err := WrapCommand(StateBwrap, "/ws", "/home/u", net, nil); err == nil {
		t.Error("empty argv should error")
	}
}

// SBX-4: bwrap always unshares the net namespace, even with an allowlist (host
// filtering is a proxy concern). SBX: TIOCSTI and privilege hardening present.
func TestBwrapHardening(t *testing.T) {
	for _, net := range []NetworkPolicy{{}, {AllowHosts: []string{"api.x"}}} {
		args := BwrapArgs("/ws", "/home/u", net)
		if !containsArg(args, "--unshare-net") {
			t.Error("network namespace must always be unshared")
		}
		for _, want := range []string{"--new-session", "--unshare-user-try", "--cap-drop", "--die-with-parent"} {
			if !containsArg(args, want) {
				t.Errorf("missing hardening flag %q", want)
			}
		}
		// SBX-2: the guardrail paths are rebound read-only.
		if !containsArg(args, "--ro-bind-try") {
			t.Error("workspace .git/.gravity should be rebound read-only")
		}
	}
}

func TestSeatbeltProfileDenies(t *testing.T) {
	p := SeatbeltProfile("/ws", "/home/u", NetworkPolicy{})
	// SBX-4: network denied at the OS layer, with no hole even under an allowlist.
	if !strings.Contains(p, "(deny network*)") {
		t.Error("profile must deny network")
	}
	if strings.Contains(p, "(allow network*)") {
		t.Error("profile must never grant blanket network")
	}
	// SBX-3: credential paths are read-denied.
	if !strings.Contains(p, "/home/u/.ssh") || !strings.Contains(p, "Keychains") {
		t.Error("credential read-deny rules missing")
	}
	// SBX-2: workspace guardrail paths are write-denied (case-insensitive + .mcp.json/policy.yaml).
	for _, want := range []string{".gravity", "[gG][iI][tT]", "[mM][cC][pP]", "[pP][oO][lL][iI][cC][yY]"} {
		if !strings.Contains(p, want) {
			t.Errorf("workspace write-deny rule missing %q", want)
		}
	}
	// An allowlist does not punch an OS-level hole (localhost/unix-socket egress
	// would reach the Docker socket and every local service); the proxy enforces
	// it instead.
	withNet := SeatbeltProfile("/ws", "/home/u", NetworkPolicy{AllowHosts: []string{"x"}})
	if strings.Contains(withNet, "network-outbound") || strings.Contains(withNet, "(allow network*)") {
		t.Error("an allowlist must not open OS network egress; the proxy enforces it")
	}
}

func containsArg(args []string, want string) bool {
	for _, a := range args {
		if a == want {
			return true
		}
	}
	return false
}

// b1-007: WrapCommand and WrapCommandWithExtraDirs must place "--" immediately
// before argv so a leading-dash argv[0] cannot inject sandbox-exec/bwrap flags.
func TestWrapCommandInsertsEndOfOptionsTerminator(t *testing.T) {
	argv := []string{"--bind", "/", "/", "/bin/sh"}
	w1, _, err := WrapCommand(StateBwrap, "/ws", "/home/u", NetworkPolicy{}, argv)
	if err != nil {
		t.Fatal(err)
	}
	termIdx := len(w1) - len(argv) - 1
	if termIdx < 0 || w1[termIdx] != "--" {
		t.Fatalf("WrapCommand missing '--' immediately before argv: %v", w1)
	}
	w2, _, err := WrapCommandWithExtraDirs(StateBwrap, "/ws", nil, "/home/u", NetworkPolicy{}, argv)
	if err != nil {
		t.Fatal(err)
	}
	termIdx2 := len(w2) - len(argv) - 1
	if termIdx2 < 0 || w2[termIdx2] != "--" {
		t.Fatalf("WrapCommandWithExtraDirs missing '--' immediately before argv: %v", w2)
	}
}

// b1-008 + gap-005: WriteDenied blocks workspace policy.json (exact basename)
// and Gravity config dirs without falsely denying normal repo paths like
// internal/gravity/config.go or docs/my_policy.yaml.
func TestWriteDeniedPolicyJSONAndConfigScoping(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/tmp/custom-xdg")
	for _, denied := range []string{
		"policy.json",
		"/repo/policy.json",
		"/repo/POLICY.JSON",
		"/repo/policy.yaml",
		"/repo/.mcp.json",
		"/repo/.MCP.JSON",
		"/home/u/.config/gravity/config",
		"/home/u/.config/gravity/configurations/default.yaml",
		"/home/u/.config/gravity/mcp.json",
		"/home/u/.config/gravity/keybindings.yaml",
		"/tmp/custom-xdg/gravity/policy.json",
		"/etc/gravity/config",
	} {
		if !WriteDenied(denied) {
			t.Errorf("WriteDenied(%q) = false, want true", denied)
		}
	}
	for _, allowed := range []string{
		"internal/gravity/config.go",
		"/repo/internal/gravity/config/loader.go",
		"docs/my_policy.yaml",
		"docs/my_policy.json",
		"src/not.mcp.json",
	} {
		if WriteDenied(allowed) {
			t.Errorf("WriteDenied(%q) = true, want false", allowed)
		}
	}
}

// b1-008: single-dir SeatbeltProfile and BwrapArgs canonicalize symlinked home
// and enforce SBX-3 read AND write masks even when workspace == home.
func TestSingleDirProfilesCanonicalizeAndMaskCredentials(t *testing.T) {
	base := t.TempDir()
	realHome := filepath.Join(base, "real-home")
	linkHome := filepath.Join(base, "link-home")
	if err := os.MkdirAll(filepath.Join(realHome, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(realHome, ".netrc"), []byte("machine x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realHome, linkHome); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	canonHome := canonicalSandboxPath(realHome)

	prof := SeatbeltProfile(linkHome, linkHome, NetworkPolicy{})
	wantRead := `(deny file-read* (subpath "` + filepath.Join(canonHome, ".ssh") + `"))`
	wantWrite := `(deny file-write* (subpath "` + filepath.Join(canonHome, ".ssh") + `"))`
	if !strings.Contains(prof, wantRead) || !strings.Contains(prof, wantWrite) {
		t.Fatalf("single-dir SeatbeltProfile missing canonicalized SBX-3 read/write denies:\n%s", prof)
	}
	allowIdx := strings.Index(prof, `(allow file-write* (subpath "`+canonHome+`"))`)
	denyIdx := strings.Index(prof, wantWrite)
	if allowIdx < 0 || denyIdx <= allowIdx {
		t.Fatalf("SBPL precedence broken in single-dir SeatbeltProfile: allowIdx=%d denyIdx=%d", allowIdx, denyIdx)
	}

	bargs := BwrapArgs(linkHome, linkHome, NetworkPolicy{})
	joined := strings.Join(bargs, " ")
	if !strings.Contains(joined, "--tmpfs "+filepath.Join(canonHome, ".ssh")) {
		t.Errorf("single-dir BwrapArgs missing --tmpfs mask for ~/.ssh:\n%s", joined)
	}
	if !strings.Contains(joined, "--ro-bind /dev/null "+filepath.Join(canonHome, ".netrc")) {
		t.Errorf("single-dir BwrapArgs missing --ro-bind /dev/null mask for existing ~/.netrc:\n%s", joined)
	}
}
