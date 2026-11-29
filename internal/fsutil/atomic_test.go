package fsutil

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

// onlyEntries returns the names in dir, failing the test on a read error.
func onlyEntries(t *testing.T, dir string) []string {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(ents))
	for _, e := range ents {
		names = append(names, e.Name())
	}
	return names
}

func assertOnly(t *testing.T, dir string, want ...string) {
	t.Helper()
	got := onlyEntries(t, dir)
	if len(got) != len(want) {
		t.Fatalf("dir %s holds %v, want exactly %v (temp file leaked?)", dir, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("dir %s holds %v, want exactly %v (temp file leaked?)", dir, got, want)
		}
	}
}

func TestWriteFileAtomicContentAndPerm(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix permission bits")
	}
	for _, perm := range []os.FileMode{0o600, 0o644, 0o755, 0o640} {
		t.Run(perm.String(), func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "f.json")
			data := []byte(`{"k":"v"}` + "\n")
			if err := WriteFileAtomic(path, data, perm); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, data) {
				t.Fatalf("content = %q, want %q", got, data)
			}
			fi, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if fi.Mode().Perm() != perm {
				t.Fatalf("perm = %v, want %v", fi.Mode().Perm(), perm)
			}
			assertOnly(t, dir, "f.json")
		})
	}
}

func TestWriteFileAtomicOverwritesExisting(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f")
	if err := os.WriteFile(path, bytes.Repeat([]byte("old content that is longer\n"), 100), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileAtomic(path, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new" {
		t.Fatalf("content = %q, want %q", got, "new")
	}
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o600 {
			t.Fatalf("perm = %v, want 0600 (perm must replace the old file's mode)", fi.Mode().Perm())
		}
	}
	assertOnly(t, dir, "f")
}

func TestWriteFileAtomicRenameFailureLeavesNoTemp(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.MkdirAll(filepath.Join(target, "child"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WriteFileAtomic(target, []byte("data"), 0o600); err == nil {
		t.Fatal("expected an error renaming over a non-empty directory")
	}
	assertOnly(t, dir, "target")
	fi, err := os.Stat(target)
	if err != nil || !fi.IsDir() {
		t.Fatalf("target directory was disturbed: fi=%v err=%v", fi, err)
	}
}

func TestWriteAtomicFillErrorLeavesTargetAndNoTemp(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "f")
	if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	err := WriteAtomic(path, 0o600, func(w io.Writer) error {
		if _, err := w.Write([]byte("partial")); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the fill error", err)
	}
	got, rerr := os.ReadFile(path)
	if rerr != nil {
		t.Fatal(rerr)
	}
	if string(got) != "original" {
		t.Fatalf("target changed to %q after a failed fill", got)
	}
	assertOnly(t, dir, "f")
}

func TestWriteFileAtomicMissingParentFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "missing", "f")
	if err := WriteFileAtomic(path, []byte("x"), 0o600); err == nil {
		t.Fatal("expected an error when the parent directory does not exist")
	}
	assertOnly(t, dir)
}

// TestWriteFileAtomicConcurrentWritersNeverTear runs many writers, each writing
// a large file of one repeated byte, while readers continuously verify that
// every observed file is complete and uniform: never a mix of two writers, a
// truncated prefix, or an empty file.
func TestWriteFileAtomicConcurrentWritersNeverTear(t *testing.T) {
	const (
		size    = 256 << 10
		writers = 8
		rounds  = 10
		readers = 4
	)
	dir := t.TempDir()
	path := filepath.Join(dir, "shared")
	if err := WriteFileAtomic(path, bytes.Repeat([]byte{'@'}, size), 0o600); err != nil {
		t.Fatal(err)
	}

	stop := make(chan struct{})
	readErrs := make(chan error, readers)
	var rwg sync.WaitGroup
	for r := 0; r < readers; r++ {
		rwg.Add(1)
		go func() {
			defer rwg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				got, err := os.ReadFile(path)
				if err != nil {
					readErrs <- err
					return
				}
				if len(got) != size {
					readErrs <- fmt.Errorf("torn read: len %d, want %d", len(got), size)
					return
				}
				if n := bytes.Count(got, got[:1]); n != size {
					readErrs <- fmt.Errorf("torn read: %d of %d bytes are %q", n, size, got[0])
					return
				}
			}
		}()
	}

	var wwg sync.WaitGroup
	writeErrs := make(chan error, writers*rounds)
	for w := 0; w < writers; w++ {
		wwg.Add(1)
		go func(b byte) {
			defer wwg.Done()
			data := bytes.Repeat([]byte{b}, size)
			for i := 0; i < rounds; i++ {
				if err := WriteFileAtomic(path, data, 0o600); err != nil {
					writeErrs <- err
				}
			}
		}(byte('a' + w))
	}
	wwg.Wait()
	close(stop)
	rwg.Wait()
	close(writeErrs)
	close(readErrs)
	for err := range writeErrs {
		t.Errorf("writer: %v", err)
	}
	for err := range readErrs {
		t.Errorf("reader: %v", err)
	}
	assertOnly(t, dir, "shared")
}
