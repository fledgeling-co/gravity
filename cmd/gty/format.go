package main

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/fledgeling-co/gravity/internal/account"
	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/eval"
	"github.com/fledgeling-co/gravity/internal/ext"
	"github.com/fledgeling-co/gravity/internal/mcp"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/session"
	"github.com/fledgeling-co/gravity/internal/tools"
)

// formatSubcommand handles `--format=NAME[ATTRIBUTES](PROJECTION)` (CLI-3) for
// read-only subcommands and generic text output. Returns (handled, code).
func formatSubcommand(inv cli.Invocation, f cli.Format, w io.Writer) (bool, int) {
	if f.Name == "none" {
		// Suppress stdout while still validating and executing the command.
		invNoFmt := inv
		invNoFmt.Flags = copyFlagsWithout(inv.Flags, "format")
		return false, 0 // caller redirects stdout to io.Discard
	}
	records, ok, err := structuredRecords(inv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return true, outcome.ExitError
	}
	if !ok {
		return false, 0
	}
	if err := writeFormatted(w, f, records); err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return true, outcome.ExitError
	}
	return true, outcome.ExitDone
}

func copyFlagsWithout(m map[string]string, drop string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		if k != drop {
			out[k] = v
		}
	}
	return out
}

func structuredRecords(inv cli.Invocation) ([]map[string]any, bool, error) {
	switch inv.Group {
	case "info":
		home, _ := os.UserHomeDir()
		return []map[string]any{{
			"version":       version,
			"config_dir":    configDirPath(),
			"sessions_root": session.DefaultRoot(),
			"home":          home,
			"default_model": defaultModelID(),
		}}, true, nil
	case "models":
		if inv.Command != "" && inv.Command != "list" && inv.Command != "describe" {
			return nil, false, nil
		}
		reg := model.NewRegistry()
		if inv.Command == "describe" && len(inv.Positionals) > 0 {
			m, ok := reg.Get(inv.Positionals[0])
			if !ok {
				return nil, true, fmt.Errorf("unknown model %q", inv.Positionals[0])
			}
			return []map[string]any{modelRecord(m)}, true, nil
		}
		var out []map[string]any
		for _, m := range reg.List() {
			out = append(out, modelRecord(m))
		}
		return out, true, nil
	case "tools":
		if inv.Command != "" && inv.Command != "list" {
			return nil, false, nil
		}
		return toolRecords(configuredTools()), true, nil
	case "config":
		if inv.Command != "" && inv.Command != "list" && inv.Command != "get" {
			return nil, false, nil
		}
		if inv.Command == "get" && len(inv.Positionals) > 0 {
			rv, err := configResolver().Resolve(inv.Positionals[0])
			if err != nil {
				return nil, true, err
			}
			return []map[string]any{{"key": rv.Key, "value": rv.Value, "source": rv.Source.String()}}, true, nil
		}
		list, err := configResolver().List()
		if err != nil {
			return nil, true, err
		}
		var out []map[string]any
		for _, rv := range list {
			out = append(out, map[string]any{"key": rv.Key, "value": rv.Value, "source": rv.Source.String()})
		}
		return out, true, nil
	case "eval":
		if inv.Command != "" && inv.Command != "list" {
			return nil, false, nil
		}
		var out []map[string]any
		for _, s := range eval.Suites1_0 {
			out = append(out, map[string]any{"id": s.ID, "kind": s.Kind, "adapter": s.Adapter, "primary": s.Primary})
		}
		return out, true, nil
	case "mcp":
		if inv.Command != "" && inv.Command != "list" {
			return nil, false, nil
		}
		cfg, err := mcp.LoadConfig(mcpConfigPath())
		if err != nil {
			return nil, true, err
		}
		var out []map[string]any
		for _, s := range cfg.Servers {
			out = append(out, map[string]any{"name": s.Name, "transport": string(s.Transport), "command": s.Command, "url": s.URL})
		}
		return out, true, nil
	case "auth":
		if inv.Command != "list" {
			return nil, false, nil
		}
		store, _ := account.Load(accountsPath())
		var out []map[string]any
		if store != nil {
			active, _ := store.Active()
			for _, a := range store.List() {
				out = append(out, map[string]any{
					"id": a.ID, "mode": string(a.Mode), "tier": a.Tier,
					"active": a.ID == active.ID, "tos_disabled": a.TOSDisabled,
				})
			}
		}
		return out, true, nil
	case "skills":
		if inv.Command != "" && inv.Command != "list" {
			return nil, false, nil
		}
		cwd, _ := os.Getwd()
		home, _ := os.UserHomeDir()
		var out []map[string]any
		for _, sk := range ext.DiscoverSkills(ext.SkillDirs(cwd, home)) {
			out = append(out, map[string]any{"name": sk.Name, "path": sk.Path, "description": sk.Description})
		}
		return out, true, nil
	case "sessions":
		if inv.Command != "" && inv.Command != "list" {
			return nil, false, nil
		}
		root := session.DefaultRoot()
		entries, _ := os.ReadDir(root)
		var out []map[string]any
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			wd, _ := os.ReadFile(root + "/" + e.Name() + "/workdir")
			out = append(out, map[string]any{"id": e.Name(), "workdir": strings.TrimSpace(string(wd))})
		}
		return out, true, nil
	}
	return nil, false, nil
}

func toolRecords(list []tools.Tool) []map[string]any {
	out := make([]map[string]any, 0, len(list))
	for _, t := range list {
		out = append(out, map[string]any{
			"name":        t.Name,
			"gating":      string(t.Gating),
			"source":      string(t.Source),
			"description": t.Description,
		})
	}
	return out
}

func configDirPath() string {
	dir, _ := os.UserHomeDir()
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return xdg + "/gravity"
	}
	return dir + "/.config/gravity"
}

func modelRecord(m model.Model) map[string]any {
	return map[string]any{
		"id":           m.ID,
		"role":         m.Role,
		"description":  m.Description,
		"levels":       joinLevels(m.Levels),
		"input_per_m":  m.Price.InputPerM,
		"output_per_m": m.Price.OutputPerM,
		"cached_per_m": m.Price.CachedInputPerM,
	}
}

func projectRecords(records []map[string]any, projection string) ([]string, []map[string]any) {
	var cols []string
	if strings.TrimSpace(projection) != "" {
		for _, part := range strings.Split(projection, ",") {
			if k := strings.TrimSpace(part); k != "" {
				cols = append(cols, k)
			}
		}
	} else if len(records) > 0 {
		for k := range records[0] {
			cols = append(cols, k)
		}
		sort.Strings(cols)
	}
	if strings.TrimSpace(projection) == "" {
		return cols, records
	}
	projected := make([]map[string]any, len(records))
	for i, rec := range records {
		m := make(map[string]any, len(cols))
		for _, c := range cols {
			if v, ok := rec[c]; ok {
				m[c] = v
			}
		}
		projected[i] = m
	}
	return cols, projected
}

func writeFormatted(w io.Writer, f cli.Format, records []map[string]any) error {
	cols, rows := projectRecords(records, f.Projection)
	switch f.Name {
	case "none":
		return nil
	case "json":
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(rows)
	case "yaml":
		for _, r := range rows {
			fmt.Fprintln(w, "---")
			for _, c := range cols {
				fmt.Fprintf(w, "%s: %v\n", c, r[c])
			}
		}
		return nil
	case "csv":
		cw := csv.NewWriter(w)
		if len(cols) > 0 {
			_ = cw.Write(cols)
		}
		for _, r := range rows {
			line := make([]string, len(cols))
			for i, c := range cols {
				line[i] = fmt.Sprint(r[c])
			}
			_ = cw.Write(line)
		}
		cw.Flush()
		return cw.Error()
	case "value":
		for _, r := range rows {
			parts := make([]string, len(cols))
			for i, c := range cols {
				parts[i] = fmt.Sprint(r[c])
			}
			fmt.Fprintln(w, strings.Join(parts, "\t"))
		}
		return nil
	case "table":
		if len(cols) > 0 {
			fmt.Fprintln(w, strings.Join(cols, "\t"))
		}
		for _, r := range rows {
			parts := make([]string, len(cols))
			for i, c := range cols {
				parts[i] = fmt.Sprint(r[c])
			}
			fmt.Fprintln(w, strings.Join(parts, "\t"))
		}
		return nil
	default:
		return fmt.Errorf("unknown format %q", f.Name)
	}
}

// formatPlainFallback wraps unstructured text output when a command does not
// expose typed records and the caller asked for --format=json|yaml|csv|value|table.
func formatPlainFallback(w io.Writer, f cli.Format, raw string) {
	if f.Name == "none" {
		return
	}
	lines := strings.Split(strings.TrimRight(raw, "\n"), "\n")
	var recs []map[string]any
	for _, l := range lines {
		if l != "" {
			recs = append(recs, map[string]any{"output": l})
		}
	}
	_ = writeFormatted(w, f, recs)
}
