package workspace

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/fledgeling-co/gravity/internal/errs"
)

// WS-7: MultiWorkspace resolves paths across primary + repeatable --add-dir
// roots, canonicalizes symlinks, rejects escapes, and ALWAYS enforces SBX-3
// credential read-denies even when $HOME (or its parent) is an added dir.
func TestMultiWorkspaceResolveAndEscapes(t *testing.T) {
	base := t.TempDir()
	primary := filepath.Join(base, "primary")
	extraA := filepath.Join(base, "extra-a")
	extraB := filepath.Join(base, "extra-b")
	outside := filepath.Join(base, "outside")
	fakeHome := filepath.Join(base, "home")

	for _, d := range []string{
		primary, extraA, extraB, outside,
		filepath.Join(fakeHome, ".ssh"),
		filepath.Join(fakeHome, ".aws"),
		filepath.Join(fakeHome, ".config", "gcloud"),
		filepath.Join(fakeHome, "Library", "Keychains"),
		filepath.Join(fakeHome, "notes"),
	} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(primary, "p.txt"), []byte("primary\n"), 0o600)
	_ = os.WriteFile(filepath.Join(extraA, "a.txt"), []byte("extra-a\n"), 0o600)
	_ = os.WriteFile(filepath.Join(extraB, "b.txt"), []byte("extra-b\n"), 0o600)
	_ = os.WriteFile(filepath.Join(outside, "o.txt"), []byte("outside\n"), 0o600)
	_ = os.WriteFile(filepath.Join(fakeHome, ".ssh", "id_ed25519"), []byte("SSH-SECRET"), 0o600)
	_ = os.WriteFile(filepath.Join(fakeHome, ".aws", "credentials"), []byte("AWS-SECRET"), 0o600)
	_ = os.WriteFile(filepath.Join(fakeHome, ".config", "gcloud", "access_tokens.db"), []byte("GCLOUD"), 0o600)
	_ = os.WriteFile(filepath.Join(fakeHome, "Library", "Keychains", "login.keychain"), []byte("KC"), 0o600)
	_ = os.WriteFile(filepath.Join(fakeHome, "notes", "todo.txt"), []byte("benign\n"), 0o600)

	// Symlink alias to extraB tests symlink canonicalization on AddDir.
	linkB := filepath.Join(base, "link-extra-b")
	if err := os.Symlink(extraB, linkB); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	// Symlink inside extraA escaping to outside directory.
	_ = os.Symlink(outside, filepath.Join(extraA, "escape-link"))
	// Symlink inside primary pointing to fakeHome/.ssh/id_ed25519.
	_ = os.Symlink(filepath.Join(fakeHome, ".ssh", "id_ed25519"), filepath.Join(primary, "ssh-link"))

	mw, err := NewMultiWithHome(primary, fakeHome, extraA, linkB, extraA) // duplicate extraA deduplicated
	if err != nil {
		t.Fatalf("NewMultiWithHome: %v", err)
	}
	if len(mw.Roots()) != 3 {
		t.Fatalf("Roots() len = %d, want 3 (primary + 2 unique extras): %v", len(mw.Roots()), mw.Roots())
	}

	// Primary relative + extra absolute + symlinked extra resolve cleanly.
	if got, err := mw.Resolve("p.txt"); err != nil || filepath.Base(got) != "p.txt" {
		t.Fatalf("Resolve(p.txt) = (%q, %v)", got, err)
	}
	if fv, err := mw.View(filepath.Join(extraA, "a.txt")); err != nil || fv.Content != "extra-a\n" {
		t.Fatalf("View(extraA/a.txt) = (%+v, %v)", fv, err)
	}
	if got, err := mw.Resolve(filepath.Join(linkB, "b.txt")); err != nil || filepath.Base(got) != "b.txt" {
		t.Fatalf("Resolve(linkB/b.txt) = (%q, %v)", got, err)
	}

	// Unadded outside path and escaping symlink inside extraA are refused.
	_, err = mw.Resolve(filepath.Join(outside, "o.txt"))
	assertReason(t, err, errs.ReasonPathOutsideWorkspace)
	_, err = mw.Resolve(filepath.Join(extraA, "escape-link", "o.txt"))
	assertReason(t, err, errs.ReasonPathOutsideWorkspace)

	// Directly adding ~/.ssh or ~/.aws via AddDir is refused fail-closed.
	err = mw.AddDir(filepath.Join(fakeHome, ".ssh"))
	assertReason(t, err, errs.ReasonPathOutsideWorkspace)
	err = mw.AddDir(filepath.Join(fakeHome, ".aws"))
	assertReason(t, err, errs.ReasonPathOutsideWorkspace)

	// Even when $HOME itself (via a symlinked alias!) is added via AddDir,
	// benign files in $HOME resolve while ALL SBX-3 credential paths remain DENIED!
	linkHome := filepath.Join(base, "link-home")
	if err := os.Symlink(fakeHome, linkHome); err != nil {
		t.Fatal(err)
	}
	mwHome, err := NewMultiWithHome(primary, linkHome, linkHome)
	if err != nil {
		t.Fatalf("NewMultiWithHome(home): %v", err)
	}
	if _, err := mwHome.Resolve(filepath.Join(linkHome, "notes", "todo.txt")); err != nil {
		t.Fatalf("benign file under added home should resolve: %v", err)
	}
	for _, cred := range []string{
		filepath.Join(linkHome, ".ssh", "id_ed25519"),
		filepath.Join(fakeHome, ".ssh", "id_ed25519"),
		filepath.Join(linkHome, ".aws", "credentials"),
		filepath.Join(linkHome, ".config", "gcloud", "access_tokens.db"),
		filepath.Join(linkHome, "Library", "Keychains", "login.keychain"),
		filepath.Join(primary, "ssh-link"),
	} {
		if _, err := mwHome.Resolve(cred); err == nil {
			t.Fatalf("SBX-3 ESCAPE: Resolve(%q) succeeded even though it is a credential path!", cred)
		} else {
			assertReason(t, err, errs.ReasonPathOutsideWorkspace)
		}
	}

	// Package-level ResolveMulti helper works cleanly.
	if got, err := ResolveMulti(primary, []string{extraA}, filepath.Join(extraA, "a.txt")); err != nil || filepath.Base(got) != "a.txt" {
		t.Fatalf("ResolveMulti = (%q, %v)", got, err)
	}
}

// Security regression test: broken/dangling symlinks pointing into ~/.ssh or
// outside authorized roots must fail closed with PATH_OUTSIDE_WORKSPACE so a
// write can never create a file outside the workspace or inside ~/.ssh.
func TestMultiWorkspaceRejectsBrokenSymlinkEscapes(t *testing.T) {
	base := t.TempDir()
	primary := filepath.Join(base, "repo")
	outside := filepath.Join(base, "outside")
	fakeHome := filepath.Join(base, "home")
	for _, d := range []string{primary, outside, filepath.Join(fakeHome, ".ssh")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Broken file symlink -> ~/.ssh/newkey (target does NOT exist yet).
	if err := os.Symlink(filepath.Join(fakeHome, ".ssh", "newkey"), filepath.Join(primary, "badssh")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	// 2. Broken relative symlink -> ../outside/nonexistent/newfile.
	_ = os.Symlink(filepath.Join("..", "outside", "nonexistent", "newfile"), filepath.Join(primary, "escape"))
	// 3. Broken directory symlink -> ../outside/missingdir, traversed via sub/file.
	_ = os.Symlink(filepath.Join(outside, "missingdir"), filepath.Join(primary, "escapedir"))
	// 4. Symlink loop: loopA -> loopB -> loopA.
	_ = os.Symlink("loopB", filepath.Join(primary, "loopA"))
	_ = os.Symlink("loopA", filepath.Join(primary, "loopB"))
	// 5. Contained broken symlink pointing inside primary -> allowed.
	_ = os.Symlink(filepath.Join("subdir", "future.txt"), filepath.Join(primary, "goodlink"))

	mw, err := NewMultiWithHome(primary, fakeHome, fakeHome) // even with fakeHome added!
	if err != nil {
		t.Fatalf("NewMultiWithHome: %v", err)
	}

	for _, bad := range []string{"badssh", "escape", "escapedir/newfile.txt", "loopA"} {
		if got, err := mw.Resolve(bad); err == nil {
			t.Fatalf("SECURITY ESCAPE: broken symlink %q resolved to %q, want PATH_OUTSIDE_WORKSPACE", bad, got)
		} else {
			assertReason(t, err, errs.ReasonPathOutsideWorkspace)
		}
	}

	if got, err := mw.Resolve("goodlink"); err != nil || filepath.Base(got) != "future.txt" {
		t.Fatalf("contained broken symlink should resolve inside primary, got (%q, %v)", got, err)
	}
}
