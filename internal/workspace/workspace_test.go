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

// WS-5 / b1-001: dangling symlinks pointing outside the workspace (or symlink
// loops) must be refused by Workspace.Resolve, and internal dangling symlinks
// must resolve to their real target path (e.g. .git/hooks/pre-commit).
func TestResolveDanglingSymlinkEscapeAndLoops(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "root")
	outside := filepath.Join(base, "outside")
	if err := os.MkdirAll(root, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	// Dangling absolute escape target (file does not exist yet).
	if err := os.Symlink(filepath.Join(outside, "created_later.txt"), filepath.Join(root, "evil_abs")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	// Dangling relative escape target.
	if err := os.Symlink("../../outside_new.txt", filepath.Join(root, "evil_rel")); err != nil {
		t.Fatal(err)
	}
	// Dangling internal symlink targeting .git/hooks/pre-commit.
	if err := os.Symlink(".git/hooks/pre-commit", filepath.Join(root, "hook_link")); err != nil {
		t.Fatal(err)
	}
	// Symlink loop.
	if err := os.Symlink("loop_b", filepath.Join(root, "loop_a")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("loop_a", filepath.Join(root, "loop_b")); err != nil {
		t.Fatal(err)
	}

	ws, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, escape := range []string{"evil_abs", "evil_rel", "loop_a"} {
		if got, err := ws.Resolve(escape); err == nil {
			t.Errorf("Resolve(%q) = %q, want PATH_OUTSIDE_WORKSPACE", escape, got)
		} else {
			assertReason(t, err, errs.ReasonPathOutsideWorkspace)
		}
	}
	resolvedHook, err := ws.Resolve("hook_link")
	if err != nil {
		t.Fatalf("Resolve(hook_link) error = %v", err)
	}
	wantHook := filepath.Join(ws.Root, ".git", "hooks", "pre-commit")
	if resolvedHook != wantHook {
		t.Errorf("Resolve(hook_link) = %q, want %q", resolvedHook, wantHook)
	}
}

// WS-2 / WS-3 / WS-4 / b1-017: UTF-16LE/BE text is accepted by IsBinary and
// decoded cleanly in Workspace.View (including odd-sized truncated tails),
// UTF-32LE/null-bearing binary stays binary, and partial ReadAt never leaks
// trailing NUL bytes.
func TestViewUTF16AndPartialTailSafety(t *testing.T) {
	root := t.TempDir()
	ws, err := New(root)
	if err != nil {
		t.Fatal(err)
	}

	// UTF-32LE (FF FE 00 00) contains a 0x0000 code unit and must stay binary.
	if !IsBinary([]byte{0xFF, 0xFE, 0x00, 0x00, 'A', 0x00, 0x00, 0x00}) {
		t.Error("UTF-32LE with NUL code unit should still read as binary")
	}

	for _, tc := range []struct {
		name string
		enc  Encoding
	}{
		{"utf16le", EncUTF16LE},
		{"utf16be", EncUTF16BE},
	} {
		t.Run(tc.name, func(t *testing.T) {
			content := "alpha line\nbeta line\ngamma line"
			raw := Encode(content, tc.enc)
			if IsBinary(raw) {
				t.Fatalf("IsBinary(%s) = true, want false", tc.name)
			}
			fname := tc.name + ".txt"
			if err := os.WriteFile(filepath.Join(root, fname), raw, 0o600); err != nil {
				t.Fatal(err)
			}
			fv, err := ws.View(fname)
			if err != nil {
				t.Fatalf("View(%s): %v", fname, err)
			}
			if fv.Binary || fv.Truncated || fv.Content != content || fv.Lines != 3 {
				t.Fatalf("View(%s) = %+v, want decoded content=%q lines=3", fname, fv, content)
			}

			// Large odd-sized UTF-16 file (> tailWindow) triggers truncated Head+Tail.
			// Append one stray trailing byte to force an odd file size and verify
			// tail offset alignment still decodes cleanly with zero NUL bytes.
			bigText := strings.Repeat("utf16-head-line\n", 1200) + "TAIL-MARKER-END\n"
			bigRaw := append(Encode(bigText, tc.enc), 0x00)
			bigName := tc.name + "_big.txt"
			if err := os.WriteFile(filepath.Join(root, bigName), bigRaw, 0o600); err != nil {
				t.Fatal(err)
			}
			wsSmall := &Workspace{Root: ws.Root, MaxFileBytes: int64(len(bigRaw) - 10)}
			bfv, err := wsSmall.View(bigName)
			if err != nil {
				t.Fatalf("View(%s): %v", bigName, err)
			}
			if bfv.Binary || !bfv.Truncated {
				t.Fatalf("View(%s) = %+v, want truncated text", bigName, bfv)
			}
			if !strings.Contains(bfv.Head, "utf16-head-line") {
				t.Errorf("Head missing decoded UTF-16 text: %q", bfv.Head[:min(80, len(bfv.Head))])
			}
			if !strings.Contains(bfv.Tail, "TAIL-MARKER-END") {
				t.Errorf("Tail missing decoded UTF-16 marker (misaligned?): %q", bfv.Tail[max(0, len(bfv.Tail)-80):])
			}
			if strings.ContainsRune(bfv.Head, 0) || strings.ContainsRune(bfv.Tail, 0) {
				t.Errorf("decoded UTF-16 Head/Tail leaked NUL byte")
			}
		})
	}

	// Partial ReadAt (when size > actual file bytes due to concurrent shrink) must
	// slice tbuf[:tn] and never leak trailing NUL bytes into Tail.
	shortPath := filepath.Join(root, "shrunk.txt")
	if err := os.WriteFile(shortPath, []byte(strings.Repeat("a", tailWindow+100)+"END"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(shortPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	// Simulate file having shrunk by passing a larger size than currently on disk.
	tail := readViewTail(f, int64(tailWindow+5000), EncUTF8)
	if strings.ContainsRune(tail, 0) {
		t.Fatalf("readViewTail leaked trailing NUL bytes on partial ReadAt: len=%d", len(tail))
	}
	if !strings.HasSuffix(tail, "END") {
		t.Fatalf("readViewTail lost trailing bytes: %q", tail[max(0, len(tail)-20):])
	}
}
