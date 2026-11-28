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

// extManager drives the TUI's extension panel (§15.2) over the persisted plugin
// store and skill discovery, so the TUI can list and manage plugins, marketplaces
// and skills without importing the store itself.
type extManager struct{ cwd string }

// newExtManager builds the manager for the TUI's /plugins panel.
func newExtManager(cwd string) *extManager { return &extManager{cwd: cwd} }

func (e *extManager) store() (*plugins.Store, error) { return openPluginStore() }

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
		}
		snap.Marketplaces = append(snap.Marketplaces, tui.ExtRow{Name: m.Name, Detail: kind + "  " + m.Source})
	}
	for _, p := range store.Plugins {
		detail := "@" + p.Marketplace
		if man, err := plugins.ReadPluginManifest(p.Root); err == nil && man.Description != "" {
			detail += "  " + man.Description
		}
		snap.Plugins = append(snap.Plugins, tui.ExtRow{Name: p.Plugin, Detail: detail})
	}
	home, _ := os.UserHomeDir()
	dirs := ext.SkillDirs(e.cwd, home)
	for _, c := range store.Contributions() {
		dirs = append(dirs, c.SkillDirs...)
	}
	for _, s := range ext.DiscoverSkills(dirs) {
		snap.Skills = append(snap.Skills, tui.ExtRow{Name: s.Name, Detail: s.Description})
	}
	return snap
}

// UpdateAll pulls every git-backed marketplace.
func (e *extManager) UpdateAll() (string, error) {
	store, err := e.store()
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	updated, err := store.Update(ctx)
	if err != nil {
		return "", err
	}
	if len(updated) == 0 {
		return "nothing to pull (no git marketplaces)", nil
	}
	return fmt.Sprintf("pulled %d marketplace(s)", len(updated)), nil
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
