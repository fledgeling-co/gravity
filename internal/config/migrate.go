package config

import "sort"

// agy migration (CFG-6). `gty migrate agy` maps agy's settings to Gravity's
// schema where they correspond — instruction-file locations, MCP servers
// (deduplicated against the router), skills, rules, modes — and reports every agy
// setting it could not map rather than dropping it silently.

// AgyMCPServer is one MCP server in agy's settings.
type AgyMCPServer struct {
	Name    string
	Command string // stdio command, or empty for a URL server
	URL     string // http(s) URL, or empty for a stdio server
}

// AgySettings is the subset of agy's settings Gravity migrates, plus Extra for
// everything else, which is reported as unmapped (CFG-6).
type AgySettings struct {
	InstructionFiles []string // e.g. GEMINI.md paths
	MCP              []AgyMCPServer
	Skills           []string
	Rules            []string
	Mode             string            // agy's permission mode
	Extra            map[string]string // settings Gravity has no equivalent for
}

// MigrationReport is the result of a migration (CFG-6).
type MigrationReport struct {
	InstructionFiles []string       // carried over
	MCPAdded         []AgyMCPServer // servers not already in the router
	MCPDeduped       []string       // server names skipped because the router has them
	Skills           []string       // carried over
	Rules            []string       // carried over
	Mode             string         // mapped mode, or "" if unmappable
	Unmapped         []string       // agy settings with no Gravity equivalent, reported not dropped
}

// agyModeMap maps agy permission modes to Gravity's (§12.2). An unmapped mode is
// reported, not guessed.
var agyModeMap = map[string]string{
	"default":      "ask",
	"auto":         "auto",
	"accept-edits": "accept-edits",
	"yolo":         "auto",
	"plan":         "plan",
}

// MigrateAgy maps agy settings to a Gravity migration report (CFG-6). routerKeys
// are the MCP identifiers (command or URL) already registered with the router, so
// a server agy and the router share is deduplicated rather than added twice.
func MigrateAgy(a AgySettings, routerKeys map[string]bool) MigrationReport {
	r := MigrationReport{
		InstructionFiles: append([]string{}, a.InstructionFiles...),
		Skills:           append([]string{}, a.Skills...),
		Rules:            append([]string{}, a.Rules...),
	}

	for _, s := range a.MCP {
		key := s.Command
		if key == "" {
			key = s.URL
		}
		if routerKeys[key] {
			r.MCPDeduped = append(r.MCPDeduped, s.Name)
			continue
		}
		r.MCPAdded = append(r.MCPAdded, s)
	}

	if a.Mode != "" {
		if m, ok := agyModeMap[a.Mode]; ok {
			r.Mode = m
		} else {
			r.Unmapped = append(r.Unmapped, "mode="+a.Mode)
		}
	}

	for k := range a.Extra {
		r.Unmapped = append(r.Unmapped, k)
	}
	sort.Strings(r.Unmapped)
	return r
}
