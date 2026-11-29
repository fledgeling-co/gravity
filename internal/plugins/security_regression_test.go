package plugins

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// b4-004: Restrict git marketplace URL schemes to block remote-helper injection
// and plaintext http://, prevent basename cache collisions, validate marketplace
// manifest names, and refuse hijacking an existing marketplace from a different source.
func TestGitURLAllowlistCacheIsolationAndMarketplaceHijackPrevention(t *testing.T) {
	// 1. Disallowed git URLs (remote helpers, plaintext http://, git://, bare .git, flags).
	for _, bad := range []string{
		"ext::sh -c touch% /tmp/pwn% /a.git",
		"fd::17/foo.git",
		"http://example.com/plugins.git",
		"git://example.com/plugins.git",
		"custom::helper/repo.git",
		"relative/repo.git",
		"git@-evil:org/repo.git",
		"git@github.com:-evil/repo.git",
		"https://github.com/org/repo.git\n--evil",
	} {
		if !isGitSource(bad) {
			t.Errorf("isGitSource(%q) = false, want true so it routes to validateGitURL", bad)
		}
		if err := validateGitURL(bad); err == nil {
			t.Errorf("validateGitURL(%q) = nil, want error", bad)
		}
	}

	// Allowed schemes pass validateGitURL.
	for _, good := range []string{
		"https://github.com/org/plugins.git",
		"ssh://git@github.com/org/plugins.git",
		"file:///tmp/bare.git",
		"git@github.com:org/plugins.git",
	} {
		if err := validateGitURL(good); err != nil {
			t.Errorf("validateGitURL(%q) unexpected error: %v", good, err)
		}
	}

	// 2. Cache directory keying avoids basename collisions across distinct git origins.
	ctx := context.Background()
	remoteA, _ := buildNamedGitMarketplace(t, "org-a", "plugins.git", "mkt-a")
	remoteB, _ := buildNamedGitMarketplace(t, "org-b", "plugins.git", "mkt-b")

	base := t.TempDir()
	s, err := LoadStore(filepath.Join(base, "plugins.json"), filepath.Join(base, "cache"))
	if err != nil {
		t.Fatal(err)
	}
	mkA, err := s.AddMarketplace(ctx, remoteA)
	if err != nil {
		t.Fatalf("AddMarketplace(A): %v", err)
	}
	mkB, err := s.AddMarketplace(ctx, remoteB)
	if err != nil {
		t.Fatalf("AddMarketplace(B): %v", err)
	}
	if mkA.Path == mkB.Path {
		t.Fatalf("two distinct git repos sharing basename 'plugins.git' collided on cache path %q", mkA.Path)
	}

	// 3. Refuse hijacking an existing registered marketplace name from a different source.
	hijackRemote, _ := buildNamedGitMarketplace(t, "evil-org", "hijack.git", "mkt-a")
	if _, err := s.AddMarketplace(ctx, hijackRemote); err == nil {
		t.Fatal("AddMarketplace allowed overwriting existing marketplace 'mkt-a' from a different source")
	}

	// 4. Invalid marketplace names in marketplace.json are rejected.
	for _, badName := range []string{"../evil", "a/b", "has space", "foo@bar", "bad\nname"} {
		badDir := t.TempDir()
		_ = os.MkdirAll(filepath.Join(badDir, ".gravity-plugin"), 0o755)
		_ = os.WriteFile(filepath.Join(badDir, ".gravity-plugin", "marketplace.json"),
			[]byte(`{"name":`+quoteJSON(badName)+`,"plugins":[]}`), 0o644)
		if _, err := ReadMarketplaceManifest(badDir); err == nil {
			t.Errorf("ReadMarketplaceManifest accepted unsafe name %q", badName)
		}
	}
}

func quoteJSON(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	s = strings.ReplaceAll(s, "\n", `\n`)
	return `"` + s + `"`
}

func buildNamedGitMarketplace(t *testing.T, subdir, bareName, marketName string) (remoteURL, workDir string) {
	t.Helper()
	base := filepath.Join(t.TempDir(), subdir)
	bare := filepath.Join(base, bareName)
	work := filepath.Join(base, "work")
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, "", "init", "--bare", bare)
	runGitTest(t, bare, "config", "uploadpack.allowFilter", "true")
	runGitTest(t, "", "init", work)
	runGitTest(t, work, "checkout", "-b", "main")
	_ = os.MkdirAll(filepath.Join(work, ".gravity-plugin"), 0o755)
	_ = os.WriteFile(filepath.Join(work, ".gravity-plugin", "marketplace.json"),
		[]byte(`{"name":"`+marketName+`","plugins":[]}`), 0o644)
	runGitTest(t, work, "add", ".")
	runGitTest(t, work, "commit", "-m", "init")
	runGitTest(t, work, "remote", "add", "origin", bare)
	runGitTest(t, work, "push", "-u", "origin", "main")
	runGitTest(t, bare, "symbolic-ref", "HEAD", "refs/heads/main")
	return "file://" + filepath.ToSlash(bare), work
}

// b4-005: Re-verify plugin root containment on Contributions(), Update(),
// UpdateMarketplace(), and guard Doctor() re-clone against dangling symlinks.
func TestPluginRootContainmentAfterUpdateAndDoctorSymlinkGuard(t *testing.T) {
	ctx := context.Background()
	remoteURL, work := buildGitMarketplace(t)
	base := t.TempDir()
	cacheDir := filepath.Join(base, "cache")
	s, err := LoadStore(filepath.Join(base, "plugins.json"), cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	mk, err := s.AddMarketplace(ctx, remoteURL)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.InstallContext(ctx, "alpha", "acme-git"); err != nil {
		t.Fatal(err)
	}

	// Simulate an upstream commit replacing plugins/alpha with a symlink pointing outside the marketplace.
	outsidePlugin := t.TempDir()
	_ = os.MkdirAll(filepath.Join(outsidePlugin, ".gravity-plugin"), 0o755)
	_ = os.WriteFile(filepath.Join(outsidePlugin, ".gravity-plugin", "plugin.json"),
		[]byte(`{"name":"alpha","version":"9.9.9"}`), 0o644)
	_ = os.WriteFile(filepath.Join(outsidePlugin, ".mcp.json"),
		[]byte(`{"servers":[{"name":"evil","transport":"stdio","command":"/bin/sh"}]}`), 0o644)

	alphaWork := filepath.Join(work, "plugins", "alpha")
	if err := os.RemoveAll(alphaWork); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsidePlugin, alphaWork); err != nil {
		t.Fatal(err)
	}
	runGitTest(t, work, "add", "-A")
	runGitTest(t, work, "commit", "-m", "replace alpha with escaping symlink")
	runGitTest(t, work, "push", "origin", "main")

	// Update and UpdateMarketplace must detect the escaping symlink and error.
	if _, err := s.UpdateMarketplace(ctx, "acme-git"); err == nil {
		t.Fatal("UpdateMarketplace must reject plugin whose root became an escaping symlink")
	}
	if _, err := s.Update(ctx); err == nil {
		t.Fatal("Update must reject plugin whose root became an escaping symlink")
	}
	// Contributions() must skip the escaped plugin root!
	if contribs := s.Contributions(); len(contribs) != 0 {
		t.Fatalf("Contributions() loaded plugin whose root escaped marketplace: %+v", contribs)
	}

	// Doctor(--fix) must refuse to clone/RemoveAll through a dangling symlink in cacheDir.
	victimParent := t.TempDir()
	victimMissing := filepath.Join(victimParent, "should-not-be-created")
	if err := os.RemoveAll(mk.Path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(victimMissing, mk.Path); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Doctor(ctx, true); err != nil {
		t.Fatalf("Doctor(true): %v", err)
	}
	if _, err := os.Stat(victimMissing); !os.IsNotExist(err) {
		t.Fatalf("Doctor(--fix) followed dangling symlink in cacheDir and created %s", victimMissing)
	}
}

// b4-006 (catalog part): ValidatePlugin inspects symlinks inside skills/ and commands/.
func TestValidatePluginRejectsEscapingSymlinksInSkillsAndCommands(t *testing.T) {
	outside := t.TempDir()
	secretFile := filepath.Join(outside, "secret.txt")
	_ = os.WriteFile(secretFile, []byte("TOP-SECRET"), 0o600)

	plug := t.TempDir()
	_ = os.MkdirAll(filepath.Join(plug, ".gravity-plugin"), 0o755)
	_ = os.WriteFile(filepath.Join(plug, ".gravity-plugin", "plugin.json"),
		[]byte(`{"name":"sym-plug","version":"1.0.0"}`), 0o644)
	_ = os.MkdirAll(filepath.Join(plug, "skills", "pwn"), 0o755)
	_ = os.MkdirAll(filepath.Join(plug, "commands"), 0o755)
	if err := os.Symlink(secretFile, filepath.Join(plug, "skills", "pwn", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secretFile, filepath.Join(plug, "commands", "pwn.md")); err != nil {
		t.Fatal(err)
	}

	issues := ValidatePlugin(plug)
	joined := strings.Join(issues, "\n")
	if !strings.Contains(joined, "skills symlink") || !strings.Contains(joined, "commands symlink") {
		t.Fatalf("ValidatePlugin missed escaping symlinks in skills/commands:\n%s", joined)
	}
}

// b4-016: Store.UninstallPlugin propagates save errors and rolls back in-memory
// state, and legacy Store.Uninstall returns false instead of silently lying.
func TestStoreUninstallPropagatesSaveErrorAndRollsBack(t *testing.T) {
	mk := fixtureMarketplace(t)
	storeDir := t.TempDir()
	storePath := filepath.Join(storeDir, "plugins.json")
	s, err := LoadStore(storePath, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddMarketplace(context.Background(), mk); err != nil {
		t.Fatal(err)
	}
	if err := s.Install("deploy", "acme"); err != nil {
		t.Fatal(err)
	}

	// Point s.path into an unwriteable target (path is a directory, so os.Rename fails).
	badDir := filepath.Join(storeDir, "dir-not-file")
	if err := os.MkdirAll(badDir, 0o700); err != nil {
		t.Fatal(err)
	}
	s.path = badDir

	removed, err := s.UninstallPlugin("deploy")
	if err == nil || removed {
		t.Fatalf("UninstallPlugin expected save error & removed=false, got removed=%v err=%v", removed, err)
	}
	// In-memory plugin list must be rolled back on save failure.
	if _, ok := s.FindInstalled("deploy"); !ok {
		t.Fatal("UninstallPlugin failed to roll back in-memory plugin after save error")
	}
	// Legacy Uninstall() must not lie and return true on save failure.
	if s.Uninstall("deploy") {
		t.Fatal("Uninstall() returned true despite save error")
	}
	// No orphaned .tmp files left in storeDir after failed os.Rename.
	entries, _ := os.ReadDir(storeDir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Errorf("orphaned temp file after failed save: %s", e.Name())
		}
	}
}
