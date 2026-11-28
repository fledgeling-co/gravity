package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/config"
	"github.com/fledgeling-co/gravity/internal/ext"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/plugins"
)

// Plugin, marketplace and skill management (§15.2). The store persists under the
// config dir; git-backed marketplaces are cloned into a cache beside it.

func pluginStorePath() string { return filepath.Join(config.ConfigDir(), "plugins.json") }
func marketplaceCacheDir() string {
	return filepath.Join(config.ConfigDir(), "marketplaces")
}

// openPluginStore loads the persisted plugin store (empty when none exists yet).
func openPluginStore() (*plugins.Store, error) {
	return plugins.LoadStore(pluginStorePath(), marketplaceCacheDir())
}

// cmdMarketplace handles `gty marketplace add|list|update|auto-update` (§15.2).
func cmdMarketplace(inv cli.Invocation, w io.Writer) int {
	store, err := openPluginStore()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return outcome.ExitError
	}
	switch inv.Command {
	case "list", "":
		if len(store.Marketplaces) == 0 {
			fmt.Fprintln(w, "no marketplaces added")
			fmt.Fprintln(w, "add one: gty marketplace add <git-url-or-path>")
			return outcome.ExitDone
		}
		for _, m := range store.Marketplaces {
			kind := "local"
			if m.IsGit {
				kind = "git"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\n", m.Name, kind, m.Source)
		}
		return outcome.ExitDone
	case "add":
		if len(inv.Positionals) == 0 {
			fmt.Fprintln(os.Stderr, "gty marketplace add: needs a git URL or local path")
			return outcome.ExitUsage
		}
		cctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		mk, err := store.AddMarketplace(cctx, inv.Positionals[0])
		if err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		fmt.Fprintf(w, "added marketplace %s\n", mk.Name)
		if man, err := plugins.ReadMarketplaceManifest(mk.Path); err == nil && len(man.Plugins) > 0 {
			fmt.Fprintf(w, "it lists %d plugin(s): install one with gty plugin install <name>@%s\n", len(man.Plugins), mk.Name)
		}
		return outcome.ExitDone
	case "update":
		cctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		updated, err := store.Update(cctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		if len(updated) == 0 {
			fmt.Fprintln(w, "no git-backed marketplaces to update")
			return outcome.ExitDone
		}
		fmt.Fprintf(w, "updated: %s\n", strings.Join(updated, ", "))
		return outcome.ExitDone
	case "auto-update":
		if len(inv.Positionals) == 0 {
			fmt.Fprintf(w, "auto-update is %v\n", store.AutoUpdate)
			fmt.Fprintln(w, "set it: gty marketplace auto-update on|off")
			return outcome.ExitDone
		}
		on := inv.Positionals[0] == "on" || inv.Positionals[0] == "true"
		if err := store.SetAutoUpdate(on); err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		fmt.Fprintf(w, "auto-update %v\n", on)
		return outcome.ExitDone
	default:
		fmt.Fprintf(os.Stderr, "gty marketplace: unknown subcommand %q\n", inv.Command)
		return outcome.ExitUsage
	}
}

// cmdPlugin handles `gty plugin list|install|uninstall|update` (§15.2).
func cmdPlugin(inv cli.Invocation, w io.Writer) int {
	store, err := openPluginStore()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return outcome.ExitError
	}
	switch inv.Command {
	case "list", "":
		if len(store.Plugins) == 0 {
			fmt.Fprintln(w, "no plugins installed")
			fmt.Fprintln(w, "add a marketplace, then: gty plugin install <name>@<marketplace>")
			return outcome.ExitDone
		}
		for _, p := range store.Plugins {
			line := fmt.Sprintf("%s@%s", p.Plugin, p.Marketplace)
			if man, err := plugins.ReadPluginManifest(p.Root); err == nil && man.Description != "" {
				line += "\t" + man.Description
			}
			fmt.Fprintln(w, line)
		}
		return outcome.ExitDone
	case "install":
		if len(inv.Positionals) == 0 {
			fmt.Fprintln(os.Stderr, "gty plugin install: needs <name>@<marketplace> (or <name> --marketplace <m>)")
			return outcome.ExitUsage
		}
		name, market := parsePluginRef(inv.Positionals[0], inv.Flags["marketplace"])
		if market == "" {
			fmt.Fprintln(os.Stderr, "gty plugin install: name the marketplace as <name>@<marketplace> or --marketplace <m>")
			return outcome.ExitUsage
		}
		if err := store.Install(name, market); err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		fmt.Fprintf(w, "installed %s@%s\n", name, market)
		return outcome.ExitDone
	case "uninstall", "remove":
		if len(inv.Positionals) == 0 {
			fmt.Fprintln(os.Stderr, "gty plugin uninstall: needs a plugin name")
			return outcome.ExitUsage
		}
		name, _ := parsePluginRef(inv.Positionals[0], "")
		if !store.Uninstall(name) {
			fmt.Fprintf(os.Stderr, "gty plugin uninstall: no plugin named %q installed\n", name)
			return outcome.ExitError
		}
		fmt.Fprintf(w, "uninstalled %s\n", name)
		return outcome.ExitDone
	case "update":
		cctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		updated, err := store.Update(cctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		if len(updated) == 0 {
			fmt.Fprintln(w, "no git-backed marketplaces to pull (installed plugins are already current)")
			return outcome.ExitDone
		}
		fmt.Fprintf(w, "pulled: %s\n", strings.Join(updated, ", "))
		return outcome.ExitDone
	default:
		fmt.Fprintf(os.Stderr, "gty plugin: unknown subcommand %q\n", inv.Command)
		return outcome.ExitUsage
	}
}

// parsePluginRef splits "name@marketplace" (or a bare name plus a --marketplace
// flag) into its parts.
func parsePluginRef(ref, flagMarket string) (name, market string) {
	if i := strings.LastIndex(ref, "@"); i > 0 {
		return ref[:i], ref[i+1:]
	}
	return ref, flagMarket
}

// cmdSkills handles `gty skills list` (§15.2, EXT-7): the skills a run would see,
// from the workspace skill dirs and every installed plugin.
func cmdSkills(inv cli.Invocation, w io.Writer) int {
	switch inv.Command {
	case "list", "":
		cwd, _ := os.Getwd()
		home, _ := os.UserHomeDir()
		dirs := ext.SkillDirs(cwd, home)
		if store, err := openPluginStore(); err == nil {
			for _, c := range store.Contributions() {
				dirs = append(dirs, c.SkillDirs...)
			}
		}
		skills := ext.DiscoverSkills(dirs)
		if len(skills) == 0 {
			fmt.Fprintln(w, "no skills found")
			fmt.Fprintf(w, "put a skill dir (with a SKILL.md) under %s or install a plugin that ships one\n",
				filepath.Join(home, ".config", "gravity", "skills"))
			return outcome.ExitDone
		}
		for _, s := range skills {
			if s.Description != "" {
				fmt.Fprintf(w, "%s\t%s\n", s.Name, s.Description)
			} else {
				fmt.Fprintln(w, s.Name)
			}
		}
		return outcome.ExitDone
	default:
		fmt.Fprintf(os.Stderr, "gty skills: unknown subcommand %q\n", inv.Command)
		return outcome.ExitUsage
	}
}
