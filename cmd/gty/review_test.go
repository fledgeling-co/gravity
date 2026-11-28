package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/model/modeltest"
)

// VER-2: runReview spawns a read-only review subagent over the working diff and
// returns its findings; an empty diff is reported as nothing to review.
func TestRunReview(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) {
		c := exec.Command("git", append([]string{"-C", dir}, args...)...)
		c.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@x", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@x")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-q")
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello\n"), 0o644)
	git("add", "-A")
	git("commit", "-q", "-m", "init")
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("hello\nworld\n"), 0o644) // a change to review

	tr := &modeltest.Scripted{Turns: []modeltest.Turn{modeltest.Text("Finding: the added line looks fine.")}}
	out := runReview(tr, dir, "test-model", "add a world line")
	if !strings.Contains(out, "the added line looks fine") {
		t.Errorf("review output should carry the subagent's findings: %q", out)
	}

	// a clean tree: nothing to review
	git("checkout", "--", "a.txt")
	if out := runReview(tr, dir, "test-model", "task"); !strings.Contains(out, "no changes to review") {
		t.Errorf("a clean tree should report nothing to review: %q", out)
	}
	_ = context.Background()
}
