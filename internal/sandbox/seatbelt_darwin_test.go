//go:build darwin

package sandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestSeatbeltEnforcesBoundariesLive invokes real macOS sandbox-exec with
// Gravity's SeatbeltProfile to prove OS-level enforcement of SBX-1, SBX-2,
// SBX-3, and SBX-4 (not just profile string generation).
func TestSeatbeltEnforcesBoundariesLive(t *testing.T) {
	if _, err := exec.LookPath("sandbox-exec"); err != nil {
		t.Skip("sandbox-exec not present")
	}
	// Resolve symlinks (/var -> /private/var) so Seatbelt subpath rules match real paths.
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(base, "ws")
	fakeHome := filepath.Join(base, "home")
	for _, d := range []string{
		ws,
		filepath.Join(ws, ".git", "hooks"),
		filepath.Join(ws, ".gravity"),
		filepath.Join(fakeHome, ".ssh"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	secretPath := filepath.Join(fakeHome, ".ssh", "id_ed25519")
	if err := os.WriteFile(secretPath, []byte("PRIVATE-SSH-TEST-KEY\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	runSandboxed := func(shCmd string) (string, error) {
		wrapped, _, werr := WrapCommand(StateBwrap, ws, fakeHome, NetworkPolicy{}, []string{"sh", "-c", shCmd})
		if werr != nil {
			t.Fatalf("WrapCommand: %v", werr)
		}
		cmd := exec.Command(wrapped[0], wrapped[1:]...)
		cmd.Dir = ws
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	// 1. Writing inside workspace succeeds (SBX-1).
	if out, err := runSandboxed("echo ok > allowed.txt && cat allowed.txt"); err != nil || strings.TrimSpace(out) != "ok" {
		t.Fatalf("workspace write failed: err=%v out=%q", err, out)
	}

	// 2. Writing outside workspace and temp dirs (e.g. under $HOME) is denied by OS (SBX-1).
	if realHome, err := os.UserHomeDir(); err == nil && realHome != "" {
		outsideFile := filepath.Join(realHome, ".gravity-seatbelt-escape-probe")
		defer os.Remove(outsideFile)
		if _, err := runSandboxed("echo nope > " + outsideFile); err == nil {
			t.Fatalf("SBX-1 ESCAPE: wrote outside workspace to %s", outsideFile)
		}
	}

	// 3. Writing inside .git/hooks, .gravity, .mcp.json, and policy.yaml is denied by OS (SBX-2),
	// including creating guarded files that do not yet exist.
	if _, err := runSandboxed("echo hook > .git/hooks/pre-commit"); err == nil {
		t.Fatal("SBX-2 ESCAPE: wrote to .git/hooks/pre-commit")
	}
	if _, err := runSandboxed("echo bad > .gravity/settings.yaml"); err == nil {
		t.Fatal("SBX-2 ESCAPE: wrote to .gravity/settings.yaml")
	}
	if _, err := runSandboxed("echo '{}' > .mcp.json"); err == nil {
		t.Fatal("SBX-2 ESCAPE: created .mcp.json from sandboxed shell")
	}
	if _, err := runSandboxed("echo 'rules: []' > policy.yaml"); err == nil {
		t.Fatal("SBX-2 ESCAPE: created policy.yaml from sandboxed shell")
	}

	// 4. Reading credential paths under home (~/.ssh) is denied by OS (SBX-3).
	if out, err := runSandboxed("cat " + secretPath); err == nil || strings.Contains(out, "PRIVATE-SSH-TEST-KEY") {
		t.Fatalf("SBX-3 ESCAPE: read denied credential path %s: err=%v out=%q", secretPath, err, out)
	}

	// 5. Outbound network is denied by OS when NetworkPolicy is empty (SBX-4).
	if _, err := runSandboxed("python3 -c 'import socket; s=socket.create_connection((\"1.1.1.1\", 80), timeout=1)'"); err == nil {
		t.Fatal("SBX-4 ESCAPE: outbound network succeeded with network off")
	}
}
