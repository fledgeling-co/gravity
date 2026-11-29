package edit

import (
	"os"
	"path/filepath"
	"testing"
)

// TestAtomicWritePreservesModeAndLeavesNoTemp: replacing a file keeps its
// existing permission bits, a new file is created owner-only, and no temp file
// is left behind (EDIT-4, b8-012).
func TestAtomicWritePreservesModeAndLeavesNoTemp(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "run.sh")
	if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(exe, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := atomicWrite(exe, []byte("#!/bin/sh\necho hi\n")); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(exe); err != nil || fi.Mode().Perm() != 0o755 {
		t.Fatalf("replaced file mode = %v (err %v), want 0755 preserved", fi.Mode().Perm(), err)
	}

	fresh := filepath.Join(dir, "new.txt")
	if err := atomicWrite(fresh, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(fresh); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("new file mode = %v (err %v), want 0600", fi.Mode().Perm(), err)
	}

	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(ents) != 2 {
		t.Fatalf("dir holds %d entries, want 2 (temp file leaked?)", len(ents))
	}
}
