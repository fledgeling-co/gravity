package workspace

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/errs"
)

func TestResolveWithin(t *testing.T) {
	ws, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// a relative path inside the root resolves
	got, err := ws.Resolve("sub/file.txt")
	if err != nil {
		t.Fatalf("in-workspace path refused: %v", err)
	}
	if !strings.HasPrefix(got, ws.Root) {
		t.Errorf("resolved %q not under root %q", got, ws.Root)
	}
	// an escaping path is refused
	_, err = ws.Resolve("../../etc/passwd")
	assertReason(t, err, errs.ReasonPathOutsideWorkspace)
}

// WS-5: a symlink that points outside the workspace is refused.
func TestResolveSymlinkEscape(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	outside := filepath.Join(base, "outside")
	os.MkdirAll(root, 0o700)
	os.MkdirAll(outside, 0o700)
	os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("x"), 0o600)
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	ws, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	_, err = ws.Resolve("link/secret.txt")
	assertReason(t, err, errs.ReasonPathOutsideWorkspace)
}

func TestTempDirAllowed(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	tmp := filepath.Join(base, "tmp")
	os.MkdirAll(root, 0o700)
	os.MkdirAll(tmp, 0o700)
	ws, _ := New(root)
	ws.TempDir = tmp
	if _, err := ws.Resolve(filepath.Join(tmp, "scratch.txt")); err != nil {
		t.Errorf("temp dir path refused: %v", err)
	}
}

func TestIsBinary(t *testing.T) {
	if !IsBinary([]byte("abc\x00def")) {
		t.Error("null byte should read as binary")
	}
	if IsBinary([]byte("plain text, no nulls")) {
		t.Error("text misread as binary")
	}
}

func TestViewBinaryAndSize(t *testing.T) {
	root := t.TempDir()
	ws, _ := New(root)

	// binary file → not shown as text
	os.WriteFile(filepath.Join(root, "bin"), []byte("ELF\x00\x01\x02"), 0o600)
	fv, err := ws.View("bin")
	if err != nil {
		t.Fatal(err)
	}
	if !fv.Binary || fv.Content != "" {
		t.Errorf("binary view wrong: %+v", fv)
	}

	// small text → whole content with a line count
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("one\ntwo\nthree"), 0o600)
	fv, _ = ws.View("a.txt")
	if fv.Binary || fv.Truncated || fv.Content == "" || fv.Lines != 3 {
		t.Errorf("text view wrong: %+v", fv)
	}

	// over the ceiling → head+tail, truncated
	ws.MaxFileBytes = 16
	big := strings.Repeat("line\n", 100)
	os.WriteFile(filepath.Join(root, "big.txt"), []byte(big), 0o600)
	fv, _ = ws.View("big.txt")
	if !fv.Truncated || fv.Head == "" || fv.Note == "" {
		t.Errorf("size-ceiling view wrong: %+v", fv)
	}
	if fv.Content != "" {
		t.Error("truncated view should not carry whole content")
	}
}

func assertReason(t *testing.T, err error, want errs.Reason) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error with reason %s, got nil", want)
	}
	var ge *errs.Error
	if !errors.As(err, &ge) {
		t.Fatalf("error is not *errs.Error: %v", err)
	}
	if ge.Reason != want {
		t.Errorf("reason = %s, want %s", ge.Reason, want)
	}
}
