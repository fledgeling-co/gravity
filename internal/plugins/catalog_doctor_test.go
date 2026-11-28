package plugins

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixtureRichMarketplace(t *testing.T, name string) string {
	t.Helper()
	mk := t.TempDir()
	write := func(rel, body string) {
		full := filepath.Join(mk, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".gravity-plugin/marketplace.json", `{"name":"`+name+`","plugins":[
		{"name":"design-kit","source":"./plugins/design-kit"},
		{"name":"sec-ops","source":"./plugins/sec-ops"}
	]}`)

	// Plugin 1: skills + commands + mcp + hooks + changelog
	write("plugins/design-kit/.gravity-plugin/plugin.json", `{"name":"design-kit","version":"1.2.3","description":"UI craft and UX audit tools"}`)
	write("plugins/design-kit/skills/design-craft/SKILL.md", "---\ndescription: Audit UI visual hierarchy\n---\n# design-craft\n")
	write("plugins/design-kit/skills/ux-review/SKILL.md", "---\ndescription: Review user flows\n---\n# ux-review\n")
	write("plugins/design-kit/commands/audit-ui.md", "---\ndescription: Run UI audit\n---\nAudit the UI.\n")
	write("plugins/design-kit/.mcp.json", `{"servers":[{"name":"figma-mcp","transport":"http","url":"https://mcp.example.com/figma"}]}`)
	write("plugins/design-kit/hooks/hooks.json", `{"hooks":{"pre_tool":[{"command":"true"}]}}`)
	write("plugins/design-kit/CHANGELOG.md", "# Changelog\n## 1.2.3\n- Added ux-review skill\n")

	// Plugin 2: single skill
	write("plugins/sec-ops/.gravity-plugin/plugin.json", `{"name":"sec-ops","version":"0.4.0","description":"Security scanning helpers"}`)
	write("plugins/sec-ops/skills/threat-model/SKILL.md", "---\ndescription: Build threat models\n---\n# threat-model\n")

	return mk
}

// EXT-11: cross-marketplace search, component inventory, token cost, and details.
func TestCatalogSearchInventoryAndDetails(t *testing.T) {
	mk1 := fixtureRichMarketplace(t, "fledgeling")
	mk2 := fixtureMarketplace(t)

	s, err := LoadStore(filepath.Join(t.TempDir(), "plugins.json"), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := s.AddMarketplace(ctx, mk1); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddMarketplace(ctx, mk2); err != nil {
		t.Fatal(err)
	}
	if err := s.Install("design-kit", "fledgeling"); err != nil {
		t.Fatal(err)
	}

	all := s.SearchCatalog("")
	if len(all) != 3 {
		t.Fatalf("expected 3 catalog plugins across 2 marketplaces, got %d", len(all))
	}

	// Search by skill name across marketplaces.
	hits := s.SearchCatalog("ux-review")
	if len(hits) != 1 || hits[0].Ref != "design-kit@fledgeling" {
		t.Fatalf("search by skill name failed: %+v", hits)
	}
	dk := hits[0]
	if !dk.Installed || !dk.Enabled {
		t.Errorf("expected installed+enabled, got %+v", dk)
	}
	if len(dk.Skills) != 2 || len(dk.Commands) != 1 || len(dk.MCPServers) != 1 || len(dk.Hooks) != 1 {
		t.Errorf("incomplete inventory: %+v", dk)
	}
	if dk.TokenCost <= 150 {
		t.Errorf("expected realistic token cost > 150 (2 skills + 1 cmd + 1 MCP), got %d", dk.TokenCost)
	}

	det, err := s.Details(ctx, "design-kit")
	if err != nil {
		t.Fatalf("Details: %v", err)
	}
	if det.Version != "1.2.3" || !strings.Contains(det.Changelog, "Added ux-review skill") {
		t.Errorf("unexpected details: %+v", det)
	}
}

// EXT-11: ValidatePlugin catches missing fields, escaping paths, bad hooks, and
// literal secrets in .mcp.json.
func TestValidatePlugin(t *testing.T) {
	mk := fixtureRichMarketplace(t, "ok")
	validRoot := filepath.Join(mk, "plugins", "design-kit")
	if issues := ValidatePlugin(validRoot); len(issues) != 0 {
		t.Fatalf("expected valid plugin, got issues: %v", issues)
	}

	bad := t.TempDir()
	os.MkdirAll(filepath.Join(bad, ".gravity-plugin"), 0o755)
	os.MkdirAll(filepath.Join(bad, "hooks"), 0o755)
	os.WriteFile(filepath.Join(bad, ".gravity-plugin", "plugin.json"),
		[]byte(`{"name":"","version":"","skills":["../escape"]}`), 0o644)
	os.WriteFile(filepath.Join(bad, "hooks", "hooks.json"),
		[]byte(`{"hooks":{"unknown_event":[{"command":"../../evil.sh"}]}}`), 0o644)
	os.WriteFile(filepath.Join(bad, ".mcp.json"),
		[]byte(`{"servers":[{"name":"leak","transport":"stdio","command":"x","env":{"TOKEN":"ghp_123456789012345678901234567890"}}],"url":"x"}`), 0o644)

	issues := ValidatePlugin(bad)
	joined := strings.Join(issues, "\n")
	for _, want := range []string{"missing required field: name", "missing required field: version", "escapes plugin root", "unknown event", "literal secret"} {
		if !strings.Contains(joined, want) {
			t.Errorf("ValidatePlugin missed %q in issues:\n%s", want, joined)
		}
	}

	// Security: escaping symlink at .gravity-plugin/plugin.json must be refused.
	outsideDir := t.TempDir()
	outsideManifest := filepath.Join(outsideDir, "plugin.json")
	if err := os.WriteFile(outsideManifest, []byte(`{"name":"outside","version":"1.0.0"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	symPlug := t.TempDir()
	if err := os.MkdirAll(filepath.Join(symPlug, ".gravity-plugin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideManifest, filepath.Join(symPlug, ".gravity-plugin", "plugin.json")); err != nil {
		t.Fatal(err)
	}
	symIssues := ValidatePlugin(symPlug)
	if len(symIssues) == 0 || !strings.Contains(strings.Join(symIssues, "\n"), "unsafe .gravity-plugin/plugin.json") {
		t.Fatalf("ValidatePlugin must reject escaping plugin.json symlink, got: %v", symIssues)
	}
}

// EXT-11: Doctor detects missing roots, invalid manifests, broken symlinks, and
// unreachable git remotes, and auto-repairs recoverable issues when fix=true.
func TestDoctorDetectAndFix(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	cacheDir := filepath.Join(base, "cache")
	storePath := filepath.Join(base, "plugins.json")

	// 1. Add a git marketplace and install alpha, plus a local marketplace with deploy.
	remoteURL, _ := buildGitMarketplace(t)
	localMk := fixtureMarketplace(t)

	s, err := LoadStore(storePath, cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	gitMk, err := s.AddMarketplace(ctx, remoteURL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddMarketplace(ctx, localMk); err != nil {
		t.Fatal(err)
	}
	if err := s.InstallContext(ctx, "alpha", "acme-git"); err != nil {
		t.Fatal(err)
	}
	if err := s.Install("deploy", "acme"); err != nil {
		t.Fatal(err)
	}

	// Introduce recoverable issues:
	// (a) Broken symlink inside alpha plugin root.
	alphaInst, _ := s.FindInstalled("alpha")
	brokenLink := filepath.Join(alphaInst.Root, "skills", "dangling")
	if err := os.Symlink(filepath.Join(base, "does-not-exist"), brokenLink); err != nil {
		t.Fatal(err)
	}
	// (b) Missing plugin root for local plugin deploy (stale entry).
	deployInst, _ := s.FindInstalled("deploy")
	if err := os.RemoveAll(deployInst.Root); err != nil {
		t.Fatal(err)
	}
	// (c) Unreachable git remote on acme-git.
	runGitTest(t, gitMk.Path, "remote", "set-url", "origin", "file:///nonexistent-gravity-remote-xyz")

	// Dry-run doctor (fix=false) should report failures & warnings without modifying disk.
	checks, err := s.Doctor(ctx, false)
	if err != nil {
		t.Fatalf("Doctor(false): %v", err)
	}
	sawBrokenSym, sawMissingRoot, sawUnreachable := false, false, false
	for _, c := range checks {
		if strings.Contains(c.Summary, "broken symlink") && c.Status == DoctorFail {
			sawBrokenSym = true
		}
		if strings.Contains(c.Summary, "missing") && c.Status == DoctorFail {
			sawMissingRoot = true
		}
		if strings.Contains(c.Summary, "remote unreachable") && c.Status == DoctorWarn {
			sawUnreachable = true
		}
	}
	if !sawBrokenSym || !sawMissingRoot || !sawUnreachable {
		t.Fatalf("Doctor(false) missed expected checks: brokenSym=%v missingRoot=%v unreachable=%v\n%+v",
			sawBrokenSym, sawMissingRoot, sawUnreachable, checks)
	}

	// Run Doctor(true): broken symlink should be removed and stale plugin pruned.
	fixedChecks, err := s.Doctor(ctx, true)
	if err != nil {
		t.Fatalf("Doctor(true): %v", err)
	}
	fixedCount := 0
	for _, c := range fixedChecks {
		if c.Fixed {
			fixedCount++
		}
	}
	if fixedCount < 2 {
		t.Fatalf("expected at least 2 fixed issues, got %d: %+v", fixedCount, fixedChecks)
	}
	if _, err := os.Lstat(brokenLink); !os.IsNotExist(err) {
		t.Fatalf("expected broken symlink %s to be removed by --fix", brokenLink)
	}
	if _, ok := s.FindInstalled("deploy"); ok {
		t.Fatalf("expected permanently missing stale plugin 'deploy' to be pruned by --fix")
	}
}
