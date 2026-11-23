package ctx

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// CTX-7: project instruction files are read, deeper dirs take precedence, and the
// repo root bounds the walk.
func TestDiscoverProjectInstructions(t *testing.T) {
	root := t.TempDir()
	os.Mkdir(filepath.Join(root, ".git"), 0o755) // marks the repo root
	os.WriteFile(filepath.Join(root, "GEMINI.md"), []byte("root rules"), 0o644)
	sub := filepath.Join(root, "pkg")
	os.MkdirAll(sub, 0o755)
	os.WriteFile(filepath.Join(sub, "AGENTS.md"), []byte("pkg rules"), 0o644)

	_, project := DiscoverInstructions(t.TempDir(), t.TempDir(), sub)
	if !strings.Contains(project, "root rules") || !strings.Contains(project, "pkg rules") {
		t.Fatalf("both files should be read: %q", project)
	}
	// deeper (pkg) comes after root → higher precedence
	if strings.Index(project, "root rules") > strings.Index(project, "pkg rules") {
		t.Error("root should come before pkg (project precedence is last-wins)")
	}
}

// CTX-7: a directory's first present instruction file is used (one per dir).
func TestDiscoverGlobalInstructions(t *testing.T) {
	cfg := t.TempDir()
	os.WriteFile(filepath.Join(cfg, "CLAUDE.md"), []byte("global rules"), 0o644)
	global, _ := DiscoverInstructions(t.TempDir(), cfg, t.TempDir())
	if !strings.Contains(global, "global rules") {
		t.Errorf("global instruction file not read: %q", global)
	}
}

// AssembleInstructions orders global before project (project wins).
func TestAssembleOrder(t *testing.T) {
	out := AssembleInstructions("G", "", "P")
	if strings.Index(out, "global_context") > strings.Index(out, "project_context") {
		t.Error("global should precede project")
	}
}
