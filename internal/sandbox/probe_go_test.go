package sandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// SBX-1 usability: a verification command (go test) must still run inside the
// sandbox, or the completion gate (LOOP-6) can never be satisfied in auto mode.
func TestGoTestRunsInsideSandbox(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("Seatbelt probe is macOS-only")
	}
	if _, err := exec.LookPath("sandbox-exec"); err != nil {
		t.Skip("sandbox-exec not available")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go not on PATH")
	}
	ws := t.TempDir()
	os.WriteFile(filepath.Join(ws, "go.mod"), []byte("module sbtest\ngo 1.26\n"), 0o644)
	os.WriteFile(filepath.Join(ws, "a_test.go"), []byte("package sbtest\nimport \"testing\"\nfunc TestOK(t *testing.T) {}\n"), 0o644)
	home, _ := os.UserHomeDir()

	argv, _, err := WrapCommand(StateBwrap, ws, home, NetworkPolicy{}, []string{"sh", "-c", "go test ./..."})
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command(argv[0], argv[1:]...)
	c.Dir = ws
	out, err := c.CombinedOutput()
	if err != nil {
		t.Fatalf("go test failed inside the sandbox: %v\n%s", err, out)
	}
}
