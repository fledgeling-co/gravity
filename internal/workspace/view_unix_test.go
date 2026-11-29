//go:build unix

package workspace

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// WS-2 / b1-017: View must open with O_NONBLOCK and f.Stat() on the opened fd
// so a FIFO inside the workspace returns immediately as a non-regular file
// rather than blocking indefinitely.
func TestViewFIFODoesNotBlock(t *testing.T) {
	root := t.TempDir()
	fifo := filepath.Join(root, "hang.fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	ws, err := New(root)
	if err != nil {
		t.Fatal(err)
	}

	done := make(chan struct{})
	var fv FileView
	var verr error
	go func() {
		defer close(done)
		fv, verr = ws.View("hang.fifo")
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Workspace.View blocked on FIFO")
	}
	if verr != nil {
		t.Fatalf("View(fifo) error = %v, want nil", verr)
	}
	if !strings.Contains(fv.Note, "not a regular file") || fv.Content != "" {
		t.Fatalf("View(fifo) = %+v, want non-regular file note", fv)
	}
}
