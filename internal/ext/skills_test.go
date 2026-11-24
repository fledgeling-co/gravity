package ext

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// EXT-7: skill discovery from directories with a SKILL.md.
func TestDiscoverSkills(t *testing.T) {
	root := t.TempDir()
	mk := func(dir, skill string) {
		p := filepath.Join(root, dir, skill)
		os.MkdirAll(p, 0o755)
		os.WriteFile(filepath.Join(p, "SKILL.md"), []byte("# "+skill), 0o644)
	}
	mk("a", "deploy")
	mk("a", "review")
	mk("b", "deploy") // same name, later dir — not overridden
	// a dir without SKILL.md is ignored
	os.MkdirAll(filepath.Join(root, "a", "empty"), 0o755)

	skills := DiscoverSkills([]string{filepath.Join(root, "a"), filepath.Join(root, "b")})
	if len(skills) != 2 {
		t.Fatalf("skills = %v", skills)
	}
	if skills[0].Name != "deploy" || skills[1].Name != "review" {
		t.Errorf("skills = %+v", skills)
	}
}

func TestSkillDirs(t *testing.T) {
	dirs := SkillDirs("/repo", "/home/u")
	// user dir first, so a user skill takes priority over a repo skill
	if dirs[0] != "/home/u/.config/gravity/skills" {
		t.Errorf("user skill dir should be first: %v", dirs)
	}
	if dirs[1] != "/repo/.agents/skills" {
		t.Errorf("repo skill dir second: %v", dirs)
	}
}

// EXT-8: slash command front-matter parsing.
func TestParseCommand(t *testing.T) {
	content := "---\ndescription: Run the deploy\nmodel: argon\n---\nDeploy the app to staging."
	c := ParseCommand("deploy", content)
	if c.Name != "deploy" || c.Description != "Run the deploy" {
		t.Errorf("parsed = %+v", c)
	}
	if c.Body != "Deploy the app to staging." {
		t.Errorf("body = %q", c.Body)
	}
	// no front matter → all body
	c = ParseCommand("plain", "just a body")
	if c.Description != "" || c.Body != "just a body" {
		t.Errorf("plain = %+v", c)
	}
}

// EXT-9: the hook runner runs an executable, and a non-zero exit blocks.
func TestRunHook(t *testing.T) {
	dir := t.TempDir()
	deny := filepath.Join(dir, "deny.sh")
	os.WriteFile(deny, []byte("#!/bin/sh\ncat >/dev/null\necho reason\nexit 1\n"), 0o755)
	d := RunHook(context.Background(), deny, HookInput{Event: PreTool, Tool: "edit"}, false)
	if !d.Blocked || d.Output == "" {
		t.Errorf("non-zero hook should block with its output: %+v", d)
	}
	allow := filepath.Join(dir, "allow.sh")
	os.WriteFile(allow, []byte("#!/bin/sh\nexit 0\n"), 0o755)
	if RunHook(context.Background(), allow, HookInput{Event: PreTool}, false).Blocked {
		t.Error("exit 0 should allow")
	}
	// a missing hook is non-blocking, never a deadlock
	if RunHook(context.Background(), "/nonexistent/hook", HookInput{}, false).Blocked {
		t.Error("a missing hook must be non-blocking")
	}
}

// EXT-9: a REQUIRED hook fails closed — a missing or timed-out hook blocks.
func TestRunHookFailClosed(t *testing.T) {
	if !RunHook(context.Background(), "/nonexistent/hook", HookInput{Event: PreTool}, true).Blocked {
		t.Error("a required (fail-closed) hook that cannot start must block")
	}
}

// Markdown commands are discovered from the command dirs, user before repo, with
// front-matter descriptions parsed (EXT-8).
func TestDiscoverCommands(t *testing.T) {
	home := t.TempDir()
	repo := t.TempDir()
	udir := filepath.Join(home, ".config", "gravity", "commands")
	rdir := filepath.Join(repo, ".gravity", "commands")
	if err := os.MkdirAll(udir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(rdir, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(udir, "review.md"), []byte("---\ndescription: review the diff\n---\nReview the current diff for bugs."), 0o644)
	os.WriteFile(filepath.Join(rdir, "review.md"), []byte("REPO VERSION should not win"), 0o644)
	os.WriteFile(filepath.Join(rdir, "ship.md"), []byte("Ship it."), 0o644)

	cmds := DiscoverCommands(CommandDirs(repo, home))
	byName := map[string]Command{}
	for _, c := range cmds {
		byName[c.Name] = c
	}
	if len(cmds) != 2 {
		t.Fatalf("got %d commands, want 2 (review, ship)", len(cmds))
	}
	if r := byName["/review"]; r.Description != "review the diff" || !strings.Contains(r.Body, "Review the current diff") {
		t.Fatalf("/review = %+v; user dir should win over repo", r)
	}
	if _, ok := byName["/ship"]; !ok {
		t.Fatalf("the repo-only command was not discovered: %v", cmds)
	}
}
