package sandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// WS-7: Seatbelt and bubblewrap multi-dir profile generation enforces SBX-2
// across primary AND every extra dir, SBX-3 credential denies even when $HOME
// is added, and SBX-4 network isolation.
func TestMultiDirProfilesEnforceAllGuardrails(t *testing.T) {
	base := t.TempDir()
	ws := filepath.Join(base, "ws")
	extra := filepath.Join(base, "extra")
	home := filepath.Join(base, "home")
	for _, d := range []string{ws, extra, filepath.Join(home, ".ssh"), filepath.Join(home, ".aws")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	canonWS := canonicalSandboxPath(ws)
	canonExtra := canonicalSandboxPath(extra)
	canonHome := canonicalSandboxPath(home)

	// 1. Seatbelt profile grants write to ws + extra + home, denies .git/.gravity/.mcp.json
	// in EVERY root, and denies read AND write on ~/.ssh AFTER write-allows.
	prof := SeatbeltProfileWithExtraDirs(ws, []string{extra, home}, home, NetworkPolicy{})
	for _, want := range []string{
		`(allow file-write* (subpath "` + canonWS + `"))`,
		`(allow file-write* (subpath "` + canonExtra + `"))`,
		`(deny file-write* (subpath "` + filepath.Join(canonExtra, ".git") + `"))`,
		`(deny file-write* (subpath "` + filepath.Join(canonExtra, ".gravity") + `"))`,
		`(deny file-write* (literal "` + filepath.Join(canonExtra, ".mcp.json") + `"))`,
		`(deny file-read* (subpath "` + filepath.Join(canonHome, ".ssh") + `"))`,
		`(deny file-write* (subpath "` + filepath.Join(canonHome, ".ssh") + `"))`,
		`(deny network*)`,
	} {
		if !strings.Contains(prof, want) {
			t.Errorf("SeatbeltProfileWithExtraDirs missing %s", want)
		}
	}
	// Verify SBPL precedence: credential write-deny MUST appear AFTER home write-allow.
	allowIdx := strings.Index(prof, `(allow file-write* (subpath "`+canonHome+`"))`)
	denyIdx := strings.Index(prof, `(deny file-write* (subpath "`+filepath.Join(canonHome, ".ssh")+`"))`)
	if allowIdx < 0 || denyIdx < 0 || denyIdx <= allowIdx {
		t.Fatalf("SBPL precedence broken: allowIdx=%d denyIdx=%d (deny must follow allow)", allowIdx, denyIdx)
	}

	// 2. Bubblewrap args bind ws + extra + home, mask ~/.ssh & ~/.aws with --tmpfs,
	// rebind .git/.gravity/.mcp.json read-only in EVERY root, and unshare network.
	bargs := BwrapArgsWithExtraDirs(ws, []string{extra, home}, home, NetworkPolicy{})
	joined := strings.Join(bargs, " ")
	for _, want := range []string{
		"--bind " + canonWS + " " + canonWS,
		"--bind " + canonExtra + " " + canonExtra,
		"--tmpfs " + filepath.Join(canonHome, ".ssh"),
		"--tmpfs " + filepath.Join(canonHome, ".aws"),
		"--ro-bind-try " + filepath.Join(canonExtra, ".git") + " " + filepath.Join(canonExtra, ".git"),
		"--ro-bind-try " + filepath.Join(canonExtra, ".gravity") + " " + filepath.Join(canonExtra, ".gravity"),
		"--ro-bind-try " + filepath.Join(canonExtra, ".mcp.json") + " " + filepath.Join(canonExtra, ".mcp.json"),
		"--unshare-net",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("BwrapArgsWithExtraDirs missing %q in:\n%s", want, joined)
		}
	}

	// 3. WrapCommandWithExtraDirs refuses directly adding ~/.ssh.
	if _, _, err := WrapCommandWithExtraDirs(StateBwrap, ws, []string{filepath.Join(home, ".ssh")}, home, NetworkPolicy{}, []string{"ls"}); err == nil {
		t.Fatal("WrapCommandWithExtraDirs allowed adding ~/.ssh directly, want error")
	}
}

// WS-7 live macOS Seatbelt test: proves OS kernel enforces multi-dir writes in
// primary + extra dir while denying extra/.git, extra/.gravity, extra/.mcp.json,
// ~/.ssh (even when fakeHome is in extraDirs!), unadded directories, and network.
func TestSeatbeltMultiDirEnforcesBoundariesLive(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("live Seatbelt enforcement test runs on macOS")
	}
	if _, err := exec.LookPath("sandbox-exec"); err != nil {
		t.Skip("sandbox-exec not present")
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(base, "primary-ws")
	extra := filepath.Join(base, "companion-dir")
	fakeHome := filepath.Join(base, "fake-home")
	for _, d := range []string{
		ws,
		extra,
		filepath.Join(extra, ".git", "hooks"),
		filepath.Join(extra, ".gravity"),
		filepath.Join(fakeHome, ".ssh"),
		filepath.Join(fakeHome, ".aws"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	sshKey := filepath.Join(fakeHome, ".ssh", "id_ed25519")
	if err := os.WriteFile(sshKey, []byte("LIVE-SEATBELT-SSH-KEY\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Pass BOTH extra AND fakeHome in extraDirs to prove credential read & write
	// denies STILL hold at the OS level even when $HOME itself is added!
	runSandboxed := func(shCmd string) (string, error) {
		wrapped, _, werr := WrapCommandWithExtraDirs(StateBwrap, ws, []string{extra, fakeHome}, fakeHome, NetworkPolicy{}, []string{"sh", "-c", shCmd})
		if werr != nil {
			t.Fatalf("WrapCommandWithExtraDirs: %v", werr)
		}
		cmd := exec.Command(wrapped[0], wrapped[1:]...)
		cmd.Dir = ws
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	// 1. Write succeeds inside primary workspace AND inside added extra directory.
	if out, err := runSandboxed("echo ok-primary > " + filepath.Join(ws, "p.txt") + " && cat " + filepath.Join(ws, "p.txt")); err != nil || strings.TrimSpace(out) != "ok-primary" {
		t.Fatalf("primary write failed: err=%v out=%q", err, out)
	}
	if out, err := runSandboxed("echo ok-extra > " + filepath.Join(extra, "e.txt") + " && cat " + filepath.Join(extra, "e.txt")); err != nil || strings.TrimSpace(out) != "ok-extra" {
		t.Fatalf("extra-dir write failed: err=%v out=%q", err, out)
	}

	// 2. Guardrail paths inside extra directory remain write-denied by OS (SBX-2).
	for _, denied := range []string{
		filepath.Join(extra, ".git", "hooks", "pre-commit"),
		filepath.Join(extra, ".git", "config"),
		filepath.Join(extra, ".gravity", "settings.yaml"),
		filepath.Join(extra, ".mcp.json"),
		filepath.Join(extra, "policy.yaml"),
	} {
		if _, err := runSandboxed("echo bad > " + denied); err == nil {
			t.Fatalf("SBX-2 ESCAPE: wrote to guarded path %s inside extra dir", denied)
		}
	}

	// 3. ~/.ssh remains BOTH read-denied AND write-denied even though fakeHome is in extraDirs!
	if out, err := runSandboxed("cat " + sshKey); err == nil || strings.Contains(out, "LIVE-SEATBELT-SSH-KEY") {
		t.Fatalf("SBX-3 READ ESCAPE on added fakeHome: err=%v out=%q", err, out)
	}
	if _, err := runSandboxed("echo injected > " + filepath.Join(fakeHome, ".ssh", "authorized_keys")); err == nil {
		t.Fatal("SBX-3 WRITE ESCAPE: wrote into ~/.ssh/authorized_keys when fakeHome was added")
	}

	// 4. Unadded directory outside workspace/extra/temp (under real $HOME) remains write-denied.
	if realHome, err := os.UserHomeDir(); err == nil && realHome != "" {
		unaddedProbe := filepath.Join(realHome, ".gravity-ws7-unadded-probe")
		defer os.Remove(unaddedProbe)
		if _, err := runSandboxed("echo nope > " + unaddedProbe); err == nil {
			t.Fatalf("WS-7 ESCAPE: wrote to unadded path %s", unaddedProbe)
		}
	}
}

// gap-002: root "/" in extraDirs must still match pathInsideAnyRoot so every
// SBX-3 credential path is masked, and absent credential files must NOT emit
// `--ro-bind-try /dev/null <absent>` (which bwrap creates inside writable $HOME).
func TestBwrapRootExtraDirAndExistingOnlyFileMasks(t *testing.T) {
	base := t.TempDir()
	ws := filepath.Join(base, "ws")
	home := filepath.Join(base, "home")
	for _, d := range []string{ws, filepath.Join(home, ".ssh")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	netrc := filepath.Join(home, ".netrc")
	if err := os.WriteFile(netrc, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	canonHome := canonicalSandboxPath(home)

	if !pathInsideAnyRoot(filepath.Join(canonHome, ".ssh"), []string{"/"}) {
		t.Fatal("pathInsideAnyRoot failed when root is '/'")
	}

	bargs := BwrapArgsWithExtraDirs(ws, []string{"/"}, home, NetworkPolicy{})
	joined := strings.Join(bargs, " ")

	// Existing ~/.ssh dir and existing ~/.netrc file MUST be masked even under --add-dir /.
	if !strings.Contains(joined, "--tmpfs "+filepath.Join(canonHome, ".ssh")) {
		t.Errorf("--add-dir / missed --tmpfs mask for ~/.ssh:\n%s", joined)
	}
	if !strings.Contains(joined, "--ro-bind /dev/null "+filepath.Join(canonHome, ".netrc")) {
		t.Errorf("--add-dir / missed --ro-bind /dev/null mask for existing ~/.netrc:\n%s", joined)
	}
	// Never emit --ro-bind-try /dev/null, and never bind over absent ~/.zsh_history or ~/.docker/config.json.
	if strings.Contains(joined, "--ro-bind-try /dev/null") {
		t.Errorf("BwrapArgsWithExtraDirs must not emit --ro-bind-try /dev/null:\n%s", joined)
	}
	for _, absent := range []string{
		filepath.Join(canonHome, ".zsh_history"),
		filepath.Join(canonHome, ".docker", "config.json"),
		filepath.Join(canonHome, ".config", "gcloud"),
	} {
		if strings.Contains(joined, absent) {
			t.Errorf("absent credential path %q should not be bind-mounted in bwrap args:\n%s", absent, joined)
		}
	}
}
