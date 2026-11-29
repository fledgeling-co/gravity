package sandbox

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Multi-directory OS sandbox profiles for repeatable `--add-dir` (PRD v2 WS-7).
//
// Extends macOS Seatbelt SBPL and Linux bubblewrap wrappers to grant write
// access to primary workspace + explicitly added companion directories while:
//   - denying writes to `.git`, `.gravity`, `.mcp.json`, `policy.yaml`, and
//     `policy.json` in EVERY authorized root (SBX-2),
//   - denying reads AND writes to ALL SBX-3 credential paths (under both raw
//     home and symlink-resolved home, even if `$HOME` itself is an added dir!),
//   - keeping OS network denied / unshared (SBX-4).

// SeatbeltProfileWithExtraDirs builds a macOS Seatbelt SBPL profile granting
// write access to workspace plus extraDirs while enforcing SBX-2, SBX-3, SBX-4
// across every root (WS-7).
func SeatbeltProfileWithExtraDirs(workspace string, extraDirs []string, home string, net NetworkPolicy) string {
	roots := normalizeSandboxRoots(workspace, extraDirs, home)
	denyPaths := allCredentialDenyPaths(home)

	var b strings.Builder
	b.WriteString("(version 1)\n(deny default)\n")
	b.WriteString("(allow process-exec)\n(allow process-fork)\n(allow sysctl-read)\n")

	b.WriteString("(allow file-read*)\n")
	// SBX-3: credential and history paths are never readable, even under a
	// blanket read allow or when $HOME is added via --add-dir.
	for _, p := range denyPaths {
		b.WriteString(fmt.Sprintf("(deny file-read* (subpath %q))\n", p))
	}

	// Grant write access to primary workspace + validated extra dirs + temp dirs.
	for _, r := range roots {
		b.WriteString(fmt.Sprintf("(allow file-write* (subpath %q))\n", r))
	}
	b.WriteString("(allow file-write* (subpath \"/dev\") (subpath \"/private/tmp\") (subpath \"/private/var/folders\"))\n")

	// SBX-3 write protection: placed AFTER all write allows so even `--add-dir $HOME`
	// can never overwrite ~/.ssh, ~/.aws, ~/.config/gcloud, keychains, or shell history.
	for _, p := range denyPaths {
		b.WriteString(fmt.Sprintf("(deny file-write* (subpath %q))\n", p))
	}

	// SBX-2: guardrail paths stay read-only across primary AND every extra dir
	// (including paths not yet created, case-insensitive for APFS).
	b.WriteString(`(deny file-write* (regex #"(^|/)\.[gG][iI][tT](/|$)"))` + "\n")
	b.WriteString(`(deny file-write* (regex #"(^|/)\.[gG][rR][aA][vV][iI][tT][yY](/|$)"))` + "\n")
	b.WriteString(`(deny file-write* (regex #"(^|/)\.[mM][cC][pP]\.[jJ][sS][oO][nN]$"))` + "\n")
	b.WriteString(`(deny file-write* (regex #"(^|/)[pP][oO][lL][iI][cC][yY]\.([yY][aA][mM][lL]|[jJ][sS][oO][nN])$"))` + "\n")
	for _, r := range roots {
		b.WriteString(fmt.Sprintf("(deny file-write* (subpath %q))\n", filepath.Join(r, ".gravity")))
		b.WriteString(fmt.Sprintf("(deny file-write* (subpath %q))\n", filepath.Join(r, ".git")))
		b.WriteString(fmt.Sprintf("(deny file-write* (literal %q))\n", filepath.Join(r, ".mcp.json")))
		b.WriteString(fmt.Sprintf("(deny file-write* (literal %q))\n", filepath.Join(r, "policy.yaml")))
		b.WriteString(fmt.Sprintf("(deny file-write* (literal %q))\n", filepath.Join(r, "policy.json")))
	}

	// SBX-4: OS network stays denied; loopback proxy port allowed only when configured.
	b.WriteString("(deny network*)\n")
	if net.ProxyAddr != "" {
		if _, port, err := netSplit(net.ProxyAddr); err == nil {
			b.WriteString(fmt.Sprintf("(allow network-outbound (remote ip \"localhost:%s\"))\n", port))
		}
	}
	return b.String()
}

// BwrapArgsWithExtraDirs builds the Linux bubblewrap argv prefix binding
// primary workspace + extraDirs read-write while rebinding guardrail paths
// read-only in EVERY root and masking any SBX-3 credential paths that fall
// inside a bound root (WS-7).
func BwrapArgsWithExtraDirs(workspace string, extraDirs []string, home string, net NetworkPolicy) []string {
	roots := normalizeSandboxRoots(workspace, extraDirs, home)
	primary := workspace
	if len(roots) > 0 {
		primary = roots[0]
	}
	denyPaths := allCredentialDenyPaths(home)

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
	}

	// Bind primary + all validated extra directories read-write.
	for _, r := range roots {
		args = append(args, "--bind", r, r)
	}

	// SBX-3: if any bound root contains a credential path (e.g. --add-dir $HOME
	// or --add-dir /), mask it on top of the bind so host credentials are neither
	// readable nor writable. Check host existence with os.Lstat before emitting
	// `--ro-bind /dev/null <cred>` because bwrap's `--ro-bind-try` only checks
	// SRC (`/dev/null`, always present) and would otherwise create empty files in
	// writable `$HOME` or fail startup on absent parent dirs.
	masked := map[string]bool{}
	for _, cred := range denyPaths {
		if !pathInsideAnyRoot(cred, roots) {
			continue
		}
		// Prefer canonical path (resolving symlinked $HOME parents like /var -> /private/var)
		// so bwrap binds onto the real path once without duplicate mounts.
		target := canonicalSandboxPath(cred)
		if target == cred {
			// For absent leaves under a symlinked parent dir, resolve the parent dir too.
			dirCanon := canonicalSandboxPath(filepath.Dir(cred))
			target = filepath.Join(dirCanon, filepath.Base(cred))
		}
		if !pathInsideAnyRoot(target, roots) {
			target = cred
		}
		if masked[target] {
			continue
		}
		fi, err := os.Lstat(target)
		if err == nil {
			masked[target] = true
			if fi.IsDir() {
				args = append(args, "--tmpfs", target)
				continue
			}
			if fi.Mode()&os.ModeSymlink != 0 {
				if sfi, serr := os.Stat(target); serr == nil {
					if sfi.IsDir() {
						args = append(args, "--tmpfs", target)
					} else {
						args = append(args, "--ro-bind", "/dev/null", target)
					}
				}
				continue
			}
			args = append(args, "--ro-bind", "/dev/null", target)
			continue
		}
		// Absent credential directory: mount --tmpfs only when its parent
		// directory exists so a sandboxed command cannot create ~/.ssh inside a
		// writable $HOME bind without bwrap failing on missing intermediate dirs.
		if isCredentialDirPath(target) {
			if pfi, perr := os.Stat(filepath.Dir(target)); perr == nil && pfi.IsDir() {
				masked[target] = true
				args = append(args, "--tmpfs", target)
			}
		}
	}

	// SBX-2: rebind guardrail paths read-only in EVERY authorized root.
	for _, r := range roots {
		args = append(args,
			"--ro-bind-try", filepath.Join(r, ".git"), filepath.Join(r, ".git"),
			"--ro-bind-try", filepath.Join(r, ".gravity"), filepath.Join(r, ".gravity"),
			"--ro-bind-try", filepath.Join(r, ".mcp.json"), filepath.Join(r, ".mcp.json"),
			"--ro-bind-try", filepath.Join(r, "policy.yaml"), filepath.Join(r, "policy.yaml"),
			"--ro-bind-try", filepath.Join(r, "policy.json"), filepath.Join(r, "policy.json"),
		)
	}

	args = append(args,
		"--chdir", primary,
		"--die-with-parent",
		"--new-session",
		"--unshare-pid",
		"--unshare-ipc",
		"--unshare-uts",
		"--unshare-user-try",
		"--cap-drop", "ALL",
		"--unshare-net",
	)
	return args
}

// WrapCommandWithExtraDirs wraps argv for execution under state with write
// access to workspace plus extraDirs (`--add-dir`), refusing any extraDir that
// directly targets an SBX-3 credential path (WS-7, SBX-1..4).
func WrapCommandWithExtraDirs(state State, workspace string, extraDirs []string, home string, net NetworkPolicy, argv []string) (wrapped []string, inProcessLandlock bool, err error) {
	if len(argv) == 0 {
		return nil, false, fmt.Errorf("no command to wrap")
	}
	for _, extra := range extraDirs {
		extra = strings.TrimSpace(extra)
		if extra == "" {
			continue
		}
		canon := canonicalSandboxPath(extra)
		if isDeniedUnderHomes(canon, home) {
			return nil, false, fmt.Errorf("extra directory %q targets a protected credential path (SBX-3)", extra)
		}
	}
	switch state {
	case StateBwrap:
		if runtime.GOOS == "darwin" {
			prof := SeatbeltProfileWithExtraDirs(workspace, extraDirs, home, net)
			return append([]string{"sandbox-exec", "-p", prof, "--"}, argv...), false, nil
		}
		return append(append(BwrapArgsWithExtraDirs(workspace, extraDirs, home, net), "--"), argv...), false, nil
	case StatePartial:
		return argv, true, nil
	case StateHostDeclared, StateNone:
		return argv, false, nil
	default:
		return nil, false, fmt.Errorf("cannot run a command under sandbox state %q", state)
	}
}

func normalizeSandboxRoots(workspace string, extraDirs []string, home string) []string {
	seen := map[string]bool{}
	var roots []string
	add := func(dir string, skipDenied bool) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		canon := canonicalSandboxPath(dir)
		if skipDenied && isDeniedUnderHomes(canon, home) {
			return
		}
		if seen[canon] {
			return
		}
		seen[canon] = true
		roots = append(roots, canon)
	}
	add(workspace, false)
	for _, d := range extraDirs {
		add(d, true)
	}
	return roots
}

func allCredentialDenyPaths(home string) []string {
	seen := map[string]bool{}
	var out []string
	addFor := func(h string) {
		if strings.TrimSpace(h) == "" {
			return
		}
		for _, p := range ReadDenyPaths(h) {
			p = filepath.Clean(p)
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	if strings.TrimSpace(home) != "" {
		cleanHome := filepath.Clean(home)
		addFor(cleanHome)
		if realHome, err := filepath.EvalSymlinks(cleanHome); err == nil {
			realHome = filepath.Clean(realHome)
			if realHome != cleanHome {
				addFor(realHome)
			}
		}
	} else {
		// Still protect system-wide keychains even when home is unset.
		out = append(out, "/Library/Keychains")
	}
	return out
}

func isDeniedUnderHomes(absPath, home string) bool {
	if strings.TrimSpace(home) == "" {
		return ReadDenied(absPath, "")
	}
	cleanHome := filepath.Clean(home)
	if ReadDenied(absPath, cleanHome) {
		return true
	}
	if realHome, err := filepath.EvalSymlinks(cleanHome); err == nil {
		realHome = filepath.Clean(realHome)
		if realHome != cleanHome && ReadDenied(absPath, realHome) {
			return true
		}
	}
	return false
}

func canonicalSandboxPath(p string) string {
	p = filepath.Clean(p)
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return filepath.Clean(real)
	}
	return p
}

func pathInsideAnyRoot(target string, roots []string) bool {
	t := strings.ToLower(filepath.Clean(target))
	sep := string(os.PathSeparator)
	for _, r := range roots {
		rc := strings.ToLower(filepath.Clean(r))
		if rc == sep {
			if strings.HasPrefix(t, sep) {
				return true
			}
			continue
		}
		if t == rc || strings.HasPrefix(t, rc+sep) {
			return true
		}
	}
	return false
}

func isCredentialDirPath(p string) bool {
	if fi, err := os.Stat(p); err == nil {
		return fi.IsDir()
	}
	base := strings.ToLower(filepath.Base(p))
	switch base {
	case ".ssh", ".aws", "gcloud", ".gnupg", ".kube", "keychains":
		return true
	default:
		return false
	}
}
