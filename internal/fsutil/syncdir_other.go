//go:build !unix

package fsutil

// syncDir is a no-op where directories cannot be opened and fsynced (Windows):
// the rename itself is the strongest durability primitive available there.
func syncDir(string) error { return nil }
