package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fledgeling-co/gravity/internal/plugins"
	"github.com/fledgeling-co/gravity/internal/tui"
)

// EXT-10: extManager satisfies both v1 tui.ExtensionManager and (via V2() /
// newExtManagerV2) full Phase 0 tui.ExtensionManagerV2 against a real Store.
func TestExtManagerV2FullLifecycle(t *testing.T) {
	home := t.TempDir()
	cwd := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	selectedConfig = ""
	t.Cleanup(func() { selectedConfig = "" })

	mk := buildFixtureCLIMarketplace(t)
	storePath := filepath.Join(home, ".config", "gravity", "plugins.json")
	cacheDir := filepath.Join(home, ".config", "gravity", "marketplaces")
	storeLoader := func() (*plugins.Store, error) {
		return plugins.LoadStore(storePath, cacheDir)
	}
	st, err := storeLoader()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddMarketplace(context.Background(), mk); err != nil {
		t.Fatal(err)
	}

	mgr := &extManager{cwd: cwd, home: home, storeFn: storeLoader}
	var v1 tui.ExtensionManager = mgr
	var v2 tui.ExtensionManagerV2 = mgr.V2()

	// SearchCatalog finds the uninstalled plugin.
	hits := v2.SearchCatalog("toolkit")
	if len(hits) != 1 || hits[0].Ref != "toolkit@acme-cli" || hits[0].Installed {
		t.Fatalf("SearchCatalog = %+v", hits)
	}

	// Install via V2.
	msg, err := v2.Install(context.Background(), "toolkit@acme-cli")
	if err != nil || !strings.Contains(msg, "installed toolkit@acme-cli") {
		t.Fatalf("Install: msg=%q err=%v", msg, err)
	}

	// Snapshot via v1 shows installed plugin and its skill.
	snap := v1.Snapshot()
	if len(snap.Marketplaces) != 1 || len(snap.Plugins) != 1 || len(snap.Skills) != 1 {
		t.Fatalf("unexpected Snapshot: %+v", snap)
	}

	// Disable via V2 excludes skills from Snapshot.
	if err := v2.SetEnabled("toolkit", false); err != nil {
		t.Fatalf("SetEnabled(false): %v", err)
	}
	snapDis := v2.Snapshot()
	if len(snapDis.Skills) != 0 {
		t.Fatalf("disabled plugin should not contribute skills to Snapshot: %+v", snapDis.Skills)
	}
	if err := v2.SetEnabled("toolkit", true); err != nil {
		t.Fatalf("SetEnabled(true): %v", err)
	}

	// Details returns inventory, token cost, and changelog.
	det, err := v2.Details("toolkit@acme-cli")
	if err != nil {
		t.Fatalf("Details: %v", err)
	}
	if det.Version != "2.1.0" || len(det.Skills) != 1 || det.TokenCost <= 0 || !strings.Contains(det.Changelog, "v2.1.0 initial toolkit") {
		t.Fatalf("unexpected Details: %+v", det)
	}

	// ToggleAutoUpdate and UpdateAll work through both v1 and v2.
	on, err := v2.ToggleAutoUpdate()
	if err != nil || !on {
		t.Fatalf("ToggleAutoUpdate: on=%v err=%v", on, err)
	}
	if _, err := v1.UpdateAll(); err != nil {
		t.Fatalf("v1 UpdateAll: %v", err)
	}
	if _, err := v2.UpdateAll(context.Background()); err != nil {
		t.Fatalf("v2 UpdateAll: %v", err)
	}

	// Doctor detects & fixes a broken symlink.
	dead := filepath.Join(mk, "plugins", "toolkit", "skills", "broken")
	if err := os.Symlink(filepath.Join(home, "missing"), dead); err != nil {
		t.Fatal(err)
	}
	checks, err := v2.Doctor(false)
	if err != nil {
		t.Fatalf("Doctor(false): %v", err)
	}
	sawFail := false
	for _, c := range checks {
		if c.Status == tui.DoctorFail {
			sawFail = true
		}
	}
	if !sawFail {
		t.Fatalf("expected Doctor(false) to flag broken symlink: %+v", checks)
	}
	fixed, err := v2.Doctor(true)
	if err != nil {
		t.Fatalf("Doctor(true): %v", err)
	}
	sawFixed := false
	for _, c := range fixed {
		if c.Fixed {
			sawFixed = true
		}
	}
	if !sawFixed {
		t.Fatalf("expected Doctor(true) to repair broken symlink: %+v", fixed)
	}

	// Uninstall removes plugin cleanly.
	if err := v2.Uninstall("toolkit"); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if len(v2.Snapshot().Plugins) != 0 {
		t.Fatalf("expected 0 plugins after Uninstall")
	}
}
