package sandbox

import (
	"fmt"
	gonet "net"
	"runtime"
)

// OS sandbox command wrapping (SBX-1). Model-issued commands run in an OS sandbox
// by default: a Seatbelt profile via sandbox-exec on macOS, bubblewrap (plus
// Landlock and seccomp) on Linux. The profile encodes the same deny rules as the
// in-process checks — only the workspace is writable and the credential paths are
// unreadable and unwritable (SBX-2/3) — and OS network stays off (SBX-4); a host
// allowlist is enforced by a loopback proxy, not by opening the sandbox.

// SeatbeltProfile builds a macOS Seatbelt profile (SBX-1) by delegating to
// SeatbeltProfileWithExtraDirs so single-directory runs share symlink
// canonicalization and SBX-3 read/write credential denies.
func SeatbeltProfile(workspace, home string, net NetworkPolicy) string {
	return SeatbeltProfileWithExtraDirs(workspace, nil, home, net)
}

// BwrapArgs builds the bubblewrap argv prefix (SBX-1) by delegating to
// BwrapArgsWithExtraDirs so single-directory runs (including when workspace is
// $HOME or an ancestor) share canonicalization and SBX-3 credential masking.
func BwrapArgs(workspace, home string, net NetworkPolicy) []string {
	return BwrapArgsWithExtraDirs(workspace, nil, home, net)
}

// WrapCommand wraps a command argv for execution under the chosen sandbox state
// (SBX-1). For a full sandbox it returns the platform wrapper prefixed to argv
// with a "--" end-of-options terminator so a leading-dash argv[0] can never
// inject flags into sandbox-exec or bwrap. For the partial state it returns
// argv unchanged and inProcessLandlock=true, because Landlock+seccomp are
// applied to the child in a pre-exec step, not as an argv wrapper. For
// host-declared or none it returns argv unchanged. It refuses when commands are
// not allowed to run at all.
func WrapCommand(state State, workspace, home string, net NetworkPolicy, argv []string) (wrapped []string, inProcessLandlock bool, err error) {
	if len(argv) == 0 {
		return nil, false, fmt.Errorf("no command to wrap")
	}
	switch state {
	case StateBwrap:
		if runtime.GOOS == "darwin" {
			prof := SeatbeltProfile(workspace, home, net)
			return append([]string{"sandbox-exec", "-p", prof, "--"}, argv...), false, nil
		}
		return append(append(BwrapArgs(workspace, home, net), "--"), argv...), false, nil
	case StatePartial:
		return argv, true, nil // Landlock+seccomp applied in a pre-exec step
	case StateHostDeclared, StateNone:
		return argv, false, nil
	default:
		return nil, false, fmt.Errorf("cannot run a command under sandbox state %q", state)
	}
}

func netSplit(addr string) (string, string, error) { return gonet.SplitHostPort(addr) }
