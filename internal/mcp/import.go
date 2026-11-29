package mcp

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/fledgeling-co/gravity/internal/redact"
)

// Dry-run / `--apply` MCP server importer from Claude Desktop, Claude Code,
// agy, and Codex CLI (MCP-2). Deduplicates against existing Gravity servers and
// across sources, and NEVER copies raw secrets into Gravity's mcp.json (SEC-1).

// ImportSource names a supported external coding harness.
type ImportSource string

const (
	ImportClaudeDesktop ImportSource = "claude-desktop"
	ImportClaudeCode    ImportSource = "claude-code"
	ImportAgy           ImportSource = "agy"
	ImportCodex         ImportSource = "codex"
)

// AllImportSources returns every supported import source in deterministic order.
func AllImportSources() []ImportSource {
	return []ImportSource{
		ImportClaudeDesktop,
		ImportClaudeCode,
		ImportAgy,
		ImportCodex,
	}
}

// ParseImportSource parses an optional source name ("", "all", or one of the
// four supported harnesses).
func ParseImportSource(raw string) ([]ImportSource, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "all":
		return AllImportSources(), nil
	case string(ImportClaudeDesktop):
		return []ImportSource{ImportClaudeDesktop}, nil
	case string(ImportClaudeCode):
		return []ImportSource{ImportClaudeCode}, nil
	case string(ImportAgy):
		return []ImportSource{ImportAgy}, nil
	case string(ImportCodex):
		return []ImportSource{ImportCodex}, nil
	default:
		return nil, fmt.Errorf("unknown import source %q (use claude-desktop, claude-code, agy, codex, or all)", raw)
	}
}

// ImportedServer is one sanitized candidate ready to add to Gravity's mcp.json.
type ImportedServer struct {
	Source          ImportSource
	SourceFile      string
	Config          ServerConfig
	SecretsStripped []string
}

// SkippedImport explains why a discovered server was not queued for addition.
type SkippedImport struct {
	Source ImportSource
	Name   string
	Reason string
}

// ImportPlan is the read-only dry-run plan produced by PlanImport.
type ImportPlan struct {
	ToAdd        []ImportedServer
	Deduped      []SkippedImport
	Skipped      []SkippedImport
	Warnings     []string
	ScannedFiles []string
}

// PlanImport scans the selected harnesses under home (and xdgConfigHome when
// non-empty), deduplicates against existing, scrubs raw secrets, and returns a
// dry-run plan without modifying disk (MCP-2).
func PlanImport(sources []ImportSource, home, xdgConfigHome string, existing *Config) (ImportPlan, error) {
	if len(sources) == 0 {
		sources = AllImportSources()
	}
	var plan ImportPlan
	if home == "" {
		return plan, nil
	}

	knownNames := map[string]string{}
	knownTargets := map[string]string{}
	if existing != nil {
		for _, s := range existing.Servers {
			knownNames[s.Name] = s.Name
			if k := dedupTargetKey(s); k != "" {
				knownTargets[k] = s.Name
			}
		}
	}

	for _, src := range sources {
		candidates, files, warnings := discoverSourceServers(src, home, xdgConfigHome)
		plan.ScannedFiles = append(plan.ScannedFiles, files...)
		plan.Warnings = append(plan.Warnings, warnings...)
		for _, cand := range candidates {
			s := cand.cfg
			s.Scope = ScopeUser

			if prev, dup := knownNames[s.Name]; dup {
				plan.Deduped = append(plan.Deduped, SkippedImport{
					Source: src, Name: s.Name,
					Reason: fmt.Sprintf("already configured as %q", prev),
				})
				continue
			}
			if tk := dedupTargetKey(s); tk != "" {
				if prev, dup := knownTargets[tk]; dup {
					plan.Deduped = append(plan.Deduped, SkippedImport{
						Source: src, Name: s.Name,
						Reason: fmt.Sprintf("same target as existing server %q", prev),
					})
					continue
				}
			}

			sanitized, stripped, err := sanitizeImportedServer(s)
			if err != nil {
				plan.Skipped = append(plan.Skipped, SkippedImport{
					Source: src, Name: s.Name,
					Reason: err.Error(),
				})
				continue
			}
			if err := ValidateServerConfig(sanitized); err != nil {
				plan.Skipped = append(plan.Skipped, SkippedImport{
					Source: src, Name: s.Name,
					Reason: err.Error(),
				})
				continue
			}
			knownNames[sanitized.Name] = sanitized.Name
			if tk := dedupTargetKey(sanitized); tk != "" {
				knownTargets[tk] = sanitized.Name
			}
			plan.ToAdd = append(plan.ToAdd, ImportedServer{
				Source:          src,
				SourceFile:      cand.file,
				Config:          sanitized,
				SecretsStripped: stripped,
			})
		}
	}
	return plan, nil
}

// ApplyImport writes all planned servers into cfg and persists to savePath
// (`0600`), re-running full SEC-1 validation via AddServer + Save (MCP-2).
func ApplyImport(plan ImportPlan, cfg *Config, savePath string) (int, error) {
	if cfg == nil {
		cfg = &Config{}
	}
	added := 0
	for _, item := range plan.ToAdd {
		if err := cfg.AddServer(item.Config); err != nil {
			return added, fmt.Errorf("import %q: %w", item.Config.Name, err)
		}
		added++
	}
	if added == 0 {
		return 0, nil
	}
	if err := cfg.Save(savePath); err != nil {
		return added, err
	}
	return added, nil
}

type rawCandidate struct {
	file string
	cfg  ServerConfig
}

func discoverSourceServers(src ImportSource, home, xdgConfigHome string) (out []rawCandidate, scanned []string, warnings []string) {
	switch src {
	case ImportClaudeDesktop:
		paths := claudeDesktopPaths(home, xdgConfigHome)
		return readJSONSourceFiles(paths)
	case ImportClaudeCode:
		paths := []string{
			filepath.Join(home, ".claude.json"),
			filepath.Join(home, ".claude", "settings.json"),
		}
		return readJSONSourceFiles(paths)
	case ImportAgy:
		paths := []string{
			filepath.Join(home, ".gemini", "config", "mcp_config.json"),
			filepath.Join(home, ".gemini", "antigravity-cli", "settings.json"),
			filepath.Join(home, ".gemini", "settings.json"),
		}
		return readJSONSourceFiles(paths)
	case ImportCodex:
		var all []rawCandidate
		tomlPath := filepath.Join(home, ".codex", "config.toml")
		if data, err := os.ReadFile(tomlPath); err == nil {
			scanned = append(scanned, tomlPath)
			servers, perr := parseCodexTOML(data)
			if perr != nil {
				warnings = append(warnings, fmt.Sprintf("%s: %v", tomlPath, perr))
			} else {
				for _, s := range servers {
					all = append(all, rawCandidate{file: tomlPath, cfg: s})
				}
			}
		}
		jsonPath := filepath.Join(home, ".codex", "mcp.json")
		jc, js, jw := readJSONSourceFiles([]string{jsonPath})
		all = append(all, jc...)
		scanned = append(scanned, js...)
		warnings = append(warnings, jw...)
		return all, scanned, warnings
	}
	return nil, nil, nil
}

func claudeDesktopPaths(home, xdgConfigHome string) []string {
	var paths []string
	if runtime.GOOS == "darwin" {
		paths = append(paths, filepath.Join(home, "Library", "Application Support", "Claude", "claude_desktop_config.json"))
	}
	if xdgConfigHome != "" {
		paths = append(paths, filepath.Join(xdgConfigHome, "Claude", "claude_desktop_config.json"))
	}
	paths = append(paths, filepath.Join(home, ".config", "Claude", "claude_desktop_config.json"))
	return paths
}

func readJSONSourceFiles(paths []string) (out []rawCandidate, scanned []string, warnings []string) {
	seenPath := map[string]bool{}
	for _, p := range paths {
		clean := filepath.Clean(p)
		if seenPath[clean] {
			continue
		}
		seenPath[clean] = true
		data, err := os.ReadFile(clean)
		if err != nil {
			continue
		}
		scanned = append(scanned, clean)
		servers, err := ParseMCPConfigJSON(data)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("%s: could not parse JSON: %v", clean, err))
			continue
		}
		for _, s := range servers {
			out = append(out, rawCandidate{file: clean, cfg: s})
		}
	}
	return out, scanned, warnings
}

// DedupTargetKey returns a canonical deduplication key for s's transport target
// (exact (command, args) tuple for stdio; normalized lowercase URL for http).
func DedupTargetKey(s ServerConfig) string {
	return dedupTargetKey(s)
}

func dedupTargetKey(s ServerConfig) string {
	switch s.Transport {
	case HTTP:
		u := strings.TrimRight(strings.TrimSpace(s.URL), "/")
		if u == "" {
			return ""
		}
		return "http:" + strings.ToLower(u)
	case Stdio:
		cmd := strings.TrimSpace(s.Command)
		if cmd == "" {
			return ""
		}
		parts := append([]string{cmd}, s.Args...)
		raw, _ := json.Marshal(parts)
		return "stdio:" + string(raw)
	default:
		return ""
	}
}

// sanitizeImportedServer enforces SEC-1 before anything enters Gravity's
// mcp.json: literal header values and secret-bearing env entries are NEVER
// copied, and URLs/args carrying raw secrets are refused.
func sanitizeImportedServer(s ServerConfig) (ServerConfig, []string, error) {
	var stripped []string

	if s.Transport == HTTP && s.URL != "" {
		if redact.Matches(s.URL) {
			return ServerConfig{}, nil, fmt.Errorf("URL appears to contain a raw secret; refusing to copy")
		}
	}
	for _, a := range s.Args {
		if redact.Matches(a) {
			return ServerConfig{}, nil, fmt.Errorf("command arguments appear to contain a raw secret; refusing to copy")
		}
	}

	if len(s.Headers) > 0 {
		cleanHeaders := map[string]string{}
		keys := make([]string, 0, len(s.Headers))
		for k := range s.Headers {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := s.Headers[k]
			if ValidateHeaderName(k) == nil && ValidateHeaderValue(k, v) == nil {
				cleanHeaders[k] = v
			} else {
				stripped = append(stripped, fmt.Sprintf("header %s omitted (literal value not copied; configure ${ENV_VAR} or keyring:<entry>)", k))
			}
		}
		if len(cleanHeaders) == 0 {
			s.Headers = nil
		} else {
			s.Headers = cleanHeaders
		}
	}

	if len(s.Env) > 0 {
		cleanEnv := map[string]string{}
		keys := make([]string, 0, len(s.Env))
		for k := range s.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := s.Env[k]
			if !IsSecretRef(v) && (redact.Matches(v) || LooksLikeSecretEnvKey(k)) {
				stripped = append(stripped, fmt.Sprintf("env %s omitted (secret value not copied; set in shell or keyring:<entry>)", k))
				continue
			}
			cleanEnv[k] = v
		}
		if len(cleanEnv) == 0 {
			s.Env = nil
		} else {
			s.Env = cleanEnv
		}
	}

	return s, stripped, nil
}

// LooksLikeSecretEnvKey reports whether an environment variable name indicates
// a credential/secret key without false-positiving on benign path variables
// such as PATH, PYTHONPATH, or GOPATH.
func LooksLikeSecretEnvKey(key string) bool {
	upper := strings.ToUpper(key)
	for _, kw := range []string{
		"TOKEN", "SECRET", "PASSWORD", "PASSWD", "API_KEY", "APIKEY",
		"ACCESS_KEY", "PRIVATE_KEY", "CREDENTIAL", "AUTH", "BEARER", "COOKIE",
	} {
		if strings.Contains(upper, kw) {
			return true
		}
	}
	for _, part := range strings.FieldsFunc(upper, func(r rune) bool {
		return r == '_' || r == '-' || r == '.'
	}) {
		if part == "PAT" || part == "KEY" {
			return true
		}
	}
	return false
}

// ParseCodexTOML parses `[mcp_servers.<name>]` sections (including nested
// `.env`, `.http_headers`, `.headers`, and `.env_http_headers` tables,
// multi-line arrays, inline tables, `enabled`/`disabled`, and
// `bearer_token_env_var`) from Codex CLI's `config.toml`.
func ParseCodexTOML(data []byte) ([]ServerConfig, error) {
	return parseCodexTOML(data)
}

// parseCodexTOML parses `[mcp_servers.<name>]` sections (including nested
// `.env`, `.http_headers`, and `.env_http_headers` tables and inline arrays /
// tables) from Codex CLI's `~/.codex/config.toml` without adding an external
// TOML dependency.
func parseCodexTOML(data []byte) ([]ServerConfig, error) {
	lines := strings.Split(string(data), "\n")
	servers := map[string]*ServerConfig{}
	order := []string{}
	ensure := func(name string) *ServerConfig {
		if s, ok := servers[name]; ok {
			return s
		}
		s := &ServerConfig{Name: name}
		servers[name] = s
		order = append(order, name)
		return s
	}

	sectionServer := ""
	sectionSub := "" // "", "env", "http_headers", "env_http_headers"

	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(stripTOMLComment(lines[i]))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") && !strings.HasPrefix(line, "[[") {
			header := strings.TrimSpace(line[1 : len(line)-1])
			sectionServer, sectionSub = parseCodexSectionHeader(header)
			if sectionServer != "" {
				ensure(sectionServer)
			}
			continue
		}
		if sectionServer == "" {
			continue
		}
		// Join multi-line brackets (e.g. multi-line args = [ ... ]).
		for bracketDelta(line) > 0 && i+1 < len(lines) {
			i++
			next := strings.TrimSpace(stripTOMLComment(lines[i]))
			if next != "" {
				line += " " + next
			}
		}
		k, v, ok := splitTOMLKeyVal(line)
		if !ok {
			continue
		}
		srv := ensure(sectionServer)
		switch sectionSub {
		case "env":
			if srv.Env == nil {
				srv.Env = map[string]string{}
			}
			srv.Env[k] = unquoteTOMLString(v)
		case "http_headers", "headers":
			if srv.Headers == nil {
				srv.Headers = map[string]string{}
			}
			srv.Headers[k] = unquoteTOMLString(v)
		case "env_http_headers":
			if srv.Headers == nil {
				srv.Headers = map[string]string{}
			}
			envName := strings.TrimSpace(unquoteTOMLString(v))
			if envName != "" {
				srv.Headers[k] = "${" + envName + "}"
			}
		case "":
			switch k {
			case "command":
				srv.Command = unquoteTOMLString(v)
				srv.Transport = Stdio
			case "url":
				srv.URL = unquoteTOMLString(v)
				srv.Transport = HTTP
			case "args":
				srv.Args = parseTOMLStringArray(v)
			case "enabled":
				if strings.TrimSpace(v) == "false" {
					srv.Disabled = true
				}
			case "disabled":
				if strings.TrimSpace(v) == "true" {
					srv.Disabled = true
				}
			case "bearer_token_env_var":
				envName := strings.TrimSpace(unquoteTOMLString(v))
				if envName != "" {
					if srv.Headers == nil {
						srv.Headers = map[string]string{}
					}
					srv.Headers["Authorization"] = "Bearer ${" + envName + "}"
				}
			case "env":
				for ek, ev := range parseTOMLInlineTable(v) {
					if srv.Env == nil {
						srv.Env = map[string]string{}
					}
					srv.Env[ek] = ev
				}
			case "http_headers":
				for hk, hv := range parseTOMLInlineTable(v) {
					if srv.Headers == nil {
						srv.Headers = map[string]string{}
					}
					srv.Headers[hk] = hv
				}
			case "env_http_headers":
				for hk, envName := range parseTOMLInlineTable(v) {
					if envName == "" {
						continue
					}
					if srv.Headers == nil {
						srv.Headers = map[string]string{}
					}
					srv.Headers[hk] = "${" + envName + "}"
				}
			}
		}
	}

	sort.Strings(order)
	out := make([]ServerConfig, 0, len(order))
	for _, name := range order {
		s := normalizeParsedServer(*servers[name])
		if s.Command != "" || s.URL != "" {
			out = append(out, s)
		}
	}
	return out, nil
}

func parseCodexSectionHeader(header string) (serverName, sub string) {
	parts := splitTOMLPath(header)
	if len(parts) < 2 || parts[0] != "mcp_servers" {
		return "", ""
	}
	serverName = parts[1]
	if len(parts) >= 3 {
		sub = parts[2]
	}
	return serverName, sub
}

func splitTOMLPath(s string) []string {
	var parts []string
	var cur strings.Builder
	inQuote := byte(0)
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inQuote != 0 {
			if escaped {
				cur.WriteByte(c)
				escaped = false
				continue
			}
			if c == '\\' && inQuote == '"' {
				escaped = true
				continue
			}
			if c == inQuote {
				inQuote = 0
				continue
			}
			cur.WriteByte(c)
			continue
		}
		if c == '"' || c == '\'' {
			inQuote = c
			continue
		}
		if c == '.' {
			parts = append(parts, strings.TrimSpace(cur.String()))
			cur.Reset()
			continue
		}
		cur.WriteByte(c)
	}
	if cur.Len() > 0 {
		parts = append(parts, strings.TrimSpace(cur.String()))
	}
	return parts
}

func stripTOMLComment(line string) string {
	inQuote := byte(0)
	escaped := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if inQuote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' && inQuote == '"' {
				escaped = true
				continue
			}
			if c == inQuote {
				inQuote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			inQuote = c
			continue
		}
		if c == '#' {
			return line[:i]
		}
	}
	return line
}

func bracketDelta(line string) int {
	delta := 0
	inQuote := byte(0)
	escaped := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if inQuote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' && inQuote == '"' {
				escaped = true
				continue
			}
			if c == inQuote {
				inQuote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			inQuote = c
			continue
		}
		switch c {
		case '[', '{':
			delta++
		case ']', '}':
			delta--
		}
	}
	return delta
}

func splitTOMLKeyVal(line string) (string, string, bool) {
	inQuote := byte(0)
	escaped := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if inQuote != 0 {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' && inQuote == '"' {
				escaped = true
				continue
			}
			if c == inQuote {
				inQuote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			inQuote = c
			continue
		}
		if c == '=' {
			return unquoteTOMLString(strings.TrimSpace(line[:i])), strings.TrimSpace(line[i+1:]), true
		}
	}
	return "", "", false
}

func unquoteTOMLString(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		var out string
		if json.Unmarshal([]byte(s), &out) == nil {
			return out
		}
		return s[1 : len(s)-1]
	}
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return s[1 : len(s)-1]
	}
	return s
}

func parseTOMLStringArray(s string) []string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "[") || !strings.HasSuffix(s, "]") {
		return nil
	}
	inner := strings.TrimSpace(s[1 : len(s)-1])
	if inner == "" {
		return nil
	}
	var out []string
	for _, tok := range splitTOMLComma(inner) {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		out = append(out, unquoteTOMLString(tok))
	}
	return out
}

func parseTOMLInlineTable(s string) map[string]string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "{") || !strings.HasSuffix(s, "}") {
		return nil
	}
	inner := strings.TrimSpace(s[1 : len(s)-1])
	if inner == "" {
		return nil
	}
	out := map[string]string{}
	for _, pair := range splitTOMLComma(inner) {
		if k, v, ok := splitTOMLKeyVal(strings.TrimSpace(pair)); ok && k != "" {
			out[k] = unquoteTOMLString(v)
		}
	}
	return out
}

func splitTOMLComma(s string) []string {
	var parts []string
	var cur strings.Builder
	inQuote := byte(0)
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inQuote != 0 {
			cur.WriteByte(c)
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' && inQuote == '"' {
				escaped = true
				continue
			}
			if c == inQuote {
				inQuote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			inQuote = c
			cur.WriteByte(c)
			continue
		}
		if c == ',' {
			parts = append(parts, cur.String())
			cur.Reset()
			continue
		}
		cur.WriteByte(c)
	}
	if cur.Len() > 0 {
		parts = append(parts, cur.String())
	}
	return parts
}
