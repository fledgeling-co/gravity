//go:build !unix

package workspace

import "os"

// openRegularForView stats real, opens it, and re-verifies IsRegular on the
// opened descriptor.
func openRegularForView(real string) (*os.File, os.FileInfo, error) {
	fi, err := os.Stat(real)
	if err != nil {
		return nil, nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fi, nil
	}
	f, err := os.Open(real)
	if err != nil {
		return nil, nil, err
	}
	ffi, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, nil, err
	}
	if !ffi.Mode().IsRegular() {
		_ = f.Close()
		return nil, ffi, nil
	}
	return f, ffi, nil
}
