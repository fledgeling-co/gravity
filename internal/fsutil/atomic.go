// Package fsutil holds small filesystem helpers shared across Gravity's
// persistence code.
package fsutil

import (
	"io"
	"os"
	"path/filepath"
)

// WriteFileAtomic replaces path with data so that a reader, a concurrent writer,
// or a crash never observes a torn or truncated file.
//
// The data goes to a temp file created with os.CreateTemp in path's directory
// (so the name is unpredictable and the final rename stays on one filesystem),
// which is chmod'ed to perm, written, fsynced, closed and renamed over path.
// The temp file is removed on any failure. After the rename the parent
// directory is fsynced (on unix) so the new directory entry is durable too; a
// failure there is returned even though path already holds the new content.
//
// The parent directory must already exist; callers own their MkdirAll policy.
// perm is applied with fchmod, so it is not masked by the process umask.
func WriteFileAtomic(path string, data []byte, perm os.FileMode) error {
	return WriteAtomic(path, perm, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})
}

// WriteAtomic is WriteFileAtomic for content produced by a callback, for
// callers that stream (for example a size-limited copy). fill writes the full
// content to w; if it returns an error the temp file is removed, path is left
// untouched, and that error is returned unchanged.
func WriteAtomic(path string, perm os.FileMode, fill func(w io.Writer) error) (err error) {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".gty-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	closed, renamed := false, false
	defer func() {
		if err == nil || renamed {
			return
		}
		if !closed {
			_ = tmp.Close()
		}
		_ = os.Remove(tmpName)
	}()

	if err = tmp.Chmod(perm); err != nil {
		return err
	}
	if err = fill(tmp); err != nil {
		return err
	}
	if err = tmp.Sync(); err != nil {
		return err
	}
	closed = true
	if err = tmp.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmpName, path); err != nil {
		return err
	}
	renamed = true
	return syncDir(dir)
}
