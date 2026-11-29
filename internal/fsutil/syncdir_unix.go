//go:build unix

package fsutil

import (
	"errors"
	"os"
	"syscall"
)

// syncDir fsyncs a directory so a rename into it survives a crash. Filesystems
// that cannot fsync a directory report EINVAL or ENOTSUP; there is nothing more
// durable to do on those, so that case is not an error.
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	if err := d.Sync(); err != nil && !errors.Is(err, syscall.EINVAL) && !errors.Is(err, syscall.ENOTSUP) && !errors.Is(err, syscall.EOPNOTSUPP) {
		_ = d.Close()
		return err
	}
	return d.Close()
}
