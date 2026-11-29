package ctx

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"

	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/untrusted"
)

// Dynamic nested instruction discovery (CTX-10).
//
// When the agent reads or edits files inside subdirectories of a monorepo,
// NestedInstructionTracker discovers any unseen GEMINI.md / AGENTS.md /
// CLAUDE.md files strictly between the canonical workspace root and the target
// file's directory, deduplicates them per session, refuses symlinks escaping
// the workspace, and formats them as <directory_instructions path="..."> blocks
// for user-turn injection only (preserving the immutable system prefix CTX-1).

const defaultMaxNestedInstructionBytes = 32 * 1024

var nestedCloseTagRe = regexp.MustCompile(`(?i)<\s*/?\s*directory_instructions\b`)

// NestedInstruction is one newly discovered directory instruction file (CTX-10).
type NestedInstruction struct {
	RelPath string // slash-separated path relative to workspace root, e.g. "apps/web/AGENTS.md"
	AbsPath string // canonical absolute path inside workspace root
	Content string // trimmed file content (bounded)
}

// NestedInstructionTracker tracks already-injected nested directory instruction
// files for one session. It is safe for concurrent use.
type NestedInstructionTracker struct {
	mu       sync.Mutex
	root     string // canonical workspace root
	seen     map[string]bool
	maxBytes int
}

// NewNestedInstructionTracker creates a tracker rooted at workspaceRoot.
// workspaceRoot must exist and be a directory.
func NewNestedInstructionTracker(workspaceRoot string) (*NestedInstructionTracker, error) {
	if strings.TrimSpace(workspaceRoot) == "" {
		return nil, fmt.Errorf("workspace root is required")
	}
	abs, err := filepath.Abs(workspaceRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve workspace root: %w", err)
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, fmt.Errorf("canonicalize workspace root: %w", err)
	}
	fi, err := os.Stat(real)
	if err != nil {
		return nil, fmt.Errorf("stat workspace root: %w", err)
	}
	if !fi.IsDir() {
		return nil, fmt.Errorf("workspace root %q is not a directory", workspaceRoot)
	}
	return &NestedInstructionTracker{
		root:     real,
		seen:     map[string]bool{},
		maxBytes: defaultMaxNestedInstructionBytes,
	}, nil
}

// Root returns the canonical workspace root.
func (t *NestedInstructionTracker) Root() string { return t.root }

// Reset clears the per-session deduplication set (e.g. on /clear).
func (t *NestedInstructionTracker) Reset() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.seen = map[string]bool{}
}

// Seen returns the sorted relative paths of nested instruction files already
// discovered in this session.
func (t *NestedInstructionTracker) Seen() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]string, 0, len(t.seen))
	for abs := range t.seen {
		if rel, err := filepath.Rel(t.root, abs); err == nil {
			out = append(out, filepath.ToSlash(rel))
		}
	}
	sort.Strings(out)
	return out
}

// Discover walks every nested directory strictly below the workspace root down
// to targetPath's directory, returning any unseen GEMINI.md / AGENTS.md /
// CLAUDE.md files in shallowest-to-deepest order (so deeper, more specific
// instructions appear last).
//
// targetPath may be relative to workspace root or absolute, and may name either
// a directory, an existing file, or a not-yet-created file inside an existing
// subdirectory. Paths or symlinks escaping the canonical workspace root are
// refused with an error.
func (t *NestedInstructionTracker) Discover(targetPath string) ([]NestedInstruction, error) {
	if strings.TrimSpace(targetPath) == "" {
		return nil, fmt.Errorf("target path is empty")
	}
	if strings.ContainsRune(targetPath, '\x00') {
		return nil, fmt.Errorf("target path contains NUL byte")
	}

	cand := targetPath
	if !filepath.IsAbs(cand) {
		cand = filepath.Join(t.root, cand)
	}
	cand = filepath.Clean(cand)

	targetDir, err := t.resolveContainedDir(cand)
	if err != nil {
		return nil, err
	}

	// Build directory chain strictly below t.root down to targetDir.
	relDir, err := filepath.Rel(t.root, targetDir)
	if err != nil || relDir == "." {
		return nil, nil
	}
	if relDir == ".." || strings.HasPrefix(relDir, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("target path %q escapes workspace root", targetPath)
	}

	segments := strings.Split(relDir, string(filepath.Separator))
	chain := make([]string, 0, len(segments))
	cur := t.root
	for _, seg := range segments {
		if seg == "" || seg == "." {
			continue
		}
		cur = filepath.Join(cur, seg)
		realCur, rerr := filepath.EvalSymlinks(cur)
		if rerr != nil {
			return nil, fmt.Errorf("directory %q cannot be resolved: %w", cur, rerr)
		}
		if !nestedWithinDir(t.root, realCur) {
			return nil, fmt.Errorf("directory %q resolves outside workspace root", cur)
		}
		chain = append(chain, realCur)
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	var found []NestedInstruction
	for _, dir := range chain {
		for _, name := range InstructionFileNames {
			p := filepath.Join(dir, name)
			if _, lerr := os.Lstat(p); os.IsNotExist(lerr) {
				continue
			} else if lerr != nil {
				continue
			}
			realFile, rerr := filepath.EvalSymlinks(p)
			if rerr != nil {
				return nil, fmt.Errorf("nested instruction %q cannot be resolved: %w", p, rerr)
			}
			if !nestedWithinDir(t.root, realFile) {
				return nil, fmt.Errorf("nested instruction %q escapes workspace root via symlink", p)
			}
			fi, serr := os.Stat(realFile)
			if serr != nil || !fi.Mode().IsRegular() {
				continue
			}
			if instructionReadDenied(realFile, "") {
				return nil, fmt.Errorf("nested instruction %q targets a read-denied credential path", p)
			}
			if t.seen[realFile] {
				break // already injected this directory's winning instruction file
			}
			body, berr := readBoundedInstruction(realFile, t.maxBytes)
			if berr != nil {
				return nil, fmt.Errorf("read nested instruction %q: %w", p, berr)
			}
			if body == "" {
				continue
			}
			relPath, err := filepath.Rel(t.root, realFile)
			if err != nil || !nestedWithinDir(t.root, realFile) {
				return nil, fmt.Errorf("nested instruction %q escapes workspace root", p)
			}
			t.seen[realFile] = true
			found = append(found, NestedInstruction{
				RelPath: filepath.ToSlash(relPath),
				AbsPath: realFile,
				Content: body,
			})
			break // one winning instruction file per directory (mirrors DiscoverInstructions)
		}
	}
	return found, nil
}

// DiscoverAndFormat discovers any unseen nested instruction files for
// targetPath and formats them as <directory_instructions path="..."> blocks
// ready for user-turn injection. Returns "" when nothing new was found.
func (t *NestedInstructionTracker) DiscoverAndFormat(targetPath string) (string, error) {
	items, err := t.Discover(targetPath)
	if err != nil {
		return "", err
	}
	return FormatNestedInstructions(items), nil
}

// FormatNestedInstructions renders discovered nested instructions into
// <directory_instructions path="...">...</directory_instructions> blocks
// suitable for appending to a user turn (never the immutable system prompt,
// preserving CTX-1). Framing tags inside file content are neutralized so an
// untrusted subdirectory file cannot break out or forge <system_note>.
func FormatNestedInstructions(items []NestedInstruction) string {
	if len(items) == 0 {
		return ""
	}
	var blocks []string
	for _, it := range items {
		body := strings.TrimSpace(it.Content)
		if body == "" {
			continue
		}
		safePath := sanitizeAttrValue(it.RelPath)
		safeBody := neutralizeNestedBody(body)
		blocks = append(blocks, fmt.Sprintf("<directory_instructions path=%q>\n%s\n</directory_instructions>", safePath, safeBody))
	}
	return strings.Join(blocks, "\n\n")
}

// NestedInstructionsPart builds a user-role model.Part for injecting formatted
// nested instructions into a user turn without mutating the cached system
// prefix (CTX-1, CTX-10).
func NestedInstructionsPart(formatted string) model.Part {
	return model.Part{Text: formatted}
}

func (t *NestedInstructionTracker) resolveContainedDir(cand string) (string, error) {
	// If cand exists (even as a broken symlink), check Lstat first so a broken
	// symlink pointing outside the workspace is refused instead of falling back
	// to its parent directory.
	if lfi, lerr := os.Lstat(cand); lerr == nil {
		real, err := filepath.EvalSymlinks(cand)
		if err != nil {
			return "", fmt.Errorf("target path %q cannot be resolved: %w", cand, err)
		}
		if !nestedWithinDir(t.root, real) {
			return "", fmt.Errorf("target path %q escapes workspace root", cand)
		}
		fi, serr := os.Stat(real)
		if serr != nil {
			return "", serr
		}
		if fi.IsDir() || (lfi.IsDir() && fi.IsDir()) {
			return real, nil
		}
		return filepath.Dir(real), nil
	}

	// Target does not exist yet (e.g. write_to_file creating a new file or
	// nested subdir): walk upward until an existing ancestor is found, and
	// verify that canonical ancestor stays inside t.root (handling OS path
	// aliases like /var -> /private/var cleanly).
	anc := filepath.Dir(cand)
	for {
		// Check Lstat before EvalSymlinks so a broken symlink ancestor pointing
		// outside the workspace is refused immediately rather than climbed past.
		if _, lerr := os.Lstat(anc); lerr == nil {
			realAnc, err := filepath.EvalSymlinks(anc)
			if err != nil {
				return "", fmt.Errorf("target ancestor %q cannot be resolved: %w", anc, err)
			}
			if !nestedWithinDir(t.root, realAnc) {
				return "", fmt.Errorf("target path %q escapes workspace root", cand)
			}
			fi, serr := os.Stat(realAnc)
			if serr != nil {
				return "", serr
			}
			if !fi.IsDir() {
				return "", fmt.Errorf("target ancestor %q is not a directory", anc)
			}
			return realAnc, nil
		}
		parent := filepath.Dir(anc)
		if parent == anc {
			return "", fmt.Errorf("target path %q has no resolvable ancestor inside workspace", cand)
		}
		anc = parent
	}
}

func readBoundedInstruction(path string, maxBytes int) (string, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("instruction file %q is not a regular file", path)
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	fstat, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !fstat.Mode().IsRegular() {
		return "", fmt.Errorf("instruction file %q is not a regular file", path)
	}
	if maxBytes <= 0 {
		maxBytes = defaultMaxNestedInstructionBytes
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

func nestedWithinDir(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func sanitizeAttrValue(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) || r == '<' || r == '>' {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func neutralizeNestedBody(s string) string {
	s = untrusted.Neutralize(s)
	return nestedCloseTagRe.ReplaceAllStringFunc(s, func(m string) string {
		return "&lt;" + m[1:]
	})
}
