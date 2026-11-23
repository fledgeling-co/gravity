package sandbox

import (
	"fmt"
	"runtime"
	"strings"
)

// OS sandbox command wrapping (SBX-1). Model-issued commands run in an OS sandbox
// by default: a Seatbelt profile via sandbox-exec on macOS, bubblewrap (plus
// Landlock and seccomp) on Linux. This file builds the wrapper argv and the
// Seatbelt profile deterministically; the platform tools consume them. Network is
// off unless the NetworkPolicy allows hosts (SBX-4), and only the workspace is
// writable (SBX-2/3 govern the always-denied paths within it).

// SeatbeltProfile builds a macOS Seatbelt profile (SBX-1). It denies everything
// by default, allows process execution and reads, allows writes only under the
// workspace, and allows network only when the policy enables it (SBX-4).
func SeatbeltProfile(workspace string, net NetworkPolicy) string {
	var b strings.Builder
	b.WriteString("(version 1)\n(deny default)\n")
	b.WriteString("(allow process-exec)\n(allow process-fork)\n")
	b.WriteString("(allow file-read*)\n")
	b.WriteString("(allow sysctl-read)\n")
	b.WriteString(fmt.Sprintf("(allow file-write* (subpath %q))\n", workspace))
	b.WriteString("(allow file-write* (subpath \"/dev\") (subpath \"/private/tmp\") (subpath \"/private/var/folders\"))\n")
	if net.NetworkEnabled() {
		b.WriteString("(allow network*)\n") // host filtering is enforced at the policy layer
	} else {
		b.WriteString("(deny network*)\n")
	}
	return b.String()
}

// BwrapArgs builds the bubblewrap argv prefix (SBX-1). It makes the root
// read-only, binds the workspace read-write, drops into a new namespace, and
// unshares the network namespace when network is off (SBX-4). The caller appends
// the command and its args.
func BwrapArgs(workspace string, net NetworkPolicy) []string {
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
		"--chdir", workspace,
		"--die-with-parent",
		"--unshare-pid",
		"--unshare-ipc",
		"--unshare-uts",
	}
	if !net.NetworkEnabled() {
		args = append(args, "--unshare-net") // no network namespace at all (SBX-4)
	}
	return args
}

// WrapCommand wraps a command argv for execution under the chosen sandbox state
// (SBX-1). For a full sandbox it returns the platform wrapper prefixed to argv.
// For the partial state it returns argv unchanged and inProcessLandlock=true,
// because Landlock+seccomp are applied to the child in a pre-exec step, not as an
// argv wrapper. For host-declared or none it returns argv unchanged. It refuses
// when commands are not allowed to run at all.
func WrapCommand(state State, workspace string, net NetworkPolicy, argv []string) (wrapped []string, inProcessLandlock bool, err error) {
	if len(argv) == 0 {
		return nil, false, fmt.Errorf("no command to wrap")
	}
	switch state {
	case StateBwrap:
		if runtime.GOOS == "darwin" {
			prof := SeatbeltProfile(workspace, net)
			return append([]string{"sandbox-exec", "-p", prof}, argv...), false, nil
		}
		return append(BwrapArgs(workspace, net), argv...), false, nil
	case StatePartial:
		return argv, true, nil // Landlock+seccomp applied in a pre-exec step
	case StateHostDeclared, StateNone:
		return argv, false, nil
	default:
		return nil, false, fmt.Errorf("cannot run a command under sandbox state %q", state)
	}
}
