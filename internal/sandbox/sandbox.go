// Package sandbox is Gravity's OS-sandbox decision and path policy (PRD §12.1).
// This package owns the deterministic parts: which paths are always denied for
// write (SBX-2) or read (SBX-3), and the fail-closed decision that picks a
// sandbox state or refuses to run model commands when no boundary exists (SBX-5).
// The platform executors (Seatbelt, bubblewrap+Landlock+seccomp) consume this
// policy; they are built on top of it.
package sandbox

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/fledgeling-co/gravity/internal/errs"
)

// State is the sandbox a run executed under, recorded on every run (SBX-5).
type State string

const (
	StateBwrap        State = "bwrap"         // full OS sandbox
	StatePartial      State = "partial"       // Landlock+seccomp, no namespace (network not restricted)
	StateHostDeclared State = "host-declared" // an external boundary was declared
	StateNone         State = "none"          // no boundary (explicitly accepted)
)

// Sandboxed reports whether the state imposes a real boundary.
func (s State) Sandboxed() bool { return s == StateBwrap || s == StatePartial }

// Availability is what the host can provide.
type Availability struct {
	Full    bool // bubblewrap + user namespaces (Linux) or Seatbelt (macOS)
	Partial bool // Landlock + seccomp, no namespace
}

// Flags are the explicit, recorded sandbox overrides (SBX-5).
type Flags struct {
	NoSandbox       bool // "I accept no boundary"
	HostIsSandboxed bool // "an external boundary already exists"
}

// Outcome is the result of the sandbox decision.
type Outcome struct {
	State           State
	CommandsAllowed bool // whether model-issued commands may run
}

// Decide chooses the sandbox state and whether commands may run (SBX-5). It
// fails closed: when no sandbox is available and no override is declared, read-
// only work still runs but model commands are refused with SANDBOX_UNAVAILABLE.
// It never downgrades on detection — only an explicit flag accepts no boundary.
func Decide(a Availability, f Flags) (Outcome, *errs.Error) {
	switch {
	case f.NoSandbox:
		return Outcome{State: StateNone, CommandsAllowed: true}, nil
	case f.HostIsSandboxed:
		return Outcome{State: StateHostDeclared, CommandsAllowed: true}, nil
	case a.Full:
		return Outcome{State: StateBwrap, CommandsAllowed: true}, nil
	case a.Partial:
		return Outcome{State: StatePartial, CommandsAllowed: true}, nil
	default:
		return Outcome{State: StateNone, CommandsAllowed: false},
			errs.New(errs.ReasonSandboxUnavailable,
				"no sandbox is available, so model-issued commands were not run",
				map[string]string{"fix": "install bubblewrap, or pass --host-is-sandboxed if an external boundary exists, or --no-sandbox to accept none"})
	}
}

// WriteDenied reports whether writing to path is always denied (SBX-2). The
// comparison is case-folded, because a case-insensitive filesystem (macOS) would
// otherwise let `.GIT/hooks` slip past a `.git/hooks` check. Any path component
// equal to `.git` or `.gravity` is denied outright, workspace guardrail files
// (`.mcp.json`, `policy.yaml`, `policy.json`) are matched by exact basename,
// and Gravity's user/system config directories are denied without falsely
// blocking ordinary repository paths like `internal/gravity/config.go`.
func WriteDenied(path string) bool {
	p := strings.ToLower(filepath.ToSlash(filepath.Clean(path)))
	for _, seg := range strings.Split(p, "/") {
		if seg == ".git" || seg == ".gravity" {
			return true
		}
	}
	base := filepath.Base(p)
	if base == ".mcp.json" || base == "policy.yaml" || base == "policy.json" {
		return true
	}
	if isGravityConfigDirPath(p) {
		return true
	}
	return false
}

func isGravityConfigDirPath(cleanLowerSlash string) bool {
	if cleanLowerSlash == ".config/gravity" || strings.HasPrefix(cleanLowerSlash, ".config/gravity/") {
		return true
	}
	for _, marker := range []string{
		"/.config/gravity",
		"/etc/gravity",
		"/library/application support/gravity",
	} {
		if strings.HasSuffix(cleanLowerSlash, marker) || strings.Contains(cleanLowerSlash, marker+"/") {
			return true
		}
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		xdgDir := strings.ToLower(filepath.ToSlash(filepath.Clean(filepath.Join(xdg, "gravity"))))
		if cleanLowerSlash == xdgDir || strings.HasPrefix(cleanLowerSlash, xdgDir+"/") {
			return true
		}
	}
	return false
}

// ReadDenyPaths returns the absolute paths always denied for read under home
// (SBX-3): SSH, AWS and gcloud credentials, OS keychains and shell history. It is
// the single source both ReadDenied and the sandbox profiles read, so the
// Seatbelt deny rules cannot drift from the in-process check.
func ReadDenyPaths(home string) []string {
	return []string{
		filepath.Join(home, ".ssh"),
		filepath.Join(home, ".aws"),
		filepath.Join(home, ".config", "gcloud"),
		filepath.Join(home, ".gnupg"),
		filepath.Join(home, ".kube"),
		filepath.Join(home, ".git-credentials"),
		filepath.Join(home, ".netrc"),
		filepath.Join(home, ".npmrc"),
		filepath.Join(home, ".pypirc"),
		filepath.Join(home, ".docker", "config.json"),
		filepath.Join(home, ".gemini", "mcp-oauth-tokens-v2.json"),
		filepath.Join(home, ".gemini", "oauth_creds.json"),
		filepath.Join(home, ".bash_history"),
		filepath.Join(home, ".zsh_history"),
		filepath.Join(home, ".config", "fish", "fish_history"),
		filepath.Join(home, "Library", "Keychains"),
		"/Library/Keychains",
	}
}

// ReadDenied reports whether reading absPath is always denied (SBX-3): SSH, AWS
// and gcloud credentials, OS keychains and shell history, under the given home.
// The comparison is case-folded for the same reason as WriteDenied. The caller
// passes a symlink-resolved absolute path (workspace.Resolve) so a symlink cannot
// point a benign-looking name at a denied location.
func ReadDenied(absPath, home string) bool {
	p := strings.ToLower(filepath.Clean(absPath))
	for _, d := range ReadDenyPaths(home) {
		d = strings.ToLower(d)
		if p == d || strings.HasPrefix(p, d+string(filepath.Separator)) {
			return true
		}
	}
	return false
}
