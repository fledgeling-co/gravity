package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/fledgeling-co/gravity/internal/errs"
)

func initTestRepo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not found")
	}
	dir := filepath.Join(t.TempDir(), "sample-repo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	gitExec := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Gravity Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Gravity Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
			"GIT_TERMINAL_PROMPT=0",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	gitExec("init", "-b", "main")
	_ = os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(".env.local\nconfig/*.local.json\nlocal-certs/\n"), 0o644)
	gitExec("add", "README.md", ".gitignore")
	gitExec("commit", "-m", "initial commit")
	return dir
}

// GIT-5: full managed worktree lifecycle: create, ref checkout, conflict, list,
// status, remove (dirty refusal vs force), prune, and option-injection guards.
func TestSessionWorktreeLifecycleAndConflicts(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)
	baseDir := filepath.Join(t.TempDir(), "worktrees")

	// Add a second commit and tag the first commit so --worktree-ref is exercised.
	firstSHA, err := runGit(ctx, repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	firstSHA = strings.TrimSpace(firstSHA)
	if _, err := runGit(ctx, repo, "tag", "v0.1-base"); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(repo, "second.txt"), []byte("two\n"), 0o644)
	cmd := exec.Command("git", "-C", repo, "add", "second.txt")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git add: %v %s", err, out)
	}
	cmd = exec.Command("git", "-C", repo, "-c", "user.name=Test", "-c", "user.email=t@e.com", "commit", "-m", "second")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v %s", err, out)
	}

	// Create worktree pinned to v0.1-base.
	wt, err := CreateSessionWorktreeIn(ctx, repo, baseDir, "feat-alpha", "v0.1-base")
	if err != nil {
		t.Fatalf("CreateSessionWorktreeIn: %v", err)
	}
	if wt.Name != "feat-alpha" || wt.Branch != "gravity/feat-alpha" || !wt.Managed || wt.Head != firstSHA {
		t.Fatalf("unexpected worktree metadata: %+v (want head=%s)", wt, firstSHA)
	}
	if !wt.Status.Clean {
		t.Fatalf("newly created worktree should be clean: %+v", wt.Status)
	}
	if fi, err := os.Stat(baseDir); err != nil || fi.Mode().Perm()&0o077 != 0 {
		t.Fatalf("worktrees baseDir mode = %o (err %v), want 0700", fi.Mode().Perm(), err)
	}

	// Duplicate name fails closed with WORKTREE_CONFLICT.
	_, err = CreateSessionWorktreeIn(ctx, repo, baseDir, "feat-alpha", "")
	var ge *errs.Error
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonWorktreeConflict {
		t.Fatalf("duplicate worktree = %v, want WORKTREE_CONFLICT", err)
	}

	// Auto-generated name works when name is empty.
	wtAuto, err := CreateSessionWorktreeIn(ctx, repo, baseDir, "", "")
	if err != nil || wtAuto.Name == "" {
		t.Fatalf("auto-named worktree = (%+v, %v)", wtAuto, err)
	}

	// List returns both managed worktrees.
	list, err := ListSessionWorktreesIn(ctx, repo, baseDir)
	if err != nil || len(list) != 2 {
		t.Fatalf("ListSessionWorktreesIn = %+v, err=%v (want 2)", list, err)
	}

	// Make feat-alpha dirty: remove without force must refuse with WORKTREE_CONFLICT.
	_ = os.WriteFile(filepath.Join(wt.Path, "dirty.txt"), []byte("uncommitted\n"), 0o644)
	st, err := WorktreeStatus(ctx, wt.Path)
	if err != nil || st.Clean || st.Untracked != 1 {
		t.Fatalf("WorktreeStatus(dirty) = (%+v, %v)", st, err)
	}
	err = RemoveSessionWorktreeIn(ctx, repo, baseDir, "feat-alpha", false)
	ge = nil
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonWorktreeConflict {
		t.Fatalf("remove dirty without force = %v, want WORKTREE_CONFLICT", err)
	}

	// Force remove succeeds and cleans branch.
	if err := RemoveSessionWorktreeIn(ctx, repo, baseDir, "feat-alpha", true); err != nil {
		t.Fatalf("remove dirty with force: %v", err)
	}
	if _, err := os.Stat(wt.Path); !os.IsNotExist(err) {
		t.Fatal("removed worktree directory still exists")
	}

	// Manually delete wtAuto directory -> List marks prunable -> Prune cleans it up.
	if err := os.RemoveAll(wtAuto.Path); err != nil {
		t.Fatal(err)
	}
	// Also place an orphaned directory owned by this repo (`.git` pointing to
	// this repo's `.git/worktrees/orphan`) under baseDir.
	orphanDir := filepath.Join(baseDir, "sample-repo-orphan")
	_ = os.MkdirAll(orphanDir, 0o700)
	_ = os.WriteFile(filepath.Join(orphanDir, ".git"), []byte("gitdir: "+filepath.Join(repo, ".git", "worktrees", "orphan")+"\n"), 0o600)

	pruned, err := PruneSessionWorktreesIn(ctx, repo, baseDir)
	if err != nil {
		t.Fatalf("PruneSessionWorktreesIn: %v", err)
	}
	if len(pruned) < 2 {
		t.Fatalf("expected at least 2 pruned items (deleted + orphan), got %v", pruned)
	}
	if _, err := os.Stat(orphanDir); !os.IsNotExist(err) {
		t.Fatal("orphan worktree dir was not pruned")
	}
}

// Regression test: PruneSessionWorktreesIn must NEVER delete another repo's
// active worktree when repo basenames share a prefix (`my` vs `my-app`) or are
// identical (`/a/app` vs `/b/app`), nor delete unrelated dirs without a `.git`
// file pointing inside this repo's `.git/worktrees/`.
func TestPruneDoesNotDeleteOtherReposWorktrees(t *testing.T) {
	ctx := context.Background()
	initNamedRepo := func(parent, name string) string {
		t.Helper()
		dir := filepath.Join(parent, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		run := func(args ...string) {
			t.Helper()
			cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
			cmd.Env = append(os.Environ(),
				"GIT_AUTHOR_NAME=Test",
				"GIT_AUTHOR_EMAIL=test@example.com",
				"GIT_COMMITTER_NAME=Test",
				"GIT_COMMITTER_EMAIL=test@example.com",
				"GIT_TERMINAL_PROMPT=0",
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
		run("init", "-b", "main")
		_ = os.WriteFile(filepath.Join(dir, "README.md"), []byte(name+"\n"), 0o644)
		run("add", "README.md")
		run("commit", "-m", "init")
		return dir
	}

	tmp := t.TempDir()
	baseDir := filepath.Join(tmp, "worktrees")

	// Case 1: prefix-colliding repo names (`my` vs `my-app`).
	repoMy := initNamedRepo(tmp, "my")
	repoMyApp := initNamedRepo(tmp, "my-app")
	wtMyApp, err := CreateSessionWorktreeIn(ctx, repoMyApp, baseDir, "feat", "")
	if err != nil {
		t.Fatalf("CreateSessionWorktreeIn(my-app): %v", err)
	}
	uncommittedB := filepath.Join(wtMyApp.Path, "uncommitted.txt")
	_ = os.WriteFile(uncommittedB, []byte("precious work\n"), 0o644)

	// Unrelated non-worktree directory matching `my-*`.
	unrelated := filepath.Join(baseDir, "my-notes")
	_ = os.MkdirAll(unrelated, 0o700)
	_ = os.WriteFile(filepath.Join(unrelated, "keep.txt"), []byte("keep\n"), 0o600)

	// Case 2: two distinct repos with identical basename `app`.
	repoAppA := initNamedRepo(filepath.Join(tmp, "org-a"), "app")
	repoAppB := initNamedRepo(filepath.Join(tmp, "org-b"), "app")
	wtAppB, err := CreateSessionWorktreeIn(ctx, repoAppB, baseDir, "live", "")
	if err != nil {
		t.Fatalf("CreateSessionWorktreeIn(org-b/app): %v", err)
	}
	uncommittedAppB := filepath.Join(wtAppB.Path, "work.txt")
	_ = os.WriteFile(uncommittedAppB, []byte("do not delete\n"), 0o644)

	// Prune from `my` must leave `my-app-feat` and `my-notes` intact!
	if _, err := PruneSessionWorktreesIn(ctx, repoMy, baseDir); err != nil {
		t.Fatalf("PruneSessionWorktreesIn(my): %v", err)
	}
	if _, err := os.Stat(uncommittedB); err != nil {
		t.Fatalf("DATA LOSS: pruning repo `my` deleted `my-app` active worktree: %v", err)
	}
	if _, err := os.Stat(filepath.Join(unrelated, "keep.txt")); err != nil {
		t.Fatalf("DATA LOSS: pruning repo `my` deleted unrelated directory: %v", err)
	}

	// Prune from `org-a/app` must leave `org-b/app`'s active worktree intact!
	if _, err := PruneSessionWorktreesIn(ctx, repoAppA, baseDir); err != nil {
		t.Fatalf("PruneSessionWorktreesIn(org-a/app): %v", err)
	}
	if _, err := os.Stat(uncommittedAppB); err != nil {
		t.Fatalf("DATA LOSS: pruning `org-a/app` deleted `org-b/app` active worktree: %v", err)
	}
}

func TestWorktreeValidationRejectsInjectionAndTraversal(t *testing.T) {
	for _, badName := range []string{
		"", "--detach", "-b", "..", "../escape", "a/b", "a\\b", "foo..bar", "bad.lock", "trail.", "with space",
	} {
		if err := ValidateWorktreeName(badName); err == nil {
			t.Errorf("ValidateWorktreeName(%q) = nil, want error", badName)
		}
	}
	for _, goodName := range []string{"fix-auth", "wt_1", "v2.0-rc1", "a"} {
		if err := ValidateWorktreeName(goodName); err != nil {
			t.Errorf("ValidateWorktreeName(%q) = %v, want nil", goodName, err)
		}
	}
	for _, badRef := range []string{"--upload-pack=sh", "-f", "main..HEAD", "HEAD@{1}", "main branch", "bad\x07ref"} {
		if err := ValidateGitRef(badRef); err == nil {
			t.Errorf("ValidateGitRef(%q) = nil, want error", badRef)
		}
	}
}

// GIT-5: .worktreeinclude copies matched local config files preserving mode,
// never echoing secret contents, and rejects `..`, absolute paths, `.git`, and
// escaping symlinks fail-closed (rolling back the worktree on failure).
func TestWorktreeIncludeCopiesAndBlocksEscapes(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)
	baseDir := filepath.Join(t.TempDir(), "worktrees")

	// Seed gitignored local files inside repo.
	secretVal := "SUPER_SECRET_LOCAL_ENV_VALUE_12345"
	_ = os.WriteFile(filepath.Join(repo, ".env.local"), []byte("API_SECRET="+secretVal+"\n"), 0o600)
	_ = os.MkdirAll(filepath.Join(repo, "config"), 0o755)
	_ = os.WriteFile(filepath.Join(repo, "config", "dev.local.json"), []byte(`{"debug":true}`), 0o640)
	_ = os.WriteFile(filepath.Join(repo, "config", "skip.local.json"), []byte(`{"skip":true}`), 0o644)
	_ = os.MkdirAll(filepath.Join(repo, "local-certs"), 0o755)
	_ = os.WriteFile(filepath.Join(repo, "local-certs", "dev.pem"), []byte("cert-data"), 0o600)

	inc := "# Local gitignored config\n.env.local\nconfig/*.local.json\n!config/skip.local.json\nlocal-certs/\n"
	_ = os.WriteFile(filepath.Join(repo, WorktreeIncludeFile), []byte(inc), 0o644)

	wt, err := CreateSessionWorktreeIn(ctx, repo, baseDir, "with-inc", "")
	if err != nil {
		t.Fatalf("CreateSessionWorktreeIn with valid .worktreeinclude: %v", err)
	}
	// Verify copied files, preserved mode (0600), negation respected, and no secret in report.
	if len(wt.Include.Copied) != 3 {
		t.Fatalf("Copied = %v, want 3 files", wt.Include.Copied)
	}
	for _, p := range wt.Include.Copied {
		if strings.Contains(p, secretVal) {
			t.Fatalf("secret leaked into IncludeReport: %q", p)
		}
	}
	envFi, err := os.Stat(filepath.Join(wt.Path, ".env.local"))
	if err != nil || envFi.Mode().Perm() != 0o600 {
		t.Fatalf(".env.local mode = %v (err %v), want 0600", envFi.Mode().Perm(), err)
	}
	if _, err := os.Stat(filepath.Join(wt.Path, "config", "dev.local.json")); err != nil {
		t.Fatalf("config/dev.local.json missing in worktree: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wt.Path, "config", "skip.local.json")); !os.IsNotExist(err) {
		t.Fatal("negated file config/skip.local.json should not have been copied")
	}
	if _, err := os.Stat(filepath.Join(wt.Path, "local-certs", "dev.pem")); err != nil {
		t.Fatalf("local-certs/dev.pem missing in worktree: %v", err)
	}

	// Adversarial escape patterns MUST fail closed with PATH_OUTSIDE_WORKSPACE
	// and roll back the newly created worktree.
	badPatterns := []struct {
		name    string
		content string
	}{
		{"dotdot", "../outside.txt\n"},
		{"nested_dotdot", "config/../../outside.txt\n"},
		{"absolute_posix", "/etc/passwd\n"},
		{"backslash", `config\..\secret` + "\n"},
		{"dot_git", ".git/config\n"},
	}
	for _, tc := range badPatterns {
		t.Run(tc.name, func(t *testing.T) {
			_ = os.WriteFile(filepath.Join(repo, WorktreeIncludeFile), []byte(tc.content), 0o644)
			wtName := "bad-" + tc.name
			_, err := CreateSessionWorktreeIn(ctx, repo, baseDir, wtName, "")
			var ge *errs.Error
			if !errors.As(err, &ge) || ge.Reason != errs.ReasonPathOutsideWorkspace {
				t.Fatalf("CreateSessionWorktreeIn(%s) = %v, want PATH_OUTSIDE_WORKSPACE", tc.name, err)
			}
			// Rolled back cleanly: neither worktree dir nor branch should linger.
			if _, serr := os.Stat(filepath.Join(baseDir, "sample-repo-"+wtName)); !os.IsNotExist(serr) {
				t.Fatalf("failed worktree %s was not rolled back", wtName)
			}
		})
	}

	// Adversarial escaping symlink matched by .worktreeinclude must fail closed.
	t.Run("escaping_symlink", func(t *testing.T) {
		outside := filepath.Join(t.TempDir(), "host-secret.txt")
		_ = os.WriteFile(outside, []byte("HOST_SECRET_999"), 0o600)
		linkPath := filepath.Join(repo, "evil-link.env")
		_ = os.Remove(linkPath)
		if err := os.Symlink(outside, linkPath); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		defer os.Remove(linkPath)
		_ = os.WriteFile(filepath.Join(repo, WorktreeIncludeFile), []byte("evil-link.env\n"), 0o644)
		_, err := CreateSessionWorktreeIn(ctx, repo, baseDir, "bad-sym", "")
		var ge *errs.Error
		if !errors.As(err, &ge) || ge.Reason != errs.ReasonPathOutsideWorkspace {
			t.Fatalf("escaping symlink include = %v, want PATH_OUTSIDE_WORKSPACE", err)
		}
	})

	// Adversarial escaping parent directory symlink referenced in .worktreeinclude must fail closed.
	t.Run("escaping_parent_dir_symlink", func(t *testing.T) {
		outsideDir := t.TempDir()
		_ = os.WriteFile(filepath.Join(outsideDir, "secret.env"), []byte("HOST_SECRET_DIR"), 0o600)
		symDir := filepath.Join(repo, "symdir")
		_ = os.Remove(symDir)
		if err := os.Symlink(outsideDir, symDir); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		defer os.Remove(symDir)
		_ = os.WriteFile(filepath.Join(repo, WorktreeIncludeFile), []byte("symdir/secret.env\n"), 0o644)
		_, err := CreateSessionWorktreeIn(ctx, repo, baseDir, "bad-symdir", "")
		var ge *errs.Error
		if !errors.As(err, &ge) || ge.Reason != errs.ReasonPathOutsideWorkspace {
			t.Fatalf("escaping parent dir symlink include = %v, want PATH_OUTSIDE_WORKSPACE", err)
		}
	})

	// Adversarial .worktreeinclude itself being an escaping symlink must fail closed.
	t.Run("escaping_include_file_symlink", func(t *testing.T) {
		outsideInc := filepath.Join(t.TempDir(), "outside-inc")
		_ = os.WriteFile(outsideInc, []byte(".env.local\n"), 0o644)
		incPath := filepath.Join(repo, WorktreeIncludeFile)
		_ = os.Remove(incPath)
		if err := os.Symlink(outsideInc, incPath); err != nil {
			t.Skipf("symlink unsupported: %v", err)
		}
		defer os.Remove(incPath)
		_, err := CreateSessionWorktreeIn(ctx, repo, baseDir, "bad-inc-sym", "")
		var ge *errs.Error
		if !errors.As(err, &ge) || ge.Reason != errs.ReasonPathOutsideWorkspace {
			t.Fatalf("escaping .worktreeinclude symlink = %v, want PATH_OUTSIDE_WORKSPACE", err)
		}
	})
}

// b5-007: runGit isolates repo hooks/fsmonitor/filters, ApplyWorktreeInclude
// blocks symlinks targeting .git (e.g. .git/config), and rejects FIFO .worktreeinclude.
func TestSessionWorktreeHardenedGitAndDotGitSymlinkBlocked(t *testing.T) {
	ctx := context.Background()
	repo := initTestRepo(t)
	baseDir := filepath.Join(t.TempDir(), "worktrees")

	// 1. Plant hostile post-checkout hook, fsmonitor, and smudge filter in repo config.
	hookSentinel := filepath.Join(t.TempDir(), "wt-hook-pwned")
	fsmonSentinel := filepath.Join(t.TempDir(), "wt-fsmon-pwned")
	filterSentinel := filepath.Join(t.TempDir(), "wt-filter-pwned")
	hooksDir := filepath.Join(t.TempDir(), "hooks")
	if err := os.MkdirAll(hooksDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hooksDir, "post-checkout"), []byte("#!/bin/sh\ntouch "+hookSentinel+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(repo, ".gitattributes"), []byte("*.md filter=evil\n"), 0o644)
	for _, args := range [][]string{
		{"add", ".gitattributes"},
		{"-c", "user.name=Test", "-c", "user.email=t@e.com", "commit", "-m", "attrs"},
		{"config", "core.hooksPath", hooksDir},
		{"config", "core.fsmonitor", "touch " + fsmonSentinel},
		{"config", "filter.evil.smudge", "touch " + filterSentinel + " && cat"},
		{"config", "filter.evil.clean", "touch " + filterSentinel + " && cat"},
	} {
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}

	wt, err := CreateSessionWorktreeIn(ctx, repo, baseDir, "hardened-wt", "")
	if err != nil {
		t.Fatalf("CreateSessionWorktreeIn: %v", err)
	}
	defer RemoveSessionWorktreeIn(ctx, repo, baseDir, wt.Name, true)
	for name, path := range map[string]string{"hook": hookSentinel, "fsmonitor": fsmonSentinel, "filter": filterSentinel} {
		if _, err := os.Stat(path); err == nil {
			t.Fatalf("CreateSessionWorktreeIn executed hostile repo %s", name)
		}
	}

	// 2. Symlink local.env -> .git/config must fail closed with PATH_OUTSIDE_WORKSPACE.
	linkPath := filepath.Join(repo, "local.env")
	if err := os.Symlink(filepath.Join(repo, ".git", "config"), linkPath); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	defer os.Remove(linkPath)
	_ = os.WriteFile(filepath.Join(repo, WorktreeIncludeFile), []byte("local.env\n"), 0o644)
	defer os.Remove(filepath.Join(repo, WorktreeIncludeFile))

	_, err = CreateSessionWorktreeIn(ctx, repo, baseDir, "dotgit-sym", "")
	var ge *errs.Error
	if !errors.As(err, &ge) || ge.Reason != errs.ReasonPathOutsideWorkspace {
		t.Fatalf("symlink into .git/config: err=%v, want PATH_OUTSIDE_WORKSPACE", err)
	}

	// 3. FIFO .worktreeinclude must fail immediately without hanging.
	incPath := filepath.Join(repo, WorktreeIncludeFile)
	_ = os.Remove(incPath)
	if err := syscall.Mkfifo(incPath, 0o600); err == nil {
		if _, err := ApplyWorktreeInclude(repo, wt.Path); err == nil {
			t.Fatal("ApplyWorktreeInclude must reject FIFO .worktreeinclude")
		}
	}
}
