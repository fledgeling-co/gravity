package sandbox

import (
	"fmt"
	gonet "net"
	"path/filepath"
	"runtime"
	"strings"
)

// OS sandbox command wrapping (SBX-1). Model-issued commands run in an OS sandbox
// by default: a Seatbelt profile via sandbox-exec on macOS, bubblewrap (plus
// Landlock and seccomp) on Linux. The profile encodes the same deny rules as the
// in-process checks — only the workspace is writable and the credential paths are
// unreadable (SBX-2/3) — and OS network stays off (SBX-4); a host allowlist is
// enforced by a loopback proxy, not by opening the sandbox.

// SeatbeltProfile builds a macOS Seatbelt profile (SBX-1). It denies by default,
// allows reads except the credential paths (SBX-3), allows writes only under the
// workspace while denying the guardrail paths within it (SBX-2), and denies
// network outright (SBX-4) — an allowlist is applied by a loopback proxy, which
// the profile permits only to localhost.
func SeatbeltProfile(workspace, home string, net NetworkPolicy) string {
	var b strings.Builder
	b.WriteString("(version 1)\n(deny default)\n")
	b.WriteString("(allow process-exec)\n(allow process-fork)\n(allow sysctl-read)\n")

	b.WriteString("(allow file-read*)\n")
	// SBX-3: credential and history paths are never readable, even under a
	// blanket read allow.
	for _, p := range ReadDenyPaths(home) {
		b.WriteString(fmt.Sprintf("(deny file-read* (subpath %q))\n", p))
	}

	b.WriteString(fmt.Sprintf("(allow file-write* (subpath %q))\n", workspace))
	b.WriteString("(allow file-write* (subpath \"/dev\") (subpath \"/private/tmp\") (subpath \"/private/var/folders\"))\n")
	// SBX-2: the guardrail paths inside the workspace stay read-only even when
	// not yet created, matching WriteDenied in sandbox.go (case-insensitive for APFS).
	// Use raw SBPL regex literals (never Go %q, which double-escapes backslashes).
	b.WriteString(`(deny file-write* (regex #"(^|/)\.[gG][iI][tT](/|$)"))` + "\n")
	b.WriteString(`(deny file-write* (regex #"(^|/)\.[gG][rR][aA][vV][iI][tT][yY](/|$)"))` + "\n")
	b.WriteString(`(deny file-write* (regex #"(^|/)\.[mM][cC][pP]\.[jJ][sS][oO][nN]$"))` + "\n")
	b.WriteString(`(deny file-write* (regex #"(^|/)[pP][oO][lL][iI][cC][yY]\.([yY][aA][mM][lL]|[jJ][sS][oO][nN])$"))` + "\n")
	b.WriteString(fmt.Sprintf("(deny file-write* (subpath %q))\n", filepath.Join(workspace, ".gravity")))
	b.WriteString(fmt.Sprintf("(deny file-write* (subpath %q))\n", filepath.Join(workspace, ".git")))
	b.WriteString(fmt.Sprintf("(deny file-write* (literal %q))\n", filepath.Join(workspace, ".mcp.json")))
	b.WriteString(fmt.Sprintf("(deny file-write* (literal %q))\n", filepath.Join(workspace, "policy.yaml")))
	b.WriteString(fmt.Sprintf("(deny file-write* (literal %q))\n", filepath.Join(workspace, "policy.json")))

	// SBX-4: OS network is denied outright. A host allowlist is enforced by a
	// loopback proxy, which — when it exists — the run binds explicitly by its own
	// exact socket path or port. The OS profile never punches a general hole: a
	// blanket localhost or unix-socket allow would reach the Docker socket and
	// every other local service, which is a wider grant than the allowlist asks
	// for. So an allowlist does not change the profile; it changes what the proxy
	// forwards.
	b.WriteString("(deny network*)\n")
	// The one exception: the allowlist proxy's exact loopback port, when a policy
	// allows hosts. Later rules take precedence in SBPL.
	if net.ProxyAddr != "" {
		if _, port, err := netSplit(net.ProxyAddr); err == nil {
			b.WriteString(fmt.Sprintf("(allow network-outbound (remote ip \"localhost:%s\"))\n", port))
		}
	}
	return b.String()
}

// BwrapArgs builds the bubblewrap argv prefix (SBX-1). HOME is never bound, so the
// credential paths are absent from the sandbox (SBX-3) without explicit deny
// rules. The workspace is bound read-write with its guardrail paths rebound
// read-only (SBX-2). The network namespace is always unshared (SBX-4); a host
// allowlist is served by a loopback proxy on a bound unix socket, not by sharing
// the host network. TIOCSTI terminal injection and privilege escalation are shut
// off with --new-session, --unshare-user-try and --cap-drop ALL.
func BwrapArgs(workspace, home string, net NetworkPolicy) []string {
	args := []string{
		"bwrap",
		"--ro-bind", "/usr", "/usr",
		"--ro-bind", "/bin", "/bin",
		"--ro-bind", "/lib", "/lib",
		"--ro-bind-try", "/lib64", "/lib64",
		"--ro-bind-try", "/etc", "/etc",
		"--proc", "/proc",
		"--dev", "/dev",
		"--tmpfs", "/tmp",
		"--bind", workspace, workspace,
		// SBX-2: when the guardrail paths exist they are rebound read-only, so a
		// sandboxed command cannot rewrite .git or .gravity. When one is absent,
		// ro-bind-try skips it and the authoritative guard is the in-process
		// WriteDenied check (any .git path component, .gravity, policy.yaml), which
		// the edit engine applies regardless of the sandbox and which blocks
		// *creating* the path, not just writing an existing one.
		"--ro-bind-try", filepath.Join(workspace, ".git"), filepath.Join(workspace, ".git"),
		"--ro-bind-try", filepath.Join(workspace, ".gravity"), filepath.Join(workspace, ".gravity"),
		"--ro-bind-try", filepath.Join(workspace, ".mcp.json"), filepath.Join(workspace, ".mcp.json"),
		"--ro-bind-try", filepath.Join(workspace, "policy.yaml"), filepath.Join(workspace, "policy.yaml"),
		"--ro-bind-try", filepath.Join(workspace, "policy.json"), filepath.Join(workspace, "policy.json"),
		"--chdir", workspace,
		"--die-with-parent",
		"--new-session", // SBX: no controlling tty → no TIOCSTI injection
		"--unshare-pid",
		"--unshare-ipc",
		"--unshare-uts",
		"--unshare-user-try", // drop into a new user namespace where possible
		"--cap-drop", "ALL",
	}
	// SBX-4: the network namespace is always unshared; an allowlist is a proxy
	// concern, not a reason to share the host network.
	args = append(args, "--unshare-net")
	return args
}

// WrapCommand wraps a command argv for execution under the chosen sandbox state
// (SBX-1). For a full sandbox it returns the platform wrapper prefixed to argv.
// For the partial state it returns argv unchanged and inProcessLandlock=true,
// because Landlock+seccomp are applied to the child in a pre-exec step, not as an
// argv wrapper. For host-declared or none it returns argv unchanged. It refuses
// when commands are not allowed to run at all.
func WrapCommand(state State, workspace, home string, net NetworkPolicy, argv []string) (wrapped []string, inProcessLandlock bool, err error) {
	if len(argv) == 0 {
		return nil, false, fmt.Errorf("no command to wrap")
	}
	switch state {
	case StateBwrap:
		if runtime.GOOS == "darwin" {
			prof := SeatbeltProfile(workspace, home, net)
			return append([]string{"sandbox-exec", "-p", prof}, argv...), false, nil
		}
		return append(BwrapArgs(workspace, home, net), argv...), false, nil
	case StatePartial:
		return argv, true, nil // Landlock+seccomp applied in a pre-exec step
	case StateHostDeclared, StateNone:
		return argv, false, nil
	default:
		return nil, false, fmt.Errorf("cannot run a command under sandbox state %q", state)
	}
}

func netSplit(addr string) (string, string, error) { return gonet.SplitHostPort(addr) }
