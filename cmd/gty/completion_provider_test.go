package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fledgeling-co/gravity/internal/ext"
	"github.com/fledgeling-co/gravity/internal/plugins"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/tui"
	"github.com/fledgeling-co/gravity/internal/workspace"
)

func TestCompletionProvider_SlashToken0VsMidPrompt(t *testing.T) {
	skills := ext.NewSkillIndex([]ext.SkillEntry{
		{Name: "review-craft", Description: "Code review discipline", Path: "/skills/review-craft/SKILL.md", Source: "user"},
		{Name: "design-craft", Description: "Visual polish", Path: "/skills/design-craft/SKILL.md", Source: "user"},
		{Name: "ux-craft", Namespace: "fledgeling", Description: "Interaction flows", Path: "/plugins/fledgeling/ux-craft/SKILL.md", Source: "fledgeling"},
	})
	mdCmds := []ext.Command{
		{Name: "/release", Description: "Cut a release tag", Body: "Release steps"},
	}

	prov := newCompletionProviderFromConfig(CompletionProviderConfig{
		MarkdownCommands: mdCmds,
		SkillIndex:       skills,
	})

	// Token 0 (atStart=true): built-in /rename, /resume, /rewind rank ahead of skill /review-craft.
	at0 := prov.CompleteSlash("re", true)
	if len(at0) == 0 {
		t.Fatal("CompleteSlash('re', true) returned no items")
	}
	if at0[0].Kind != tui.CompletionCommand {
		t.Fatalf("atStart=true first match = %+v, want built-in or markdown command prioritized at token 0", at0[0])
	}

	// Mid-prompt (atStart=false): skill /review-craft ranks ahead of built-in commands!
	mid := prov.CompleteSlash("re", false)
	if len(mid) == 0 || mid[0].Kind != tui.CompletionSkill || mid[0].Label != "/review-craft" {
		t.Fatalf("atStart=false first match = %+v, want skill /review-craft prioritized mid-prompt", mid)
	}

	// Namespaced plugin skill query works cleanly.
	ns := prov.CompleteSlash("fledgeling:ux", false)
	if len(ns) != 1 || ns[0].Label != "/fledgeling:ux-craft" || ns[0].Kind != tui.CompletionSkill {
		t.Fatalf("CompleteSlash('fledgeling:ux', false) = %+v, want /fledgeling:ux-craft", ns)
	}

	// Multi-skill resolution extracts all referenced skills in prompt order.
	invoked, err := prov.ResolveInvokedSkills("use /design-craft and /fledgeling:ux-craft on @internal/tui/app.go")
	if err != nil {
		t.Fatalf("ResolveInvokedSkills err: %v", err)
	}
	if len(invoked) != 2 || invoked[0].Name != "design-craft" || invoked[1].Name != "ux-craft" || invoked[1].Namespace != "fledgeling" {
		t.Fatalf("ResolveInvokedSkills = %+v, want [design-craft, fledgeling:ux-craft]", invoked)
	}
}

func TestCompletionProvider_FileIgnoreAndDoubleAtOverride(t *testing.T) {
	root := t.TempDir()
	mustWrite := func(rel, content string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite(".gitignore", "dist/\n*.log\n")
	mustWrite(".gravityignore", "scratch/\n")
	mustWrite(".git/HEAD", "ref: refs/heads/main\n")
	mustWrite("internal/tui/app.go", "package tui\n")
	mustWrite("dist/bundle.js", "console.log(1)\n")
	mustWrite("debug.log", "line\n")
	mustWrite("scratch/notes.txt", "private\n")

	ws, err := workspace.New(root)
	if err != nil {
		t.Fatal(err)
	}
	fileIdx := NewWorkspaceFileIndex(root)
	if err := fileIdx.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh err: %v", err)
	}
	prov := newCompletionProviderFromConfig(CompletionProviderConfig{
		Workspace: ws,
		FileIndex: fileIdx,
	})

	// Default `@` respects .gitignore and .gravityignore.
	visible := prov.CompleteFile("", false)
	for _, it := range visible {
		if strings.Contains(it.Label, "dist/") || strings.Contains(it.Label, "debug.log") ||
			strings.Contains(it.Label, "scratch/") || it.Label == "@.git" || strings.HasPrefix(it.Label, "@.git/") {
			t.Fatalf("ignored or .git path leaked into default @file completion: %+v", it)
		}
	}
	appHits := prov.CompleteFile("app.go", false)
	if len(appHits) == 0 || appHits[0].Label != "@internal/tui/app.go" {
		t.Fatalf("expected @internal/tui/app.go, got %+v", appHits)
	}

	// `@@` (includeIgnored=true) surfaces ignored files & dirs while still skipping .git internals.
	bundleHits := prov.CompleteFile("bundle", true)
	if len(bundleHits) == 0 || bundleHits[0].Label != "@dist/bundle.js" || bundleHits[0].Source != "ignored" {
		t.Fatalf("expected ignored @dist/bundle.js with includeIgnored=true, got %+v", bundleHits)
	}
	scratchHits := prov.CompleteFile("notes.txt", true)
	if len(scratchHits) == 0 || scratchHits[0].Label != "@scratch/notes.txt" {
		t.Fatalf("expected .gravityignore file with includeIgnored=true, got %+v", scratchHits)
	}
	for _, it := range prov.CompleteFile("", true) {
		if it.Label == "@.git" || strings.HasPrefix(it.Label, "@.git/") {
			t.Fatalf(".git internals must stay excluded even with includeIgnored=true: %+v", it)
		}
	}

	// Concurrent RefreshAsync + CompleteFile must be race-free under -race.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 10; i++ {
			<-fileIdx.RefreshAsync(context.Background())
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			_ = prov.CompleteFile("app", i%2 == 0)
		}
	}()
	wg.Wait()
}

func buildPERF10Provider() *completionProvider {
	// 10,000 synthetic workspace files + directories (including ~10% ignored).
	files := make([]WorkspaceFileEntry, 0, 10000)
	dirs := []string{
		"cmd/gty", "internal/tui", "internal/runtime", "internal/ext",
		"internal/mcp", "internal/plugins", "internal/session", "internal/workspace",
		"internal/sandbox", "internal/policy", "internal/edit", "internal/ctx",
		"pkg/ui/components", "pkg/api/v2/handlers", "docs/design/specs", "dist/assets",
	}
	for i := 0; i < 10000; i++ {
		dir := dirs[i%len(dirs)]
		ignored := dir == "dist/assets"
		files = append(files, WorkspaceFileEntry{
			Rel:     fmt.Sprintf("%s/module_%02d/file_%05d.go", dir, (i/len(dirs))%40, i),
			IsDir:   false,
			Ignored: ignored,
		})
	}
	fileIdx := NewWorkspaceFileIndexFromEntries("/synthetic", files)

	// 200 synthetic SKILL.md skills (standalone + plugin-namespaced).
	skills := make([]ext.SkillEntry, 0, 200)
	for i := 0; i < 200; i++ {
		ns := ""
		src := "user"
		if i%2 == 0 {
			ns = fmt.Sprintf("plugin-%02d", (i/2)%20)
			src = ns
		}
		skills = append(skills, ext.SkillEntry{
			Name:        fmt.Sprintf("craft-skill-%03d", i),
			Namespace:   ns,
			Description: fmt.Sprintf("Specialized workflow instructions for domain %d", i),
			Path:        fmt.Sprintf("/skills/craft-skill-%03d/SKILL.md", i),
			Source:      src,
		})
	}

	return newCompletionProviderFromConfig(CompletionProviderConfig{
		SkillIndex: ext.NewSkillIndex(skills),
		FileIndex:  fileIdx,
	})
}

// TestCompletionProvider_PERF10_10kFiles200Skills proves PERF-10:
// `/` and `@` autocomplete matching completes in <= 20ms p95 over 10,000
// workspace files + 200 skills.
func TestCompletionProvider_PERF10_10kFiles200Skills(t *testing.T) {
	prov := buildPERF10Provider()

	slashQueries := []struct {
		prefix  string
		atStart bool
	}{
		{"ren", true},
		{"craft-skill-19", false},
		{"plugin-07:cs1", false},
		{"cs042", false},
		{"m", true},
	}
	fileQueries := []struct {
		prefix         string
		includeIgnored bool
	}{
		{"file_09998.go", false},
		{"internal/tui/module_05", false},
		{"itf042", false},
		{"handler", false},
		{"file_09999.go", true},
		{"dist/assets/module_01/file", true},
	}

	const iterations = 100
	slashDurs := make([]time.Duration, 0, iterations)
	fileDurs := make([]time.Duration, 0, iterations)
	combinedDurs := make([]time.Duration, 0, iterations)

	for i := 0; i < iterations; i++ {
		sq := slashQueries[i%len(slashQueries)]
		fq := fileQueries[i%len(fileQueries)]

		t0 := time.Now()
		sres := prov.CompleteSlash(sq.prefix, sq.atStart)
		sd := time.Since(t0)

		t1 := time.Now()
		fres := prov.CompleteFile(fq.prefix, fq.includeIgnored)
		fd := time.Since(t1)

		if len(sres) == 0 {
			t.Fatalf("slash query %+v returned 0 results", sq)
		}
		if len(fres) == 0 {
			t.Fatalf("file query %+v returned 0 results", fq)
		}

		slashDurs = append(slashDurs, sd)
		fileDurs = append(fileDurs, fd)
		combinedDurs = append(combinedDurs, sd+fd)
	}

	sort.Slice(slashDurs, func(i, j int) bool { return slashDurs[i] < slashDurs[j] })
	sort.Slice(fileDurs, func(i, j int) bool { return fileDurs[i] < fileDurs[j] })
	sort.Slice(combinedDurs, func(i, j int) bool { return combinedDurs[i] < combinedDurs[j] })

	slashP95 := slashDurs[94]
	fileP95 := fileDurs[94]
	combP95 := combinedDurs[94]

	t.Logf("PERF-10 (10,000 files + 200 skills): slash p50=%s p95=%s | file p50=%s p95=%s | combined p95=%s max=%s",
		slashDurs[49], slashP95, fileDurs[49], fileP95, combP95, combinedDurs[len(combinedDurs)-1])

	const budget = 20 * time.Millisecond
	if slashP95 > budget {
		t.Fatalf("PERF-10 slash p95 = %s exceeds %s budget", slashP95, budget)
	}
	if fileP95 > budget {
		t.Fatalf("PERF-10 file p95 = %s exceeds %s budget", fileP95, budget)
	}
	if combP95 > budget {
		t.Fatalf("PERF-10 combined slash+file p95 = %s exceeds %s budget", combP95, budget)
	}
}

func BenchmarkCompletionProvider_PERF10(b *testing.B) {
	prov := buildPERF10Provider()
	b.Run("Slash200", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			_ = prov.CompleteSlash("plugin-07:cs1", false)
		}
	})
	b.Run("File10k", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			_ = prov.CompleteFile("internal/tui/module_05/file_0", false)
		}
	})
}

func TestNewCompletionProvider_EndToEndDiscoveryAndAttach(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	repo := t.TempDir()

	// Create user skill, repo skill, plugin skill, markdown command, and workspace file.
	mkFile := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mkFile(filepath.Join(home, ".config", "gravity", "skills", "design-craft", "SKILL.md"),
		"---\ndescription: User design guidance\n---\nBody\n")
	mkFile(filepath.Join(repo, ".agents", "skills", "repo-lint", "SKILL.md"),
		"---\ndescription: Repo lint rules\n---\nBody\n")

	pluginRoot := filepath.Join(t.TempDir(), "my-plugin")
	mkFile(filepath.Join(pluginRoot, ".gravity-plugin", "plugin.json"),
		`{"name":"fledgeling","version":"1.0.0","description":"test"}`)
	mkFile(filepath.Join(pluginRoot, "skills", "ux-craft", "SKILL.md"),
		"---\ndescription: Plugin UX craft\n---\nBody\n")

	mkFile(filepath.Join(repo, "main.go"), "package main\n// token: ghp_123456789012345678901234567890\n")

	store := &plugins.Store{
		Plugins: []plugins.Installed{
			{Plugin: "fledgeling", Marketplace: "local", Root: pluginRoot, Enabled: true},
		},
	}
	env := &runtime.Environment{
		Commands: []ext.Command{
			{Name: "/ship", Description: "Ship release", Body: "Ship it"},
		},
	}

	prov := newCompletionProvider(context.Background(), repo, env, store)
	// Ensure async index finishes for deterministic check.
	if err := prov.files.Refresh(context.Background()); err != nil {
		t.Fatalf("Refresh err: %v", err)
	}
	vis, tot := prov.files.Count()
	if vis == 0 || tot == 0 {
		t.Fatalf("expected non-empty file index, got vis=%d tot=%d", vis, tot)
	}

	// Verify plugin-namespaced + user + markdown commands all resolve.
	if hits := prov.CompleteSlash("fledgeling:ux", false); len(hits) != 1 || hits[0].Label != "/fledgeling:ux-craft" {
		t.Fatalf("plugin skill completion = %+v", hits)
	}
	if hits := prov.CompleteSlash("ship", true); len(hits) == 0 || hits[0].Label != "/ship" {
		t.Fatalf("markdown command completion = %+v", hits)
	}

	// Verify AttachMentionedFiles resolves and redacts workspace file mentions.
	att, res, err := prov.AttachMentionedFiles("inspect @main.go", redact.New(), home)
	if err != nil {
		t.Fatalf("AttachMentionedFiles err: %v", err)
	}
	if len(res) != 1 || !res[0].Redacted {
		t.Fatalf("expected redacted attachment result, got %+v", res)
	}
	if strings.Contains(att, "ghp_123456789012345678901234567890") || !strings.Contains(att, "[redacted]") {
		t.Fatalf("AttachMentionedFiles did not redact token:\n%s", att)
	}
}
