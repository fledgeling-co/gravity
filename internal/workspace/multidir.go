package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/sandbox"
)

// Multi-directory workspace resolution (PRD v2 WS-7: `--add-dir` / `/add-dir`).
//
// MultiWorkspace authorizes the primary repository root plus zero or more
// explicitly added companion directories, canonicalizing all roots and target
// paths via symlink resolution while UNCONDITIONALLY enforcing SBX-3 credential
// read-denies (`~/.ssh`, `~/.aws`, `~/.config/gcloud`, keychains, shell history)
// even when an added directory is `$HOME` or an ancestor of `$HOME`.

// MultiWorkspace is a multi-root workspace sandbox.
type MultiWorkspace struct {
	Primary      *Workspace
	ExtraRoots   []string
	Home         string
	RealHome     string
	TempDir      string
	MaxFileBytes int64
}

// NewMulti creates a MultiWorkspace rooted at primaryRoot with optional
// repeatable extraDirs (`--add-dir`), using os.UserHomeDir() for SBX-3 checks.
func NewMulti(primaryRoot string, extraDirs ...string) (*MultiWorkspace, error) {
	home, _ := os.UserHomeDir()
	return NewMultiWithHome(primaryRoot, home, extraDirs...)
}

// NewMultiWithHome creates a MultiWorkspace with an explicit home directory
// for SBX-3 credential read-deny enforcement (also used in tests).
func NewMultiWithHome(primaryRoot, home string, extraDirs ...string) (*MultiWorkspace, error) {
	ws, err := New(primaryRoot)
	if err != nil {
		return nil, err
	}
	mw := &MultiWorkspace{
		Primary:      ws,
		MaxFileBytes: DefaultMaxFileBytes,
	}
	mw.SetHome(home)
	for _, dir := range extraDirs {
		if strings.TrimSpace(dir) == "" {
			continue
		}
		if err := mw.AddDir(dir); err != nil {
			return nil, err
		}
	}
	return mw, nil
}

// SetHome sets the user home directory (and resolves symlinks on it so macOS
// /var -> /private/var or symlinked $HOME cannot bypass SBX-3 ReadDenied).
func (m *MultiWorkspace) SetHome(home string) {
	home = strings.TrimSpace(home)
	if home == "" {
		m.Home = ""
		m.RealHome = ""
		return
	}
	if abs, err := filepath.Abs(home); err == nil {
		m.Home = filepath.Clean(abs)
	} else {
		m.Home = filepath.Clean(home)
	}
	if real, err := filepath.EvalSymlinks(m.Home); err == nil {
		m.RealHome = filepath.Clean(real)
	} else {
		m.RealHome = m.Home
	}
}

// AddDir validates, canonicalizes, deduplicates, and adds dir as an extra
// authorized workspace root (`--add-dir` / `/add-dir`, WS-7).
//
// AddDir refuses non-existent paths, non-directories, and directories that
// themselves sit inside an SBX-3 protected credential path (e.g. `~/.ssh`).
func (m *MultiWorkspace) AddDir(dir string) error {
	raw := strings.TrimSpace(dir)
	if raw == "" {
		return fmt.Errorf("extra directory path is empty")
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return fmt.Errorf("add-dir %q: %w", raw, err)
	}
	real = filepath.Clean(real)
	fi, err := os.Stat(real)
	if err != nil {
		return fmt.Errorf("add-dir %q: %w", raw, err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("add-dir %q is not a directory", raw)
	}
	// Never allow explicitly adding a credential directory (e.g. ~/.ssh, ~/.aws).
	if m.isCredentialDenied(real) {
		return errs.New(errs.ReasonPathOutsideWorkspace,
			"cannot add protected credential directory to workspace (SBX-3)",
			map[string]string{"path": raw, "resolved": real})
	}
	if m.Primary != nil && real == m.Primary.Root {
		return nil
	}
	for _, existing := range m.ExtraRoots {
		if existing == real {
			return nil
		}
	}
	m.ExtraRoots = append(m.ExtraRoots, real)
	return nil
}

// Roots returns a fresh slice containing the primary root followed by all
// added extra directories.
func (m *MultiWorkspace) Roots() []string {
	out := make([]string, 0, 1+len(m.ExtraRoots))
	if m.Primary != nil && m.Primary.Root != "" {
		out = append(out, m.Primary.Root)
	}
	out = append(out, m.ExtraRoots...)
	return out
}

// Resolve resolves path against the primary workspace root, all added extra
// directories, and the optional per-run TempDir (WS-5, WS-7).
//
// Any path resolving inside an SBX-3 credential path is ALWAYS refused with
// PATH_OUTSIDE_WORKSPACE, even if `$HOME` or a parent directory was added.
func (m *MultiWorkspace) Resolve(path string) (string, error) {
	resolved, _, err := m.ResolveWithRoot(path)
	return resolved, err
}

// ResolveWithRoot is Resolve returning both the canonicalized target path and
// the authorized root directory that matched it.
func (m *MultiWorkspace) ResolveWithRoot(path string) (resolved string, matchedRoot string, err error) {
	if m == nil || m.Primary == nil {
		return "", "", errs.New(errs.ReasonPathOutsideWorkspace,
			"workspace is not initialized", map[string]string{"path": path})
	}
	abs := path
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(m.Primary.Root, abs)
	}
	real, rerr := resolveWithBrokenSymlinks(abs)
	if rerr != nil {
		return "", "", errs.New(errs.ReasonPathOutsideWorkspace,
			"path could not be safely resolved: "+rerr.Error(),
			map[string]string{"path": path})
	}

	// Unconditional SBX-3 credential read-deny guard: applies BEFORE any root
	// allowlist check so even `--add-dir $HOME` or `--add-dir /` never grants
	// access to ~/.ssh, ~/.aws, ~/.config/gcloud, keychains, or shell history.
	if m.isCredentialDenied(real) {
		return "", "", errs.New(errs.ReasonPathOutsideWorkspace,
			"path targets a protected credential location (SBX-3)",
			map[string]string{"path": path, "resolved": real})
	}

	if within(m.Primary.Root, real) {
		return real, m.Primary.Root, nil
	}
	for _, extra := range m.ExtraRoots {
		if within(extra, real) {
			return real, extra, nil
		}
	}
	tmpDir := m.TempDir
	if tmpDir == "" && m.Primary != nil {
		tmpDir = m.Primary.TempDir
	}
	if tmpDir != "" {
		if tmpReal, terr := filepath.EvalSymlinks(tmpDir); terr == nil && within(tmpReal, real) {
			return real, tmpReal, nil
		}
		if within(tmpDir, real) {
			return real, tmpDir, nil
		}
	}
	return "", "", errs.New(errs.ReasonPathOutsideWorkspace,
		"path resolves outside all authorized workspace roots",
		map[string]string{"path": path, "resolved": real, "root": m.Primary.Root})
}

// StatRegular resolves path across all authorized roots, stats it, and refuses
// non-regular files (devices, FIFOs, directories).
func (m *MultiWorkspace) StatRegular(path string) (string, os.FileInfo, error) {
	real, err := m.Resolve(path)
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

// View reads a file across any authorized workspace root subject to WS-2, WS-3,
// WS-5, WS-7, and SBX-3 rules.
func (m *MultiWorkspace) View(path string) (FileView, error) {
	real, root, err := m.ResolveWithRoot(path)
	if err != nil {
		return FileView{}, err
	}
	sub := &Workspace{
		Root:         root,
		TempDir:      m.TempDir,
		MaxFileBytes: m.MaxFileBytes,
	}
	return sub.View(real)
}

func (m *MultiWorkspace) isCredentialDenied(realPath string) bool {
	if m.Home != "" && sandbox.ReadDenied(realPath, m.Home) {
		return true
	}
	if m.RealHome != "" && m.RealHome != m.Home && sandbox.ReadDenied(realPath, m.RealHome) {
		return true
	}
	// Also check static system-wide entries (e.g. /Library/Keychains) when Home is empty.
	if m.Home == "" && m.RealHome == "" && sandbox.ReadDenied(realPath, "") {
		return true
	}
	return false
}

// ResolveMulti resolves path against primaryRoot and repeatable extraDirs using
// os.UserHomeDir() for SBX-3 credential read-deny enforcement (WS-7).
func ResolveMulti(primaryRoot string, extraDirs []string, path string) (string, error) {
	mw, err := NewMulti(primaryRoot, extraDirs...)
	if err != nil {
		return "", err
	}
	return mw.Resolve(path)
}

// resolveWithBrokenSymlinks resolves every symlink component in abs — including
// broken/dangling symlinks whose final target does not exist yet — so writing
// through `repo/badssh -> ~/.ssh/newkey` or `repo/escape -> /outside/newfile`
// cannot slip past SBX-3 or workspace containment checks. Symlink cycles fail
// closed after maxLinks hops.
func resolveWithBrokenSymlinks(abs string) (string, error) {
	const maxLinks = 40
	cur := filepath.Clean(abs)
	linksFollowed := 0

	for {
		vol := filepath.VolumeName(cur)
		rest := cur[len(vol):]
		isAbs := strings.HasPrefix(rest, string(filepath.Separator))
		parts := strings.Split(strings.TrimPrefix(rest, string(filepath.Separator)), string(filepath.Separator))

		built := vol
		if isAbs {
			built += string(filepath.Separator)
		}
		followed := false
		for i, seg := range parts {
			if seg == "" || seg == "." {
				continue
			}
			next := filepath.Join(built, seg)
			fi, err := os.Lstat(next)
			if err != nil {
				if os.IsNotExist(err) {
					tail := append([]string{seg}, parts[i+1:]...)
					built = filepath.Join(append([]string{built}, tail...)...)
					break
				}
				return "", err
			}
			if fi.Mode()&os.ModeSymlink != 0 {
				linksFollowed++
				if linksFollowed > maxLinks {
					return "", fmt.Errorf("too many symbolic links while resolving %q", abs)
				}
				target, rerr := os.Readlink(next)
				if rerr != nil {
					return "", rerr
				}
				if !filepath.IsAbs(target) {
					target = filepath.Join(built, target)
				}
				tail := parts[i+1:]
				cur = filepath.Clean(filepath.Join(append([]string{target}, tail...)...))
				followed = true
				break
			}
			built = next
		}
		if !followed {
			return filepath.Clean(built), nil
		}
	}
}
