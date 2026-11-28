// Package workspace enforces the file-handling rules that cut across every file
// tool (PRD §9.3): a path never resolves outside the workspace root or the
// per-run temp dir (WS-5, PATH_OUTSIDE_WORKSPACE), binary files are detected and
// not returned as text (WS-2), and a file above a size ceiling is returned as
// head+tail with its size and line count rather than whole (WS-3).
package workspace

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/fledgeling-co/gravity/internal/errs"
)

// DefaultMaxFileBytes is the WS-3 whole-read ceiling (2 MB), overridable in config.
const DefaultMaxFileBytes int64 = 2 << 20

// sniffBytes is how much of a file is checked for a null byte (WS-2).
const sniffBytes = 8000

// Workspace is a rooted file sandbox.
type Workspace struct {
	Root         string
	TempDir      string // the per-run temp dir, also writable (WS-5)
	MaxFileBytes int64
}

// New builds a workspace rooted at an absolute, symlink-resolved root.
func New(root string) (*Workspace, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	return &Workspace{Root: abs, MaxFileBytes: DefaultMaxFileBytes}, nil
}

// within reports whether target is root itself or inside it.
func within(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// resolveExisting resolves symlinks on the longest existing prefix of abs and
// re-appends the non-existent remainder, so a path to a not-yet-created file is
// still checked against where its real parent points.
func resolveExisting(abs string) string {
	abs = filepath.Clean(abs)
	rest := ""
	cur := abs
	for {
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Join(real, rest)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs // nothing resolved; fall back to the clean path
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

// Resolve turns a (possibly relative) path into an absolute, symlink-resolved
// path and refuses one that escapes the workspace or temp dir (WS-5).
func (w *Workspace) Resolve(path string) (string, error) {
	abs := path
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(w.Root, abs)
	}
	real := resolveExisting(abs)
	if within(w.Root, real) {
		return real, nil
	}
	if w.TempDir != "" {
		if tmp, err := filepath.EvalSymlinks(w.TempDir); err == nil && within(tmp, real) {
			return real, nil
		}
		if within(w.TempDir, real) {
			return real, nil
		}
	}
	return "", errs.New(errs.ReasonPathOutsideWorkspace,
		"path resolves outside the workspace",
		map[string]string{"path": path, "resolved": real, "root": w.Root})
}

// IsBinary reports whether data looks binary (a null byte in the sniff window, WS-2).
func IsBinary(data []byte) bool {
	n := len(data)
	if n > sniffBytes {
		n = sniffBytes
	}
	return bytes.IndexByte(data[:n], 0) >= 0
}

// FileView is the result of viewing a file (WS-2, WS-3).
type FileView struct {
	Path      string
	Size      int64
	Binary    bool
	Truncated bool
	Lines     int
	Content   string // whole content when small and text
	Head      string // first lines when truncated
	Tail      string // last lines when truncated
	Note      string // why the content is not whole
}

// headWindow / tailWindow bound how many bytes of an over-ceiling file are read,
// so a huge file never gets loaded whole into memory (WS-3).
const (
	headWindow = 16 << 10
	tailWindow = 16 << 10
)

// Max returns the effective whole-read ceiling.
func (w *Workspace) Max() int64 {
	if w.MaxFileBytes <= 0 {
		return DefaultMaxFileBytes
	}
	return w.MaxFileBytes
}

// StatRegular resolves path, stats it, and refuses a non-regular file (a device,
// fifo or directory) so a tool never blocks on one or reads it as bytes.
func (w *Workspace) StatRegular(path string) (string, os.FileInfo, error) {
	real, err := w.Resolve(path)
	if err != nil {
		return "", nil, err
	}
	fi, err := os.Stat(real)
	if err != nil {
		return "", nil, err
	}
	if !fi.Mode().IsRegular() {
		return "", nil, errs.New(errs.ReasonFileTooLarge, "not a regular file: "+path,
			map[string]string{"path": path})
	}
	return real, fi, nil
}

// View reads a file subject to the containment, binary and size rules (WS-2,
// WS-3). An over-ceiling file is read only at its head and tail — never whole —
// so its size cannot drive an unbounded allocation.
func (w *Workspace) View(path string) (FileView, error) {
	real, err := w.Resolve(path)
	if err != nil {
		return FileView{}, err
	}
	fi, err := os.Stat(real)
	if err != nil {
		return FileView{}, err
	}
	fv := FileView{Path: path, Size: fi.Size()}
	if !fi.Mode().IsRegular() {
		fv.Note = "not a regular file; not shown"
		return fv, nil
	}
	f, err := os.Open(real)
	if err != nil {
		return FileView{}, err
	}
	defer f.Close()

	head := make([]byte, headWindow)
	hn, err := io.ReadFull(f, head)
	if err != nil && err != io.ErrUnexpectedEOF && err != io.EOF {
		return FileView{}, err
	}
	head = head[:hn]
	if IsBinary(head) {
		fv.Binary = true
		fv.Note = "binary file; not shown as text"
		return fv, nil
	}

	if fi.Size() > w.Max() {
		fv.Truncated = true
		fv.Head = string(head)
		if fi.Size() > int64(tailWindow) {
			tbuf := make([]byte, tailWindow)
			if _, err := f.ReadAt(tbuf, fi.Size()-int64(tailWindow)); err == nil || err == io.EOF {
				fv.Tail = string(tbuf)
			}
		}
		fv.Note = "file exceeds the size ceiling; showing head and tail — use a line range or grep_search"
		return fv, nil
	}

	// small enough to read whole (bounded by the ceiling)
	rest, err := io.ReadAll(f)
	if err != nil {
		return FileView{}, err
	}
	data := append(append([]byte{}, head...), rest...)
	fv.Content = string(data)
	fv.Lines = countLines(data)
	return fv, nil
}

func countLines(data []byte) int {
	if len(data) == 0 {
		return 0
	}
	n := bytes.Count(data, []byte{'\n'})
	if data[len(data)-1] != '\n' {
		n++
	}
	return n
}
