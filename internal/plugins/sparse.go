package plugins

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Partial/sparse git checkout helpers for marketplaces (EXT-12).
//
// Marketplaces cloned with `--filter=blob:none --sparse` initially check out
// only `.gravity-plugin/` (plus top-level files like CHANGELOG.md). Individual
// plugin subtrees are materialized on demand via `git sparse-checkout add` only
// after path containment validation (`containPath`).

var scpGitURLRe = regexp.MustCompile(`^git@([A-Za-z0-9][A-Za-z0-9._-]*):([^:\s].*)$`)

// isGitSource reports whether source looks like a git URL (including remote
// helpers and legacy schemes so they are routed through validateGitURL and
// rejected rather than treated as local filesystem paths).
func isGitSource(source string) bool {
	s := strings.TrimSpace(source)
	return strings.HasSuffix(s, ".git") ||
		strings.HasPrefix(s, "http://") ||
		strings.HasPrefix(s, "https://") ||
		strings.HasPrefix(s, "git://") ||
		strings.HasPrefix(s, "git@") ||
		strings.HasPrefix(s, "ssh://") ||
		strings.HasPrefix(s, "file://") ||
		strings.Contains(s, "::")
}

// validateGitURL enforces an explicit transport allowlist (https://, ssh://,
// file://, or SCP-style git@<host>:<path>), rejecting git remote-helper
// transports (`ext::`, `fd::`, etc.), plaintext `http://`, control runes, and
// leading dashes that could be interpreted as git flags.
func validateGitURL(raw string) error {
	u := strings.TrimSpace(raw)
	if u == "" {
		return fmt.Errorf("empty git URL")
	}
	if strings.HasPrefix(u, "-") {
		return fmt.Errorf("git URL must not start with '-'")
	}
	if strings.ContainsAny(u, "\x00\r\n") || hasUnsafeControl(u) {
		return fmt.Errorf("git URL contains control characters")
	}
	if strings.Contains(u, "::") {
		return fmt.Errorf("git remote-helper transport syntax '::' is forbidden")
	}
	if strings.HasPrefix(u, "git@") {
		m := scpGitURLRe.FindStringSubmatch(u)
		if len(m) != 3 || strings.HasPrefix(m[1], "-") || strings.HasPrefix(m[2], "-") {
			return fmt.Errorf("invalid SCP git URL %q", u)
		}
		return nil
	}
	parsed, err := url.Parse(u)
	if err != nil {
		return fmt.Errorf("invalid git URL: %w", err)
	}
	switch parsed.Scheme {
	case "https", "ssh":
		if parsed.Host == "" || strings.HasPrefix(parsed.Hostname(), "-") {
			return fmt.Errorf("git URL %q missing valid host", u)
		}
		return nil
	case "file":
		if parsed.Path == "" || strings.HasPrefix(parsed.Path, "-") {
			return fmt.Errorf("git file URL %q missing valid path", u)
		}
		return nil
	default:
		return fmt.Errorf("unsupported git URL scheme %q (allowed: https, ssh, file, git@host:path)", parsed.Scheme)
	}
}

// validateSparseRelPath validates rel inside base using containPath and returns
// a normalized slash-separated path safe to pass to `git sparse-checkout`.
func validateSparseRelPath(base, rel string) (string, error) {
	if strings.ContainsRune(rel, '\x00') {
		return "", fmt.Errorf("path contains NUL byte")
	}
	cand, err := containPath(base, rel)
	if err != nil {
		return "", err
	}
	baseAbs, err := filepath.Abs(base)
	if err != nil {
		return "", err
	}
	baseReal := baseAbs
	if r, err := filepath.EvalSymlinks(baseAbs); err == nil {
		baseReal = r
	}
	relClean, err := filepath.Rel(baseReal, cand)
	if err != nil || relClean == ".." || strings.HasPrefix(relClean, ".."+string(filepath.Separator)) {
		relClean, err = filepath.Rel(baseAbs, cand)
		if err != nil {
			return "", err
		}
	}
	if relClean == ".." || strings.HasPrefix(relClean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("sparse path escapes marketplace root")
	}
	slash := filepath.ToSlash(relClean)
	if strings.HasPrefix(slash, "-") {
		return "", fmt.Errorf("sparse path must not start with '-'")
	}
	return slash, nil
}

func runGit(ctx context.Context, dir string, args ...string) (string, error) {
	full := []string{"-c", "protocol.ext.allow=never"}
	if dir != "" {
		full = append(full, "-C", dir)
	}
	full = append(full, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// gitCloneSparse performs a partial blobless shallow sparse clone checking out
// only the marketplace manifest directory (.gravity-plugin) initially.
func gitCloneSparse(ctx context.Context, url, dest string) error {
	if err := validateGitURL(url); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o700); err != nil {
		return err
	}
	if out, err := runGit(ctx, "", "clone", "--filter=blob:none", "--depth", "1", "--sparse", "--", url, dest); err != nil {
		_ = os.RemoveAll(dest)
		return fmt.Errorf("git sparse clone: %w: %s", err, strings.TrimSpace(out))
	}
	if out, err := runGit(ctx, dest, "sparse-checkout", "set", "--cone", "--", pluginDir); err != nil {
		_ = os.RemoveAll(dest)
		return fmt.Errorf("git sparse-checkout set: %w: %s", err, strings.TrimSpace(out))
	}
	return nil
}

// gitSparseAdd adds a validated plugin subdirectory to a sparse-cloned
// marketplace working tree so its files are materialized on disk.
func gitSparseAdd(ctx context.Context, repoDir, relPath string) error {
	cleanRel, err := validateSparseRelPath(repoDir, relPath)
	if err != nil {
		return err
	}
	if cleanRel == "." {
		if out, err := runGit(ctx, repoDir, "sparse-checkout", "disable"); err != nil {
			return fmt.Errorf("git sparse-checkout disable: %w: %s", err, strings.TrimSpace(out))
		}
		return nil
	}
	if out, err := runGit(ctx, repoDir, "sparse-checkout", "add", "--", cleanRel); err != nil {
		return fmt.Errorf("git sparse-checkout add %q: %w: %s", cleanRel, err, strings.TrimSpace(out))
	}
	return nil
}

// gitIsSparse reports whether dir is a git working tree with sparse-checkout enabled.
func gitIsSparse(ctx context.Context, dir string) bool {
	out, err := runGit(ctx, dir, "config", "--bool", "--get", "core.sparseCheckout")
	return err == nil && strings.TrimSpace(out) == "true"
}

// gitPull fast-forwards a git-backed marketplace repository.
func gitPull(ctx context.Context, dir string) error {
	out, err := runGit(ctx, dir, "pull", "--ff-only")
	if err != nil {
		return fmt.Errorf("git pull: %w: %s", err, strings.TrimSpace(out))
	}
	return nil
}

// gitHeadSHA returns the full HEAD commit SHA for a git repository, or "" if
// dir is not a git repository.
func gitHeadSHA(ctx context.Context, dir string) string {
	out, err := runGit(ctx, dir, "rev-parse", "HEAD")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// gitRemoteOriginURL returns the configured origin remote URL of dir, or "".
func gitRemoteOriginURL(ctx context.Context, dir string) string {
	out, err := runGit(ctx, dir, "remote", "get-url", "origin")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// gitRecentLog returns up to limit recent one-line commit summaries for repoDir,
// optionally scoped to relPath inside repoDir.
func gitRecentLog(ctx context.Context, repoDir, relPath string, limit int) string {
	if limit <= 0 {
		limit = 10
	}
	args := []string{"log", "-n", strconv.Itoa(limit), "--date=short", "--pretty=format:%h %ad %s"}
	if relPath != "" && relPath != "." {
		cleanRel, err := validateSparseRelPath(repoDir, relPath)
		if err != nil {
			return ""
		}
		if cleanRel != "." {
			args = append(args, "--", cleanRel)
		}
	}
	out, err := runGit(ctx, repoDir, args...)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// gitCheckRemote verifies that the repository's origin remote is reachable
// within a bounded timeout without prompting for credentials.
func gitCheckRemote(ctx context.Context, dir string) error {
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
	}
	out, err := runGit(ctx, dir, "ls-remote", "--exit-code", "--heads", "origin")
	if err != nil {
		return fmt.Errorf("git remote unreachable: %w: %s", err, strings.TrimSpace(out))
	}
	return nil
}
