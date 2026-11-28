package plugins

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runGitTest(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	if dir != "" {
		cmd.Dir = dir
	}
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Gravity Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Gravity Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
		"GIT_TERMINAL_PROMPT=0",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// buildGitMarketplace creates a real local bare git repo with two plugins
// (alpha and beta) and a CHANGELOG.md, returning its file:// URL and working
// clone dir so tests can push additional commits without touching the network.
func buildGitMarketplace(t *testing.T) (remoteURL, workDir string) {
	t.Helper()
	base := t.TempDir()
	bare := filepath.Join(base, "acme-market.git")
	work := filepath.Join(base, "work")

	runGitTest(t, "", "init", "--bare", bare)
	runGitTest(t, bare, "config", "uploadpack.allowFilter", "true")
	runGitTest(t, "", "init", work)
	runGitTest(t, work, "checkout", "-b", "main")

	write := func(rel, body string) {
		full := filepath.Join(work, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write(".gravity-plugin/marketplace.json", `{
		"name": "acme-git",
		"plugins": [
			{"name": "alpha", "source": "./plugins/alpha", "version": "1.0.0", "description": "alpha workflows"},
			{"name": "beta",  "source": "./plugins/beta",  "version": "2.0.0", "description": "beta auditing"}
		]
	}`)
	write("CHANGELOG.md", "# Marketplace Changelog\n\n## 1.0.0\n- Initial release\n")
	write("plugins/alpha/.gravity-plugin/plugin.json", `{"name":"alpha","version":"1.0.0","description":"alpha workflows"}`)
	write("plugins/alpha/skills/deploy-alpha/SKILL.md", "---\ndescription: Deploy alpha service\n---\n# deploy-alpha\n")
	write("plugins/alpha/CHANGELOG.md", "# Alpha Changelog\n- v1.0.0 initial alpha\n")
	write("plugins/beta/.gravity-plugin/plugin.json", `{"name":"beta","version":"2.0.0","description":"beta auditing"}`)
	write("plugins/beta/skills/audit-beta/SKILL.md", "---\ndescription: Audit beta service\n---\n# audit-beta\n")

	runGitTest(t, work, "add", ".")
	runGitTest(t, work, "commit", "-m", "initial marketplace release")
	runGitTest(t, work, "remote", "add", "origin", bare)
	runGitTest(t, work, "push", "-u", "origin", "main")
	runGitTest(t, bare, "symbolic-ref", "HEAD", "refs/heads/main")

	return "file://" + filepath.ToSlash(bare), work
}

// EXT-12: sparse partial clone initially materializes only .gravity-plugin,
// installing one plugin materializes only that plugin's directory and records
// its commit SHA, updating pulls new commits and updates CommitSHA, and
// removing the marketplace cleans up its cache directory.
func TestSparseGitMarketplaceLifecycle(t *testing.T) {
	remoteURL, work := buildGitMarketplace(t)
	base := t.TempDir()
	cacheDir := filepath.Join(base, "cache")
	storePath := filepath.Join(base, "plugins.json")

	s, err := LoadStore(storePath, cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	mk, err := s.AddMarketplace(ctx, remoteURL)
	if err != nil {
		t.Fatalf("AddMarketplace sparse git: %v", err)
	}
	if !mk.IsGit || !mk.Sparse {
		t.Fatalf("expected IsGit=true Sparse=true, got %+v", mk)
	}

	// Neither plugin directory should be materialized before install!
	if _, err := os.Stat(filepath.Join(mk.Path, "plugins", "alpha")); !os.IsNotExist(err) {
		t.Fatalf("sparse clone should not materialize plugins/alpha before install")
	}
	if _, err := os.Stat(filepath.Join(mk.Path, "plugins", "beta")); !os.IsNotExist(err) {
		t.Fatalf("sparse clone should not materialize plugins/beta before install")
	}

	// Catalog still lists both plugins from marketplace.json metadata.
	cat := s.Catalog()
	if len(cat) != 2 {
		t.Fatalf("expected 2 catalog entries in sparse marketplace, got %d", len(cat))
	}

	// Install alpha: ONLY alpha should materialize on disk, and CommitSHA must be recorded.
	if err := s.InstallContext(ctx, "alpha", "acme-git"); err != nil {
		t.Fatalf("InstallContext(alpha): %v", err)
	}
	if _, err := os.Stat(filepath.Join(mk.Path, "plugins", "alpha", ".gravity-plugin", "plugin.json")); err != nil {
		t.Fatalf("alpha should be materialized after install: %v", err)
	}
	if _, err := os.Stat(filepath.Join(mk.Path, "plugins", "beta")); !os.IsNotExist(err) {
		t.Fatalf("beta must remain unmaterialized after installing only alpha")
	}

	inst, ok := s.FindInstalled("alpha")
	if !ok {
		t.Fatal("alpha not found in installed plugins")
	}
	if !inst.Enabled {
		t.Fatal("installed plugin must default to Enabled=true")
	}
	initialSHA := runGitTest(t, work, "rev-parse", "HEAD")
	if inst.CommitSHA != initialSHA {
		t.Fatalf("CommitSHA = %q, want %q", inst.CommitSHA, initialSHA)
	}

	// Push a second commit upstream, run Update(), and verify CommitSHA refreshes.
	if err := os.WriteFile(filepath.Join(work, "plugins", "alpha", "CHANGELOG.md"),
		[]byte("# Alpha Changelog\n- v1.1.0 faster deploys\n- v1.0.0 initial alpha\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, work, "add", ".")
	runGitTest(t, work, "commit", "-m", "feat(alpha): faster deploys")
	runGitTest(t, work, "push", "origin", "main")
	secondSHA := runGitTest(t, work, "rev-parse", "HEAD")

	updated, err := s.Update(ctx)
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if len(updated) != 1 || updated[0] != "acme-git" {
		t.Fatalf("updated = %v, want [acme-git]", updated)
	}
	inst2, _ := s.FindInstalled("alpha")
	if inst2.CommitSHA != secondSHA {
		t.Fatalf("CommitSHA after update = %q, want %q", inst2.CommitSHA, secondSHA)
	}

	// Details should include both CHANGELOG.md and recent git commits.
	det, err := s.Details(ctx, "alpha")
	if err != nil {
		t.Fatalf("Details: %v", err)
	}
	if !strings.Contains(det.Changelog, "v1.1.0 faster deploys") {
		t.Errorf("changelog missing CHANGELOG.md content: %q", det.Changelog)
	}
	if !strings.Contains(det.Changelog, "feat(alpha): faster deploys") {
		t.Errorf("changelog missing git log entry: %q", det.Changelog)
	}

	// Removing the git marketplace deletes the cached clone inside cacheDir.
	if err := s.RemoveMarketplace("acme-git"); err != nil {
		t.Fatalf("RemoveMarketplace: %v", err)
	}
	if _, err := os.Stat(mk.Path); !os.IsNotExist(err) {
		t.Fatalf("expected git marketplace cache dir %s to be removed", mk.Path)
	}
}

// Security: reject git flag injection and unsafe sparse paths.
func TestSparseRejectsOptionInjectionAndTraversal(t *testing.T) {
	base := t.TempDir()
	s, _ := LoadStore(filepath.Join(base, "plugins.json"), filepath.Join(base, "cache"))

	if err := validateGitURL("--upload-pack=evil"); err == nil {
		t.Error("expected leading-dash git URL to be rejected")
	}
	if _, err := s.AddMarketplace(context.Background(), "-u=evil.git"); err == nil {
		t.Error("expected AddMarketplace to reject leading-dash git URL")
	}
	if _, err := validateSparseRelPath(base, "../escape"); err == nil {
		t.Error("expected .. escape in sparse path to be rejected")
	}
	if _, err := validateSparseRelPath(base, "/etc/passwd"); err == nil {
		t.Error("expected absolute sparse path to be rejected")
	}
	if _, err := validateSparseRelPath(base, "-bad-dir"); err == nil {
		t.Error("expected leading-dash sparse path to be rejected")
	}
}
