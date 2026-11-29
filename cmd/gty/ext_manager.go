package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/fledgeling-co/gravity/internal/ext"
	"github.com/fledgeling-co/gravity/internal/plugins"
	"github.com/fledgeling-co/gravity/internal/tui"
)

// extManager drives the TUI's extension panel (§15.2, EXT-10) over the
// persisted plugin store and skill discovery, keeping the v1 ExtensionManager
// contract intact for cmd/gty/main.go while exposing full ExtensionManagerV2
// capabilities via V2() and extManagerV2.
type extManager struct {
	cwd     string
	home    string
	storeFn func() (*plugins.Store, error)
}

// extManagerV2 adapts extManager to the frozen Phase 0 tui.ExtensionManagerV2
// interface (whose UpdateAll takes context.Context).
type extManagerV2 struct {
	*extManager
}

var (
	_ tui.ExtensionManager   = (*extManager)(nil)
	_ tui.ExtensionManagerV2 = (*extManagerV2)(nil)
)

// newExtManager builds the manager for the TUI's /plugins panel.
func newExtManager(cwd string) *extManager { return &extManager{cwd: cwd} }

// V2 exposes the full tui.ExtensionManagerV2 surface for the 4-tab /plugins modal.
func (e *extManager) V2() tui.ExtensionManagerV2 { return &extManagerV2{extManager: e} }

func (e *extManager) store() (*plugins.Store, error) {
	if e.storeFn != nil {
		return e.storeFn()
	}
	return openPluginStore()
}

func (e *extManager) homeDir() string {
	if e.home != "" {
		return e.home
	}
	h, _ := os.UserHomeDir()
	return h
}

// Snapshot reads the current marketplaces, installed plugins and discovered
// skills.
func (e *extManager) Snapshot() tui.ExtensionSnapshot {
	var snap tui.ExtensionSnapshot
	store, err := e.store()
	if err != nil {
		return snap
	}
	snap.AutoUpdate = store.AutoUpdate
	for _, m := range store.Marketplaces {
		kind := "local"
		if m.IsGit {
			kind = "git"
			if m.Sparse {
				kind = "git/sparse"
			}
		}
		snap.Marketplaces = append(snap.Marketplaces, tui.ExtRow{Name: m.Name, Detail: kind + "  " + m.Source})
	}
	for _, p := range store.Plugins {
		state := "enabled"
		if !p.Enabled {
			state = "disabled"
		}
		detail := "@" + p.Marketplace + "  [" + state + "]"
		if man, err := plugins.ReadPluginManifest(p.Root); err == nil && man.Description != "" {
			detail += "  " + man.Description
		}
		snap.Plugins = append(snap.Plugins, tui.ExtRow{Name: p.Plugin, Detail: detail})
	}
	dirs := resolvedSkillDirs(e.cwd, e.homeDir(), store)
	for _, s := range ext.DiscoverSkills(dirs) {
		snap.Skills = append(snap.Skills, tui.ExtRow{Name: s.Name, Detail: s.Description})
	}
	return snap
}

// SearchCatalog searches registered marketplaces for plugins matching query.
func (e *extManager) SearchCatalog(query string) []tui.CatalogEntry {
	store, err := e.store()
	if err != nil {
		return nil
	}
	hits := store.SearchCatalog(query)
	out := make([]tui.CatalogEntry, 0, len(hits))
	for _, h := range hits {
		out = append(out, tui.CatalogEntry{
			Name:        h.Name,
			Marketplace: h.Marketplace,
			Ref:         h.Ref,
			Version:     h.Version,
			Description: h.Description,
			Installed:   h.Installed,
			Enabled:     h.Enabled,
			Skills:      h.Skills,
			Commands:    h.Commands,
			MCPServers:  h.MCPServers,
			Hooks:       h.Hooks,
			TokenCost:   h.TokenCost,
		})
	}
	return out
}

// Install installs a plugin reference (e.g. "name@marketplace" or unambiguous
// bare name) and returns a status summary.
func (e *extManager) Install(ctx context.Context, ref string) (string, error) {
	store, err := e.store()
	if err != nil {
		return "", err
	}
	name, market, err := resolvePluginInstallTarget(store, ref, "")
	if err != nil {
		return "", err
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
	}
	if err := store.InstallContext(ctx, name, market); err != nil {
		return "", err
	}
	return fmt.Sprintf("installed %s@%s", name, market), nil
}

// Uninstall removes an installed plugin by name or name@marketplace.
func (e *extManager) Uninstall(name string) error {
	store, err := e.store()
	if err != nil {
		return err
	}
	removed, err := store.UninstallPlugin(name)
	if err != nil {
		return err
	}
	if !removed {
		return fmt.Errorf("plugin %q is not installed", name)
	}
	return nil
}

// SetEnabled enables or disables an installed plugin without uninstalling it.
func (e *extManager) SetEnabled(name string, enabled bool) error {
	store, err := e.store()
	if err != nil {
		return err
	}
	return store.SetEnabled(name, enabled)
}

// Details returns full component inventory, commit SHA, projected token cost,
// and changelog for the named plugin.
func (e *extManager) Details(name string) (tui.PluginDetails, error) {
	store, err := e.store()
	if err != nil {
		return tui.PluginDetails{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	d, err := store.Details(ctx, name)
	if err != nil {
		return tui.PluginDetails{}, err
	}
	return tui.PluginDetails{
		Name:        d.Name,
		Marketplace: d.Marketplace,
		Version:     d.Version,
		CommitSHA:   d.CommitSHA,
		Description: d.Description,
		Root:        d.Root,
		Installed:   d.Installed,
		Enabled:     d.Enabled,
		Skills:      d.Skills,
		Commands:    d.Commands,
		MCPServers:  d.MCPServers,
		Hooks:       d.Hooks,
		TokenCost:   d.TokenCost,
		Changelog:   d.Changelog,
	}, nil
}

// UpdateAll pulls every git-backed marketplace (v1 ExtensionManager contract).
func (e *extManager) UpdateAll() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	return e.UpdateAllContext(ctx)
}

// UpdateAllContext pulls every git-backed marketplace using ctx.
func (e *extManager) UpdateAllContext(ctx context.Context) (string, error) {
	store, err := e.store()
	if err != nil {
		return "", err
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
	}
	updated, err := store.Update(ctx)
	if err != nil {
		return "", err
	}
	if len(updated) == 0 {
		return "nothing to pull (no git marketplaces)", nil
	}
	return fmt.Sprintf("pulled %d marketplace(s)", len(updated)), nil
}

// UpdateAll pulls every git-backed marketplace (tui.ExtensionManagerV2 contract).
func (e *extManagerV2) UpdateAll(ctx context.Context) (string, error) {
	return e.UpdateAllContext(ctx)
}

// ToggleAutoUpdate flips auto-update-on-start.
func (e *extManager) ToggleAutoUpdate() (bool, error) {
	store, err := e.store()
	if err != nil {
		return false, err
	}
	next := !store.AutoUpdate
	if err := store.SetAutoUpdate(next); err != nil {
		return store.AutoUpdate, err
	}
	return next, nil
}

// Doctor inspects plugin manifests, links, and marketplaces; when fix is true
// it repairs recoverable issues in place.
func (e *extManager) Doctor(fix bool) ([]tui.DoctorCheck, error) {
	store, err := e.store()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	checks, err := store.Doctor(ctx, fix)
	if err != nil {
		return nil, err
	}
	out := make([]tui.DoctorCheck, 0, len(checks))
	for _, c := range checks {
		out = append(out, tui.DoctorCheck{
			Name:    c.Name,
			Status:  tui.DoctorStatus(c.Status),
			Summary: c.Summary,
			Fix:     c.Fix,
			Fixed:   c.Fixed,
		})
	}
	return out, nil
}
