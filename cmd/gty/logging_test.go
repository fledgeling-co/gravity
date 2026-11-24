package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRotatingFileRotates(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "g.log")
	w, err := newRotatingFile(p, 10)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("12345")); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("678901")); err != nil { // 5+6 > 10 → rotate
		t.Fatal(err)
	}
	_ = w.Close()
	if _, err := os.Stat(p + ".1"); err != nil {
		t.Fatalf("no rotated file: %v", err)
	}
	if b, _ := os.ReadFile(p); string(b) != "678901" {
		t.Fatalf("current log = %q, want only the post-rotation write", b)
	}
}
