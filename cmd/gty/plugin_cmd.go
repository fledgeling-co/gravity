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

// Plugin, marketplace and skill management (§15.2, EXT-11, EXT-12, EXT-13).
// The store persists under the config dir; git-backed marketplaces are sparsely
// cloned into a cache beside it.

func pluginStorePath() string { return filepath.Join(config.ConfigDir(), "plugins.json") }
func marketplaceCacheDir() string {
	return filepath.Join(config.ConfigDir(), "marketplaces")
}

// openPluginStore loads the persisted plugin store (empty when none exists yet).
func openPluginStore() (*plugins.Store, error) {
	return plugins.LoadStore(pluginStorePath(), marketplaceCacheDir())
}

// resolvedSkillDirs returns skill discovery directories for cwd and home using
// configured skills.extra_dirs / skills.discover_other_harnesses plus enabled
// installed plugins (EXT-13).
func resolvedSkillDirs(cwd, home string, store *plugins.Store) []string {
	var extraDirs []string
	discoverOther := false
	if r, _ := config.Load(cwd, selectedConfig); r != nil {
		if raw, err := r.Get("skills.extra_dirs"); err == nil {
			extraDirs = ext.ParseExtraSkillDirs(raw)
		}
		if raw, err := r.Get("skills.discover_other_harnesses"); err == nil && raw == "true" {
			discoverOther = true
		}
	}
	var pluginDirs []string
	if store != nil {
		for _, c := range store.Contributions() {
			pluginDirs = append(pluginDirs, c.SkillDirs...)
		}
	}
	return ext.SkillDirsWithPlugins(cwd, home, extraDirs, discoverOther, pluginDirs)
}

// cmdMarketplace handles `gty marketplace add|list|remove|update|changelog|auto-update` (EXT-11).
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
				if m.Sparse {
					kind = "git (sparse)"
				}
			}
			count := 0
			if man, err := plugins.ReadMarketplaceManifest(m.Path); err == nil {
				count = len(man.Plugins)
			}
			fmt.Fprintf(w, "%s\t%s\t%d plugin(s)\t%s\n", m.Name, kind, count, m.Source)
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
	case "remove", "rm":
		if len(inv.Positionals) == 0 {
			fmt.Fprintln(os.Stderr, "gty marketplace remove: needs a marketplace name")
			return outcome.ExitUsage
		}
		name := inv.Positionals[0]
		if err := store.RemoveMarketplace(name); err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		fmt.Fprintf(w, "removed marketplace %s\n", name)
		return outcome.ExitDone
	case "update":
		cctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		if len(inv.Positionals) > 0 {
			name := inv.Positionals[0]
			pulled, err := store.UpdateMarketplace(cctx, name)
			if err != nil {
				fmt.Fprintln(os.Stderr, "gty:", err)
				return outcome.ExitError
			}
			if !pulled {
				fmt.Fprintf(w, "marketplace %s is local (already current)\n", name)
				return outcome.ExitDone
			}
			fmt.Fprintf(w, "updated: %s\n", name)
			return outcome.ExitDone
		}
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
	case "changelog":
		if len(inv.Positionals) == 0 {
			fmt.Fprintln(os.Stderr, "gty marketplace changelog: needs a marketplace name")
			return outcome.ExitUsage
		}
		cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		logText, err := store.MarketplaceChangelog(cctx, inv.Positionals[0])
		if err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		if logText == "" {
			fmt.Fprintf(w, "no changelog or git history found for marketplace %s\n", inv.Positionals[0])
			return outcome.ExitDone
		}
		fmt.Fprintln(w, logText)
		return outcome.ExitDone
	case "auto-update":
		if len(inv.Positionals) == 0 {
			fmt.Fprintf(w, "auto-update is %v\n", store.AutoUpdate)
			fmt.Fprintln(w, "set it: gty marketplace auto-update on|off")
			return outcome.ExitDone
		}
		var on bool
		switch strings.ToLower(inv.Positionals[0]) {
		case "on", "true":
			on = true
		case "off", "false":
			on = false
		default:
			fmt.Fprintf(os.Stderr, "gty marketplace auto-update: invalid value %q (use on or off)\n", inv.Positionals[0])
			return outcome.ExitUsage
		}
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

// cmdPlugin handles `gty plugin list|search|install|uninstall|enable|disable|update|details|validate|changelog|doctor` (EXT-11).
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
			state := "enabled"
			if !p.Enabled {
				state = "disabled"
			}
			line := fmt.Sprintf("%s@%s\t%s", p.Plugin, p.Marketplace, state)
			if p.CommitSHA != "" {
				sha := p.CommitSHA
				if len(sha) > 10 {
					sha = sha[:10]
				}
				line += "\t" + sha
			}
			if man, err := plugins.ReadPluginManifest(p.Root); err == nil && man.Description != "" {
				line += "\t" + man.Description
			}
			fmt.Fprintln(w, line)
		}
		return outcome.ExitDone
	case "search":
		query := strings.Join(inv.Positionals, " ")
		hits := store.SearchCatalog(query)
		if len(hits) == 0 {
			if query == "" {
				fmt.Fprintln(w, "no plugins found in registered marketplaces")
			} else {
				fmt.Fprintf(w, "no plugins match %q\n", query)
			}
			return outcome.ExitDone
		}
		for _, e := range hits {
			state := "available"
			if e.Installed {
				if e.Enabled {
					state = "installed"
				} else {
					state = "disabled"
				}
			}
			tok := ""
			if e.TokenCost > 0 {
				tok = fmt.Sprintf("~%d tok", e.TokenCost)
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", e.Ref, state, tok, e.Description)
		}
		return outcome.ExitDone
	case "install":
		if len(inv.Positionals) == 0 {
			fmt.Fprintln(os.Stderr, "gty plugin install: needs <name>@<marketplace> (or <name> --marketplace=<m>)")
			return outcome.ExitUsage
		}
		name, market, rerr := resolvePluginInstallTarget(store, inv.Positionals[0], inv.Flags["marketplace"])
		if rerr != nil {
			fmt.Fprintln(os.Stderr, "gty plugin install:", rerr)
			return outcome.ExitUsage
		}
		cctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		if err := store.InstallContext(cctx, name, market); err != nil {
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
		removed, err := store.UninstallPlugin(inv.Positionals[0])
		if err != nil {
			fmt.Fprintln(os.Stderr, "gty plugin uninstall:", err)
			return outcome.ExitError
		}
		if !removed {
			fmt.Fprintf(os.Stderr, "gty plugin uninstall: no plugin named %q installed\n", inv.Positionals[0])
			return outcome.ExitError
		}
		fmt.Fprintf(w, "uninstalled %s\n", inv.Positionals[0])
		return outcome.ExitDone
	case "enable":
		if len(inv.Positionals) == 0 {
			fmt.Fprintln(os.Stderr, "gty plugin enable: needs a plugin name")
			return outcome.ExitUsage
		}
		if err := store.SetEnabled(inv.Positionals[0], true); err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		fmt.Fprintf(w, "enabled %s\n", inv.Positionals[0])
		return outcome.ExitDone
	case "disable":
		if len(inv.Positionals) == 0 {
			fmt.Fprintln(os.Stderr, "gty plugin disable: needs a plugin name")
			return outcome.ExitUsage
		}
		if err := store.SetEnabled(inv.Positionals[0], false); err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		fmt.Fprintf(w, "disabled %s\n", inv.Positionals[0])
		return outcome.ExitDone
	case "update":
		cctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		if len(inv.Positionals) > 0 {
			target := inv.Positionals[0]
			mktName := target
			if inst, ok := store.FindInstalled(target); ok {
				mktName = inst.Marketplace
			}
			pulled, err := store.UpdateMarketplace(cctx, mktName)
			if err != nil {
				fmt.Fprintln(os.Stderr, "gty:", err)
				return outcome.ExitError
			}
			if !pulled {
				fmt.Fprintf(w, "plugin %s is backed by a local marketplace (already current)\n", target)
				return outcome.ExitDone
			}
			fmt.Fprintf(w, "pulled: %s\n", mktName)
			return outcome.ExitDone
		}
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
	case "details":
		if len(inv.Positionals) == 0 {
			fmt.Fprintln(os.Stderr, "gty plugin details: needs a plugin name or <name>@<marketplace>")
			return outcome.ExitUsage
		}
		cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		d, err := store.Details(cctx, inv.Positionals[0])
		if err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		status := "available"
		if d.Installed {
			if d.Enabled {
				status = "installed (enabled)"
			} else {
				status = "installed (disabled)"
			}
		}
		fmt.Fprintf(w, "plugin:       %s@%s\n", d.Name, d.Marketplace)
		fmt.Fprintf(w, "status:       %s\n", status)
		if d.Version != "" {
			fmt.Fprintf(w, "version:      %s\n", d.Version)
		}
		if d.CommitSHA != "" {
			fmt.Fprintf(w, "commit:       %s\n", d.CommitSHA)
		}
		if d.Description != "" {
			fmt.Fprintf(w, "description:  %s\n", d.Description)
		}
		if d.Root != "" {
			fmt.Fprintf(w, "root:         %s\n", d.Root)
		}
		fmt.Fprintf(w, "token cost:   ~%d tokens\n", d.TokenCost)
		fmt.Fprintf(w, "skills:       %s\n", formatListOrNone(d.Skills))
		fmt.Fprintf(w, "commands:     %s\n", formatListOrNone(d.Commands))
		fmt.Fprintf(w, "mcp servers:  %s\n", formatListOrNone(d.MCPServers))
		fmt.Fprintf(w, "hooks:        %s\n", formatListOrNone(d.Hooks))
		if d.Changelog != "" {
			fmt.Fprintf(w, "\nchangelog:\n%s\n", d.Changelog)
		}
		return outcome.ExitDone
	case "validate":
		if len(inv.Positionals) == 0 {
			fmt.Fprintln(os.Stderr, "gty plugin validate: needs a plugin path or installed plugin name")
			return outcome.ExitUsage
		}
		target := inv.Positionals[0]
		root := target
		if inst, ok := store.FindInstalled(target); ok {
			root = inst.Root
		}
		issues := plugins.ValidatePlugin(root)
		if len(issues) == 0 {
			fmt.Fprintf(w, "valid plugin: %s\n", root)
			return outcome.ExitDone
		}
		fmt.Fprintf(w, "invalid plugin (%d issue(s)): %s\n", len(issues), root)
		for _, iss := range issues {
			fmt.Fprintf(w, "  - %s\n", iss)
		}
		return outcome.ExitError
	case "changelog":
		if len(inv.Positionals) == 0 {
			fmt.Fprintln(os.Stderr, "gty plugin changelog: needs a plugin name or <name>@<marketplace>")
			return outcome.ExitUsage
		}
		cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		d, err := store.Details(cctx, inv.Positionals[0])
		if err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		if d.Changelog == "" {
			fmt.Fprintf(w, "no changelog or git history found for %s@%s\n", d.Name, d.Marketplace)
			return outcome.ExitDone
		}
		fmt.Fprintln(w, d.Changelog)
		return outcome.ExitDone
	case "doctor":
		fix := inv.Bools["fix"]
		cctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		checks, err := store.Doctor(cctx, fix)
		if err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		hasFail := false
		for _, c := range checks {
			tag := string(c.Status)
			if c.Fixed {
				tag = "fixed"
			}
			if c.Status == plugins.DoctorFail {
				hasFail = true
			}
			fmt.Fprintf(w, "[%s] %s — %s\n", tag, c.Name, c.Summary)
			if c.Fix != "" && !c.Fixed {
				fmt.Fprintf(w, "  fix: %s\n", c.Fix)
			}
		}
		if hasFail {
			return outcome.ExitError
		}
		return outcome.ExitDone
	default:
		fmt.Fprintf(os.Stderr, "gty plugin: unknown subcommand %q\n", inv.Command)
		return outcome.ExitUsage
	}
}

func resolvePluginInstallTarget(store *plugins.Store, ref, flagMarket string) (name, market string, err error) {
	name, market = parsePluginRef(ref, flagMarket)
	if market != "" {
		return name, market, nil
	}
	var matches []plugins.CatalogEntry
	for _, e := range store.Catalog() {
		if e.Name == name {
			matches = append(matches, e)
		}
	}
	switch len(matches) {
	case 1:
		return matches[0].Name, matches[0].Marketplace, nil
	case 0:
		return "", "", fmt.Errorf("name the marketplace as <name>@<marketplace> or --marketplace=<m> (no registered marketplace lists %q)", name)
	default:
		mkts := make([]string, len(matches))
		for i, m := range matches {
			mkts[i] = m.Ref
		}
		return "", "", fmt.Errorf("plugin %q exists in multiple marketplaces (%s); specify <name>@<marketplace>", name, strings.Join(mkts, ", "))
	}
}

func formatListOrNone(items []string) string {
	if len(items) == 0 {
		return "none"
	}
	return strings.Join(items, ", ")
}

// parsePluginRef splits "name@marketplace" (or a bare name plus a --marketplace
// flag) into its parts.
func parsePluginRef(ref, flagMarket string) (name, market string) {
	if i := strings.LastIndex(ref, "@"); i > 0 {
		return ref[:i], ref[i+1:]
	}
	return ref, flagMarket
}

// cmdSkills handles `gty skills list|search|info|install|enable|disable` (EXT-7, EXT-11, EXT-13).
func cmdSkills(inv cli.Invocation, w io.Writer) int {
	cwd, _ := os.Getwd()
	home, _ := os.UserHomeDir()
	store, storeErr := openPluginStore()

	switch inv.Command {
	case "list", "":
		var st *plugins.Store
		if storeErr == nil {
			st = store
		}
		dirs := resolvedSkillDirs(cwd, home, st)
		skills := ext.DiscoverSkills(dirs)
		if len(skills) == 0 {
			fmt.Fprintln(w, "no skills found")
			fmt.Fprintf(w, "put a skill dir (with a SKILL.md) under %s or install a plugin that ships one\n",
				filepath.Join(config.ConfigDir(), "skills"))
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
	case "search":
		query := strings.ToLower(strings.TrimSpace(strings.Join(inv.Positionals, " ")))
		words := strings.Fields(query)
		matches := func(hay string) bool {
			low := strings.ToLower(hay)
			for _, wd := range words {
				if !strings.Contains(low, wd) {
					return false
				}
			}
			return true
		}

		var st *plugins.Store
		if storeErr == nil {
			st = store
		}
		dirs := resolvedSkillDirs(cwd, home, st)
		localSkills := ext.DiscoverSkills(dirs)
		seen := map[string]bool{}
		found := 0
		for _, s := range localSkills {
			if matches(s.Name + " " + s.Description) {
				fmt.Fprintf(w, "%s\tinstalled\t%s\n", s.Name, s.Description)
				seen[s.Name] = true
				found++
			}
		}
		if st != nil {
			for _, e := range st.Catalog() {
				for _, sk := range e.Skills {
					if seen[sk] {
						continue
					}
					if matches(sk + " " + e.Name + " " + e.Marketplace + " " + e.Description) {
						state := "available"
						if e.Installed && !e.Enabled {
							state = "disabled"
						}
						fmt.Fprintf(w, "%s\t%s (%s)\t%s\n", sk, state, e.Ref, e.Description)
						found++
					}
				}
			}
		}
		if found == 0 {
			if query == "" {
				fmt.Fprintln(w, "no skills found")
			} else {
				fmt.Fprintf(w, "no skills match %q\n", strings.Join(inv.Positionals, " "))
			}
		}
		return outcome.ExitDone
	case "info":
		if len(inv.Positionals) == 0 {
			fmt.Fprintln(os.Stderr, "gty skills info: needs a skill name")
			return outcome.ExitUsage
		}
		target := inv.Positionals[0]
		var st *plugins.Store
		if storeErr == nil {
			st = store
		}
		dirs := resolvedSkillDirs(cwd, home, st)
		for _, s := range ext.DiscoverSkills(dirs) {
			if s.Name == target {
				fmt.Fprintf(w, "name:        %s\n", s.Name)
				fmt.Fprintf(w, "status:      active\n")
				fmt.Fprintf(w, "path:        %s\n", s.Path)
				if s.Description != "" {
					fmt.Fprintf(w, "description: %s\n", s.Description)
				}
				if owner, ok := findSkillOwnerPlugin(st, target); ok {
					fmt.Fprintf(w, "plugin:      %s@%s\n", owner.Plugin, owner.Marketplace)
				}
				return outcome.ExitDone
			}
		}
		if st != nil {
			for _, e := range st.Catalog() {
				for _, sk := range e.Skills {
					if sk == target {
						status := "available (not installed)"
						if e.Installed && !e.Enabled {
							status = "installed (disabled)"
						}
						fmt.Fprintf(w, "name:        %s\n", sk)
						fmt.Fprintf(w, "status:      %s\n", status)
						fmt.Fprintf(w, "plugin:      %s\n", e.Ref)
						if e.Description != "" {
							fmt.Fprintf(w, "description: %s\n", e.Description)
						}
						return outcome.ExitDone
					}
				}
			}
		}
		fmt.Fprintf(os.Stderr, "gty skills info: skill %q not found\n", target)
		return outcome.ExitError
	case "install":
		if storeErr != nil {
			fmt.Fprintln(os.Stderr, "gty:", storeErr)
			return outcome.ExitError
		}
		if len(inv.Positionals) == 0 {
			fmt.Fprintln(os.Stderr, "gty skills install: needs a skill or plugin name (<name> or <plugin>@<marketplace>)")
			return outcome.ExitUsage
		}
		target := inv.Positionals[0]
		name, market, rerr := resolveSkillInstallTarget(store, target, inv.Flags["marketplace"])
		if rerr != nil {
			fmt.Fprintln(os.Stderr, "gty skills install:", rerr)
			return outcome.ExitError
		}
		cctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		if err := store.InstallContext(cctx, name, market); err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		fmt.Fprintf(w, "installed plugin %s@%s\n", name, market)
		return outcome.ExitDone
	case "enable", "disable":
		if storeErr != nil {
			fmt.Fprintln(os.Stderr, "gty:", storeErr)
			return outcome.ExitError
		}
		if len(inv.Positionals) == 0 {
			fmt.Fprintf(os.Stderr, "gty skills %s: needs a skill or plugin name\n", inv.Command)
			return outcome.ExitUsage
		}
		target := inv.Positionals[0]
		enable := inv.Command == "enable"
		pluginTarget := target
		if _, ok := store.FindInstalled(target); !ok {
			if owner, ok := findSkillOwnerPlugin(store, target); ok {
				pluginTarget = owner.Plugin + "@" + owner.Marketplace
			} else {
				fmt.Fprintf(os.Stderr, "gty skills %s: no installed plugin provides %q\n", inv.Command, target)
				return outcome.ExitError
			}
		}
		if err := store.SetEnabled(pluginTarget, enable); err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		verb := "enabled"
		if !enable {
			verb = "disabled"
		}
		fmt.Fprintf(w, "%s %s\n", verb, pluginTarget)
		return outcome.ExitDone
	default:
		fmt.Fprintf(os.Stderr, "gty skills: unknown subcommand %q\n", inv.Command)
		return outcome.ExitUsage
	}
}

func resolveSkillInstallTarget(store *plugins.Store, target, flagMarket string) (name, market string, err error) {
	if pName, pMkt, perr := resolvePluginInstallTarget(store, target, flagMarket); perr == nil {
		return pName, pMkt, nil
	}
	var matches []plugins.CatalogEntry
	for _, e := range store.Catalog() {
		if flagMarket != "" && e.Marketplace != flagMarket {
			continue
		}
		for _, sk := range e.Skills {
			if sk == target {
				matches = append(matches, e)
				break
			}
		}
	}
	switch len(matches) {
	case 1:
		return matches[0].Name, matches[0].Marketplace, nil
	case 0:
		return "", "", fmt.Errorf("no catalog plugin provides skill %q", target)
	default:
		refs := make([]string, len(matches))
		for i, m := range matches {
			refs[i] = m.Ref
		}
		return "", "", fmt.Errorf("skill %q is provided by multiple plugins (%s); install one directly", target, strings.Join(refs, ", "))
	}
}

func findSkillOwnerPlugin(store *plugins.Store, skillName string) (plugins.Installed, bool) {
	if store == nil {
		return plugins.Installed{}, false
	}
	for _, p := range store.Plugins {
		inv := plugins.InspectComponents(p.Root)
		for _, sk := range inv.Skills {
			if sk == skillName {
				return p, true
			}
		}
	}
	return plugins.Installed{}, false
}
