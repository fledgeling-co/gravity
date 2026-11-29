//go:build unix

package workspace

import (
	"os"
	"syscall"
)

// openRegularForView opens real non-blockingly and calls f.Stat() on the opened
// descriptor so a FIFO cannot hang View and a Stat-to-Open race cannot swap the
// file type between inspection and read (WS-2, WS-3). For non-regular files
// (directories, FIFOs, devices, sockets) it returns (nil, fi, nil).
func openRegularForView(real string) (*os.File, os.FileInfo, error) {
	f, err := os.OpenFile(real, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		// Opening a Unix domain socket or unreadable special node fails even
		// with O_NONBLOCK; preserve View's non-regular-file behavior if Stat
		// confirms it is not a regular file.
		if fi, serr := os.Stat(real); serr == nil && !fi.Mode().IsRegular() {
			return nil, fi, nil
		}
		return nil, nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if !fi.Mode().IsRegular() {
		_ = f.Close()
		return nil, fi, nil
	}
	return f, fi, nil
}
