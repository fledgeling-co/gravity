package git

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/fledgeling-co/gravity/internal/errs"
)

// Managed session git worktrees and `.worktreeinclude` copying (PRD v2 GIT-5).
//
// Worktrees live under $XDG_STATE_HOME/gravity/worktrees/<repo>-<name> (0700),
// keeping every managed session worktree isolated, inspectable, and prunable
// without polluting the repository working tree.

const (
	// WorktreeIncludeFile is the optional repo-root file naming gitignored local
	// files (e.g. `.env.local`, `.npmrc`) to copy into newly created worktrees.
	WorktreeIncludeFile = ".worktreeinclude"

	worktreeBranchPrefix  = "gravity/"
	maxIncludeFiles       = 500
	maxIncludeTotalBytes  = 100 << 20 // 100 MiB total copy cap
	maxIncludeSingleBytes = 32 << 20  // 32 MiB per file cap
	maxIncludeConfigBytes = 1 << 20   // 1 MiB cap for .worktreeinclude itself
	maxDotGitFileBytes    = 4096      // cap for worktree .git pointer file
)

var (
	validWorktreeNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	validRepoSlugRe     = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
)

// Worktree describes one git worktree returned by Create/List.
type Worktree struct {
	Name     string        // short worktree name (managed worktrees) or dir basename
	Path     string        // canonical absolute worktree directory
	Branch   string        // short branch name (e.g. "gravity/feat-x") or "" if detached
	Head     string        // HEAD commit SHA
	Managed  bool          // true when located under Gravity's managed worktree root for this repo
	Bare     bool          // true for bare repo main worktree
	Locked   bool          // true when `git worktree lock` is active
	Prunable bool          // true when directory is missing and can be pruned
	Status   StatusSummary // clean/dirty summary (populated for existing worktrees)
	Include  IncludeReport // populated by CreateSessionWorktree when .worktreeinclude ran
}

// StatusSummary summarizes uncommitted state inside a worktree.
type StatusSummary struct {
	Clean        bool
	Staged       int
	Unstaged     int
	Untracked    int
	ChangedFiles int
	Detached     bool
}

// IncludeReport lists relative paths copied or skipped by `.worktreeinclude`.
// It never includes file contents so secrets in copied `.env.local` files are
// never echoed to logs or terminal output (SEC-2).
type IncludeReport struct {
	Copied  []string
	Skipped []string
}

// DefaultWorktreeRoot returns $XDG_STATE_HOME/gravity/worktrees or
// ~/.local/state/gravity/worktrees (CLI-8, GIT-5).
func DefaultWorktreeRoot() string {
	if x := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); x != "" {
		return filepath.Join(x, "gravity", "worktrees")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "gravity", "worktrees")
}

// ValidateWorktreeName checks that name is a safe single-segment identifier
// immune to git option injection (`-...`), path traversal (`..`, `/`, `\`),
// and invalid git ref syntax.
func ValidateWorktreeName(name string) error {
	if name == "" {
		return fmt.Errorf("worktree name is empty")
	}
	if strings.HasPrefix(name, "-") {
		return fmt.Errorf("worktree name %q must not start with '-'", name)
	}
	if strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("worktree name %q must not contain path separators or '..'", name)
	}
	if strings.HasSuffix(name, ".") || strings.HasSuffix(name, ".lock") {
		return fmt.Errorf("worktree name %q has invalid suffix", name)
	}
	if !validWorktreeNameRe.MatchString(name) {
		return fmt.Errorf("worktree name %q contains unsupported characters (use letters, digits, '.', '_', '-')", name)
	}
	return nil
}

// ValidateGitRef checks that ref cannot be interpreted as a git option or
// contain whitespace/control characters or unsafe revision syntax.
func ValidateGitRef(ref string) error {
	if ref == "" {
		return nil // empty means HEAD
	}
	if strings.HasPrefix(ref, "-") {
		return fmt.Errorf("git ref %q must not start with '-'", ref)
	}
	if strings.Contains(ref, "..") || strings.Contains(ref, "@{") || strings.ContainsAny(ref, " \t\r\n\\") {
		return fmt.Errorf("git ref %q contains forbidden characters", ref)
	}
	for _, r := range ref {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			return fmt.Errorf("git ref %q contains control characters", ref)
		}
	}
	return nil
}

// CreateSessionWorktree creates a managed git worktree for repoRoot under
// DefaultWorktreeRoot() (`<repo>-<name>`) branched from ref (default HEAD) and
// applies `.worktreeinclude` if present (GIT-5).
func CreateSessionWorktree(ctx context.Context, repoRoot, name, ref string) (Worktree, error) {
	return CreateSessionWorktreeIn(ctx, repoRoot, DefaultWorktreeRoot(), name, ref)
}

// CreateSessionWorktreeIn is CreateSessionWorktree with an explicit managed
// worktree base directory (for tests and custom state roots).
func CreateSessionWorktreeIn(ctx context.Context, repoRoot, baseDir, name, ref string) (Worktree, error) {
	top, err := resolveRepoTopLevel(ctx, repoRoot)
	if err != nil {
		return Worktree{}, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = generateWorktreeName()
	}
	if err := ValidateWorktreeName(name); err != nil {
		return Worktree{}, err
	}
	ref = strings.TrimSpace(ref)
	if err := ValidateGitRef(ref); err != nil {
		return Worktree{}, err
	}
	if strings.TrimSpace(baseDir) == "" {
		baseDir = DefaultWorktreeRoot()
	}
	if err := os.MkdirAll(baseDir, 0o700); err != nil {
		return Worktree{}, err
	}
	if err := os.Chmod(baseDir, 0o700); err != nil {
		return Worktree{}, err
	}
	canonBase, err := canonicalExistingDir(baseDir)
	if err != nil {
		return Worktree{}, err
	}

	slug := sanitizeRepoSlug(filepath.Base(top))
	dirName := slug + "-" + name
	targetPath := filepath.Join(canonBase, dirName)
	if !isStrictlyContained(canonBase, targetPath) {
		return Worktree{}, errs.New(errs.ReasonPathOutsideWorkspace,
			"worktree target escapes managed worktrees directory",
			map[string]string{"name": name})
	}

	// Fail closed with WORKTREE_CONFLICT if the directory or branch already exists.
	if _, err := os.Lstat(targetPath); err == nil {
		return Worktree{}, errs.New(errs.ReasonWorktreeConflict,
			fmt.Sprintf("worktree directory %q already exists", dirName),
			map[string]string{"name": name, "path": targetPath})
	}

	branch := worktreeBranchPrefix + name
	if branchExists(ctx, top, branch) {
		return Worktree{}, errs.New(errs.ReasonWorktreeConflict,
			fmt.Sprintf("git branch %q already exists", branch),
			map[string]string{"name": name, "branch": branch})
	}

	startRef := "HEAD"
	if ref != "" {
		if _, err := runGit(ctx, top, "rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}"); err != nil {
			return Worktree{}, fmt.Errorf("git ref %q does not resolve to a commit: %w", ref, err)
		}
		startRef = ref
	}

	if out, err := runGit(ctx, top, "worktree", "add", "-b", branch, "--", targetPath, startRef); err != nil {
		lower := strings.ToLower(out)
		if strings.Contains(lower, "already exists") || strings.Contains(lower, "already checked out") || strings.Contains(lower, "already used") {
			return Worktree{}, errs.New(errs.ReasonWorktreeConflict,
				fmt.Sprintf("worktree conflict creating %q: %s", name, strings.TrimSpace(out)),
				map[string]string{"name": name, "branch": branch})
		}
		return Worktree{}, fmt.Errorf("git worktree add %q: %s: %w", name, strings.TrimSpace(out), err)
	}

	canonTarget, err := canonicalExistingDir(targetPath)
	if err != nil {
		canonTarget = targetPath
	}

	// Apply `.worktreeinclude` if present; on security or copy failure, roll back
	// the newly created worktree cleanly so no half-initialized worktree lingers.
	inc, err := ApplyWorktreeInclude(top, canonTarget)
	if err != nil {
		_, _ = runGit(ctx, top, "worktree", "remove", "--force", "--", canonTarget)
		_, _ = runGit(ctx, top, "branch", "-D", "--", branch)
		return Worktree{}, err
	}

	headOut, _ := runGit(ctx, canonTarget, "rev-parse", "HEAD")
	st, _ := WorktreeStatus(ctx, canonTarget)
	return Worktree{
		Name:    name,
		Path:    canonTarget,
		Branch:  branch,
		Head:    strings.TrimSpace(headOut),
		Managed: true,
		Status:  st,
		Include: inc,
	}, nil
}

// ListSessionWorktrees returns all managed session worktrees for repoRoot
// under DefaultWorktreeRoot() (GIT-5).
func ListSessionWorktrees(ctx context.Context, repoRoot string) ([]Worktree, error) {
	return ListSessionWorktreesIn(ctx, repoRoot, DefaultWorktreeRoot())
}

// ListSessionWorktreesIn returns managed session worktrees for repoRoot under baseDir.
func ListSessionWorktreesIn(ctx context.Context, repoRoot, baseDir string) ([]Worktree, error) {
	top, err := resolveRepoTopLevel(ctx, repoRoot)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(baseDir) == "" {
		baseDir = DefaultWorktreeRoot()
	}
	canonBase, err := canonicalMaybeMissing(baseDir)
	if err != nil {
		return nil, err
	}
	slugPrefix := sanitizeRepoSlug(filepath.Base(top)) + "-"

	raw, err := runGit(ctx, top, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, fmt.Errorf("git worktree list: %w", err)
	}
	all := parseWorktreePorcelain(raw)
	var out []Worktree
	for _, wt := range all {
		canonWT, cerr := canonicalMaybeMissing(wt.Path)
		if cerr == nil {
			wt.Path = canonWT
		}
		if !isStrictlyContained(canonBase, wt.Path) {
			continue
		}
		baseName := filepath.Base(wt.Path)
		if !strings.HasPrefix(baseName, slugPrefix) {
			continue
		}
		wt.Name = strings.TrimPrefix(baseName, slugPrefix)
		wt.Managed = true
		if !wt.Prunable {
			if fi, serr := os.Stat(wt.Path); serr == nil && fi.IsDir() {
				if st, stErr := WorktreeStatus(ctx, wt.Path); stErr == nil {
					wt.Status = st
				}
			} else {
				wt.Prunable = true
			}
		}
		out = append(out, wt)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// RemoveSessionWorktree removes a managed session worktree by short name or
// path. When force is false, a dirty worktree is refused with WORKTREE_CONFLICT (GIT-5).
func RemoveSessionWorktree(ctx context.Context, repoRoot, nameOrPath string, force bool) error {
	return RemoveSessionWorktreeIn(ctx, repoRoot, DefaultWorktreeRoot(), nameOrPath, force)
}

// RemoveSessionWorktreeIn is RemoveSessionWorktree with an explicit baseDir.
func RemoveSessionWorktreeIn(ctx context.Context, repoRoot, baseDir, nameOrPath string, force bool) error {
	needle := strings.TrimSpace(nameOrPath)
	if needle == "" {
		return fmt.Errorf("worktree name or path is empty")
	}
	top, err := resolveRepoTopLevel(ctx, repoRoot)
	if err != nil {
		return err
	}
	list, err := ListSessionWorktreesIn(ctx, top, baseDir)
	if err != nil {
		return err
	}
	canonNeedle, _ := canonicalMaybeMissing(needle)
	var match *Worktree
	for i := range list {
		wt := &list[i]
		if wt.Name == needle || wt.Path == needle || (canonNeedle != "" && wt.Path == canonNeedle) {
			match = wt
			break
		}
	}
	if match == nil {
		return fmt.Errorf("managed worktree %q not found", needle)
	}
	if !force && !match.Prunable {
		st, stErr := WorktreeStatus(ctx, match.Path)
		if stErr == nil && !st.Clean {
			return errs.New(errs.ReasonWorktreeConflict,
				fmt.Sprintf("worktree %q has %d uncommitted change(s); pass --force to remove", match.Name, st.ChangedFiles),
				map[string]string{"name": match.Name, "path": match.Path})
		}
	}

	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	args = append(args, "--", match.Path)
	if out, err := runGit(ctx, top, args...); err != nil {
		if match.Prunable {
			_, _ = runGit(ctx, top, "worktree", "prune")
		} else {
			return fmt.Errorf("git worktree remove %q: %s: %w", match.Name, strings.TrimSpace(out), err)
		}
	}
	// Clean up the managed gravity/<name> branch when present.
	if strings.HasPrefix(match.Branch, worktreeBranchPrefix) && branchExists(ctx, top, match.Branch) {
		flag := "-d"
		if force {
			flag = "-D"
		}
		_, _ = runGit(ctx, top, "branch", flag, "--", match.Branch)
	}
	return nil
}

// PruneSessionWorktrees prunes stale git worktree administrative metadata and
// removes orphaned directories for repoRoot under DefaultWorktreeRoot() (GIT-5).
func PruneSessionWorktrees(ctx context.Context, repoRoot string) ([]string, error) {
	return PruneSessionWorktreesIn(ctx, repoRoot, DefaultWorktreeRoot())
}

// PruneSessionWorktreesIn is PruneSessionWorktrees with an explicit baseDir.
func PruneSessionWorktreesIn(ctx context.Context, repoRoot, baseDir string) ([]string, error) {
	top, err := resolveRepoTopLevel(ctx, repoRoot)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(baseDir) == "" {
		baseDir = DefaultWorktreeRoot()
	}
	list, err := ListSessionWorktreesIn(ctx, top, baseDir)
	if err != nil {
		return nil, err
	}
	var pruned []string
	activePaths := map[string]bool{}
	for _, wt := range list {
		if wt.Prunable {
			pruned = append(pruned, wt.Name)
		} else {
			activePaths[wt.Path] = true
		}
	}
	if out, err := runGit(ctx, top, "worktree", "prune"); err != nil {
		return nil, fmt.Errorf("git worktree prune: %s: %w", strings.TrimSpace(out), err)
	}

	// Clean any leftover orphaned worktree directories under baseDir ONLY when
	// their `.git` file proves they belonged to THIS repository's worktree
	// admin dir (<git-common-dir>/worktrees/...). Never delete directories
	// belonging to another repository (e.g. `my` vs `my-app`, or two repos both
	// named `app`) or directories without a `.git` file pointing to this repo.
	if commonGitDir, cerr := resolveRepoCommonGitDir(ctx, top); cerr == nil {
		worktreesAdminDir := filepath.Join(commonGitDir, "worktrees")
		if canonBase, berr := canonicalExistingDir(baseDir); berr == nil {
			slugPrefix := sanitizeRepoSlug(filepath.Base(top)) + "-"
			if ents, rerr := os.ReadDir(canonBase); rerr == nil {
				for _, e := range ents {
					if !e.IsDir() || !strings.HasPrefix(e.Name(), slugPrefix) {
						continue
					}
					full := filepath.Join(canonBase, e.Name())
					if fi, lerr := os.Lstat(full); lerr != nil || fi.Mode()&os.ModeSymlink != 0 {
						continue
					}
					if activePaths[full] || !isStrictlyContained(canonBase, full) {
						continue
					}
					if !dirOwnedByRepoWorktrees(full, worktreesAdminDir) {
						continue
					}
					if rerr := os.RemoveAll(full); rerr == nil {
						pruned = append(pruned, strings.TrimPrefix(e.Name(), slugPrefix))
					}
				}
			}
		}
	}
	sort.Strings(pruned)
	return pruned, nil
}

func resolveRepoCommonGitDir(ctx context.Context, top string) (string, error) {
	out, err := runGit(ctx, top, "rev-parse", "--git-common-dir")
	if err != nil {
		return "", err
	}
	p := strings.TrimSpace(out)
	if p == "" {
		return "", errors.New("empty git-common-dir")
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(top, p)
	}
	return canonicalExistingDir(p)
}

// dirOwnedByRepoWorktrees verifies that dir contains a regular `.git` file
// whose `gitdir:` target resolves strictly inside worktreesAdminDir
// (`<repo>/.git/worktrees/`).
func dirOwnedByRepoWorktrees(dir, worktreesAdminDir string) bool {
	dotGit := filepath.Join(dir, ".git")
	fi, err := os.Lstat(dotGit)
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	raw, err := readBoundedRegularFile(dotGit, maxDotGitFileBytes)
	if err != nil {
		return false
	}
	line := strings.TrimSpace(string(raw))
	gd, ok := strings.CutPrefix(line, "gitdir:")
	if !ok {
		return false
	}
	gd = strings.TrimSpace(gd)
	if gd == "" {
		return false
	}
	if !filepath.IsAbs(gd) {
		gd = filepath.Join(dir, gd)
	}
	canonGD, err := canonicalMaybeMissing(gd)
	if err != nil {
		return false
	}
	return isStrictlyContained(worktreesAdminDir, canonGD)
}

// WorktreeStatus inspects wtPath using read-only `git status --porcelain=v1 -z`
// and reports whether the worktree is clean or dirty (GIT-2, GIT-5).
func WorktreeStatus(ctx context.Context, wtPath string) (StatusSummary, error) {
	out, err := runGit(ctx, wtPath, "status", "--porcelain=v1", "-z")
	if err != nil {
		return StatusSummary{}, fmt.Errorf("git status: %w", err)
	}
	st := parsePorcelainStatusZ(out)
	if branchOut, berr := runGit(ctx, wtPath, "symbolic-ref", "--quiet", "HEAD"); berr != nil || strings.TrimSpace(branchOut) == "" {
		st.Detached = true
	}
	return st, nil
}

func parsePorcelainStatusZ(raw string) StatusSummary {
	var st StatusSummary
	if raw == "" {
		st.Clean = true
		return st
	}
	records := strings.Split(raw, "\x00")
	for i := 0; i < len(records); i++ {
		rec := records[i]
		if len(rec) < 3 {
			continue
		}
		x, y := rec[0], rec[1]
		st.ChangedFiles++
		if x == '?' && y == '?' {
			st.Untracked++
			continue
		}
		if x != ' ' && x != '?' {
			st.Staged++
		}
		if y != ' ' && y != '?' {
			st.Unstaged++
		}
		// Renamed/copied records carry an extra NUL-terminated original path.
		if x == 'R' || x == 'C' || y == 'R' || y == 'C' {
			i++
		}
	}
	st.Clean = st.ChangedFiles == 0
	return st
}

// ApplyWorktreeInclude reads `<repoRoot>/.worktreeinclude` (if present) and
// copies matched files into wtPath. Every pattern and every resolved source
// path is strictly validated to remain inside repoRoot: `..`, absolute paths,
// backslashes, `.git` paths, and symlinks resolving outside repoRoot are
// refused fail-closed with PATH_OUTSIDE_WORKSPACE (GIT-5, WS-5). File modes
// are preserved and file contents are never echoed.
func ApplyWorktreeInclude(repoRoot, wtPath string) (IncludeReport, error) {
	var rep IncludeReport
	canonRepo, err := canonicalExistingDir(repoRoot)
	if err != nil {
		return rep, err
	}
	canonWT, err := canonicalExistingDir(wtPath)
	if err != nil {
		return rep, err
	}

	incFile := filepath.Join(canonRepo, WorktreeIncludeFile)
	fi, err := os.Lstat(incFile)
	if err != nil {
		if os.IsNotExist(err) {
			return rep, nil
		}
		return rep, err
	}
	realInc := incFile
	// Refuse if `.worktreeinclude` itself is a symlink escaping repoRoot or targeting `.git`.
	if fi.Mode()&os.ModeSymlink != 0 {
		resolved, rerr := filepath.EvalSymlinks(incFile)
		if rerr != nil || !isAllowedIncludeTarget(canonRepo, resolved) {
			return rep, errs.New(errs.ReasonPathOutsideWorkspace,
				".worktreeinclude symlink escapes repository root or targets .git",
				map[string]string{"path": WorktreeIncludeFile})
		}
		realInc = resolved
	}
	rawBytes, err := readBoundedRegularFile(realInc, maxIncludeConfigBytes)
	if err != nil {
		return rep, fmt.Errorf("read %s: %w", WorktreeIncludeFile, err)
	}
	rules, err := parseWorktreeIncludeRules(string(rawBytes))
	if err != nil {
		return rep, err
	}
	if len(rules) == 0 {
		return rep, nil
	}

	// Collect all matching relative paths in repoRoot.
	matched := map[string]bool{}
	walkErr := filepath.WalkDir(canonRepo, func(p string, d fs.DirEntry, werr error) error {
		if werr != nil {
			return werr
		}
		if p == canonRepo {
			return nil
		}
		rel, rerr := filepath.Rel(canonRepo, p)
		if rerr != nil {
			return rerr
		}
		relSlash := filepath.ToSlash(rel)
		// Never copy anything under `.git`.
		if hasDotGitSegment(relSlash) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		isDir := d.IsDir()
		if d.Type()&os.ModeSymlink != 0 {
			// Check whether this symlink matches any include rule; if it does,
			// validate its real target strictly inside canonRepo and outside .git (fail closed!).
			if matchIncludeRules(rules, relSlash, false) || matchIncludeRules(rules, relSlash, true) {
				realTarget, serr := filepath.EvalSymlinks(p)
				if serr != nil || !isAllowedIncludeTarget(canonRepo, realTarget) {
					return errs.New(errs.ReasonPathOutsideWorkspace,
						fmt.Sprintf(".worktreeinclude matched symlink %q escaping repository root or targeting .git", relSlash),
						map[string]string{"path": relSlash})
				}
				tfi, stErr := os.Stat(realTarget)
				if stErr != nil {
					return stErr
				}
				if tfi.Mode().IsRegular() {
					matched[relSlash] = true
				}
			}
			return nil
		}
		if isDir {
			// If a directory itself matches (e.g. `local-config/`), include regular
			// files inside it via parent-prefix matching while walking its children.
			return nil
		}
		if matchIncludeRules(rules, relSlash, false) {
			matched[relSlash] = true
		}
		return nil
	})
	if walkErr != nil {
		return rep, walkErr
	}

	// Also validate explicit non-glob include rules directly so a rule naming
	// `symdir/secret.env` (where `symdir` is a directory symlink escaping
	// repoRoot or pointing into `.git` that filepath.WalkDir did not descend
	// into) is caught fail-closed.
	for _, r := range rules {
		if r.negate || strings.ContainsAny(r.pattern, "*?[") {
			continue
		}
		cand := filepath.Join(canonRepo, filepath.FromSlash(r.pattern))
		if _, lerr := os.Lstat(cand); lerr == nil {
			realCand, serr := filepath.EvalSymlinks(cand)
			if serr != nil || !isAllowedIncludeTarget(canonRepo, realCand) {
				return rep, errs.New(errs.ReasonPathOutsideWorkspace,
					fmt.Sprintf(".worktreeinclude path %q resolves outside repository root or into .git", r.pattern),
					map[string]string{"path": r.pattern})
			}
		} else {
			// Check whether an intermediate parent directory is an escaping symlink.
			parts := strings.Split(r.pattern, "/")
			cur := canonRepo
			for _, seg := range parts {
				cur = filepath.Join(cur, seg)
				fi, serr := os.Lstat(cur)
				if serr != nil {
					break
				}
				if fi.Mode()&os.ModeSymlink != 0 {
					realCur, eerr := filepath.EvalSymlinks(cur)
					if eerr != nil || !isAllowedIncludeTarget(canonRepo, realCur) {
						return rep, errs.New(errs.ReasonPathOutsideWorkspace,
							fmt.Sprintf(".worktreeinclude path %q traverses symlink outside repository root or into .git", r.pattern),
							map[string]string{"path": r.pattern})
					}
				}
			}
		}
	}

	rels := make([]string, 0, len(matched))
	for r := range matched {
		rels = append(rels, r)
	}
	sort.Strings(rels)

	if len(rels) > maxIncludeFiles {
		return rep, fmt.Errorf(".worktreeinclude matched %d files (limit %d)", len(rels), maxIncludeFiles)
	}

	var totalBytes int64
	for _, relSlash := range rels {
		src := filepath.Join(canonRepo, filepath.FromSlash(relSlash))
		realSrc, rerr := filepath.EvalSymlinks(src)
		if rerr != nil || !isAllowedIncludeTarget(canonRepo, realSrc) {
			return rep, errs.New(errs.ReasonPathOutsideWorkspace,
				fmt.Sprintf(".worktreeinclude source %q resolves outside repository root or into .git", relSlash),
				map[string]string{"path": relSlash})
		}
		sfi, serr := os.Stat(realSrc)
		if serr != nil {
			return rep, serr
		}
		if !sfi.Mode().IsRegular() {
			rep.Skipped = append(rep.Skipped, relSlash)
			continue
		}
		if sfi.Size() > maxIncludeSingleBytes {
			return rep, fmt.Errorf(".worktreeinclude file %q exceeds per-file limit (%d bytes)", relSlash, maxIncludeSingleBytes)
		}
		totalBytes += sfi.Size()
		if totalBytes > maxIncludeTotalBytes {
			return rep, fmt.Errorf(".worktreeinclude exceeds total copy limit (%d bytes)", maxIncludeTotalBytes)
		}

		dst := filepath.Join(canonWT, filepath.FromSlash(relSlash))
		if !isStrictlyContained(canonWT, dst) {
			return rep, errs.New(errs.ReasonPathOutsideWorkspace,
				fmt.Sprintf(".worktreeinclude destination %q escapes worktree", relSlash),
				map[string]string{"path": relSlash})
		}
		if err := ensureNoSymlinkEscape(canonWT, dst); err != nil {
			return rep, err
		}
		if err := copyFileAtomicPreservingMode(realSrc, dst, sfi.Mode().Perm()); err != nil {
			return rep, err
		}
		rep.Copied = append(rep.Copied, relSlash)
	}
	return rep, nil
}

type includeRule struct {
	pattern  string
	negate   bool
	dirOnly  bool
	anchored bool
}

// parseWorktreeIncludeRules validates every non-comment line of `.worktreeinclude`
// and refuses absolute paths, `..` traversal, backslashes, drive prefixes, and `.git`.
func parseWorktreeIncludeRules(content string) ([]includeRule, error) {
	var rules []includeRule
	for idx, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimRight(rawLine, "\r \t")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		negate := false
		body := line
		if strings.HasPrefix(body, "!") {
			negate = true
			body = body[1:]
		}
		if body == "" {
			continue
		}
		if strings.ContainsRune(body, '\x00') {
			return nil, errs.New(errs.ReasonPathOutsideWorkspace,
				fmt.Sprintf(".worktreeinclude line %d contains NUL byte", idx+1),
				map[string]string{"line": fmt.Sprint(idx + 1)})
		}
		if strings.ContainsRune(body, '\\') {
			return nil, errs.New(errs.ReasonPathOutsideWorkspace,
				fmt.Sprintf(".worktreeinclude line %d must not contain backslashes", idx+1),
				map[string]string{"line": fmt.Sprint(idx + 1)})
		}
		if strings.HasPrefix(body, "/") || (len(body) >= 2 && body[1] == ':') {
			return nil, errs.New(errs.ReasonPathOutsideWorkspace,
				fmt.Sprintf(".worktreeinclude line %d must not use an absolute path", idx+1),
				map[string]string{"line": fmt.Sprint(idx + 1), "pattern": body})
		}
		dirOnly := strings.HasSuffix(body, "/")
		trimmed := strings.TrimSuffix(body, "/")
		for _, seg := range strings.Split(trimmed, "/") {
			if seg == ".." || seg == "." || seg == "" {
				return nil, errs.New(errs.ReasonPathOutsideWorkspace,
					fmt.Sprintf(".worktreeinclude line %d contains forbidden path segment %q", idx+1, seg),
					map[string]string{"line": fmt.Sprint(idx + 1), "pattern": body})
			}
			if strings.EqualFold(seg, ".git") {
				return nil, errs.New(errs.ReasonPathOutsideWorkspace,
					fmt.Sprintf(".worktreeinclude line %d must not target .git", idx+1),
					map[string]string{"line": fmt.Sprint(idx + 1), "pattern": body})
			}
		}
		rules = append(rules, includeRule{
			pattern:  trimmed,
			negate:   negate,
			dirOnly:  dirOnly,
			anchored: strings.Contains(trimmed, "/"),
		})
	}
	return rules, nil
}

func matchIncludeRules(rules []includeRule, relSlash string, isDir bool) bool {
	included := false
	for _, r := range rules {
		if r.matches(relSlash, isDir) {
			included = !r.negate
		}
	}
	return included
}

func (r includeRule) matches(relSlash string, isDir bool) bool {
	if r.dirOnly {
		// Directory rule `foo/` matches directory `foo` AND any file inside `foo/...`.
		if isDir && matchPathPattern(r.pattern, relSlash, r.anchored) {
			return true
		}
		parts := strings.Split(relSlash, "/")
		for i := 1; i < len(parts); i++ {
			prefix := strings.Join(parts[:i], "/")
			if matchPathPattern(r.pattern, prefix, r.anchored) {
				return true
			}
		}
		return false
	}
	// Also treat a plain directory name matching a parent prefix if anchored (e.g. `certs` or `a/b`).
	if matchPathPattern(r.pattern, relSlash, r.anchored) {
		return true
	}
	return false
}

func matchPathPattern(pattern, relSlash string, anchored bool) bool {
	if strings.Contains(pattern, "**") {
		return matchDoublestar(pattern, relSlash)
	}
	if anchored {
		ok, _ := filepath.Match(pattern, relSlash)
		return ok
	}
	for _, comp := range strings.Split(relSlash, "/") {
		if ok, _ := filepath.Match(pattern, comp); ok {
			return true
		}
	}
	return false
}

func matchDoublestar(pattern, path string) bool {
	pSegs := strings.Split(pattern, "/")
	sSegs := strings.Split(path, "/")
	return matchSegs(pSegs, sSegs)
}

func matchSegs(pSegs, sSegs []string) bool {
	for len(pSegs) > 0 {
		if pSegs[0] == "**" {
			// Skip consecutive **
			for len(pSegs) > 1 && pSegs[1] == "**" {
				pSegs = pSegs[1:]
			}
			if len(pSegs) == 1 {
				return true
			}
			for i := 0; i <= len(sSegs); i++ {
				if matchSegs(pSegs[1:], sSegs[i:]) {
					return true
				}
			}
			return false
		}
		if len(sSegs) == 0 {
			return false
		}
		ok, _ := filepath.Match(pSegs[0], sSegs[0])
		if !ok {
			return false
		}
		pSegs = pSegs[1:]
		sSegs = sSegs[1:]
	}
	return len(sSegs) == 0
}

func ensureNoSymlinkEscape(canonRoot, dst string) error {
	rel, err := filepath.Rel(canonRoot, dst)
	if err != nil {
		return err
	}
	cur := canonRoot
	for _, seg := range strings.Split(rel, string(os.PathSeparator)) {
		cur = filepath.Join(cur, seg)
		fi, err := os.Lstat(cur)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return errs.New(errs.ReasonPathOutsideWorkspace,
				fmt.Sprintf("worktree destination %q crosses a symlink", rel),
				map[string]string{"path": rel})
		}
	}
	return nil
}

func copyFileAtomicPreservingMode(src, dst string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	if fi, serr := in.Stat(); serr != nil {
		return serr
	} else if !fi.Mode().IsRegular() {
		return fmt.Errorf(".worktreeinclude source %q is not a regular file", src)
	}

	tmp, err := os.CreateTemp(filepath.Dir(dst), ".wtinc-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	n, err := io.Copy(tmp, io.LimitReader(in, maxIncludeSingleBytes+1))
	if err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if n > maxIncludeSingleBytes {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf(".worktreeinclude file exceeds per-file limit (%d bytes)", maxIncludeSingleBytes)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		cleanup()
		return err
	}
	return nil
}

func parseWorktreePorcelain(raw string) []Worktree {
	var out []Worktree
	var cur *Worktree
	flush := func() {
		if cur != nil && cur.Path != "" {
			out = append(out, *cur)
		}
		cur = nil
	}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			flush()
			continue
		}
		switch {
		case strings.HasPrefix(line, "worktree "):
			flush()
			cur = &Worktree{Path: strings.TrimPrefix(line, "worktree ")}
		case cur == nil:
			continue
		case strings.HasPrefix(line, "HEAD "):
			cur.Head = strings.TrimPrefix(line, "HEAD ")
		case strings.HasPrefix(line, "branch "):
			ref := strings.TrimPrefix(line, "branch ")
			cur.Branch = strings.TrimPrefix(ref, "refs/heads/")
		case line == "bare":
			cur.Bare = true
		case line == "locked" || strings.HasPrefix(line, "locked "):
			cur.Locked = true
		case line == "prunable" || strings.HasPrefix(line, "prunable "):
			cur.Prunable = true
		}
	}
	flush()
	return out
}

func resolveRepoTopLevel(ctx context.Context, dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		var err error
		dir, err = os.Getwd()
		if err != nil {
			return "", err
		}
	}
	out, err := runGit(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", fmt.Errorf("not inside a git repository: %w", err)
	}
	top := strings.TrimSpace(out)
	if top == "" {
		return "", errors.New("git rev-parse returned empty toplevel")
	}
	return canonicalExistingDir(top)
}

func branchExists(ctx context.Context, repoRoot, branch string) bool {
	_, err := runGit(ctx, repoRoot, "show-ref", "--verify", "--quiet", "refs/heads/"+branch)
	return err == nil
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	return RunHardenedGit(ctx, dir, args...)
}

func readBoundedRegularFile(path string, maxBytes int64) ([]byte, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%q is not a regular file", path)
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fstat, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fstat.Mode().IsRegular() {
		return nil, fmt.Errorf("%q is not a regular file", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("%q exceeds maximum allowed size (%d bytes)", path, maxBytes)
	}
	return data, nil
}

func hasDotGitSegment(relSlash string) bool {
	for _, seg := range strings.Split(relSlash, "/") {
		if strings.EqualFold(seg, ".git") {
			return true
		}
	}
	return false
}

func isAllowedIncludeTarget(canonRepo, target string) bool {
	if !isStrictlyContained(canonRepo, target) {
		return false
	}
	rel, err := filepath.Rel(canonRepo, target)
	if err != nil {
		return false
	}
	return !hasDotGitSegment(filepath.ToSlash(rel))
}

func sanitizeRepoSlug(base string) string {
	s := validRepoSlugRe.ReplaceAllString(base, "-")
	s = strings.Trim(s, ".-")
	if s == "" {
		return "repo"
	}
	if len(s) > 48 {
		s = s[:48]
	}
	return s
}

func generateWorktreeName() string {
	var b [3]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("wt-%s-%s", time.Now().UTC().Format("20060102-150405"), hex.EncodeToString(b[:]))
}

func canonicalExistingDir(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	return filepath.Clean(real), nil
}

func canonicalMaybeMissing(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(real), nil
	}
	// Resolve longest existing prefix for missing directories (e.g. prunable worktrees).
	cur := filepath.Clean(abs)
	rest := ""
	for {
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.Clean(filepath.Join(real, rest)), nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.Clean(abs), nil
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

func isStrictlyContained(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel != "" && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}
