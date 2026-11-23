package sandbox

import (
	"path/filepath"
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
