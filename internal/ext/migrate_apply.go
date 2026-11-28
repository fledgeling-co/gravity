package ext

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/fledgeling-co/gravity/internal/mcp"
	"github.com/fledgeling-co/gravity/internal/redact"
)

// Harness migration engine (EXT-13): `gty migrate <agy|claude|codex>
// [--scope repo|user] [--apply]`. Dry-run computes an exact migration plan
// without touching disk; `--apply` executes instruction file, skill, and
// deduplicated MCP server migrations with automatic timestamped `.bak` backups
// and zero secret copying (SEC-1, SEC-2).

// MigrateAction describes one planned or applied migration step.
type MigrateAction struct {
	Kind       string // "instruction", "skill", "mcp"
	Operation  string // "create", "update", "dedupe", "skip"
	Source     string
	Dest       string
	WillBackup bool
	Detail     string
}

// MigratePlan is the complete dry-run or applied migration report.
type MigratePlan struct {
	Source         string
	Scope          string
	Applied        bool
	Actions        []MigrateAction
	Instructions   []string
	Skills         []string
	MCPAdded       []mcp.ServerConfig
	MCPDeduped     []string
	Backups        []string
	SecretsSkipped []string
}

// Format renders a concise, deterministic human-readable plan or applied summary.
func (p MigratePlan) Format() string {
	var b strings.Builder
	mode := "dry-run plan (pass --apply to write changes)"
	if p.Applied {
		mode = "applied"
	}
	fmt.Fprintf(&b, "migrate %s (%s scope) — %s\n", p.Source, p.Scope, mode)
	if len(p.Actions) == 0 {
		b.WriteString("nothing found to migrate\n")
		return b.String()
	}
	for _, a := range p.Actions {
		backupNote := ""
		if a.WillBackup {
			if p.Applied {
				backupNote = " [backed up]"
			} else {
				backupNote = " [will backup]"
			}
		}
		detail := ""
		if a.Detail != "" {
			detail = " — " + a.Detail
		}
		fmt.Fprintf(&b, "  [%s] %s: %s -> %s%s%s\n", a.Operation, a.Kind, a.Source, a.Dest, backupNote, detail)
	}
	fmt.Fprintf(&b, "summary: instructions=%d skills=%d mcp_added=%d mcp_deduped=%d backups=%d secrets_skipped=%d\n",
		len(p.Instructions), len(p.Skills), len(p.MCPAdded), len(p.MCPDeduped), len(p.Backups), len(p.SecretsSkipped))
	if len(p.SecretsSkipped) > 0 {
		fmt.Fprintf(&b, "secrets skipped/redacted (never copied): %s\n", strings.Join(p.SecretsSkipped, ", "))
	}
	return b.String()
}

// MigrateApply plans (apply=false) or applies (apply=true) migration from
// source ("agy", "claude", or "codex") into Gravity for scope ("user" or "repo").
// Existing destination files are backed up with timestamped `.bak.<ts>` files
// before overwriting, and secret files or literal credentials are never copied.
func MigrateApply(source, scope, cwd, home string, apply bool) (MigratePlan, error) {
	return migrateApplyAt(source, scope, cwd, home, apply, time.Now().UTC())
}

func migrateApplyAt(source, scope, cwd, home string, apply bool, now time.Time) (MigratePlan, error) {
	src := strings.ToLower(strings.TrimSpace(source))
	switch src {
	case "agy", "claude", "codex":
	default:
		return MigratePlan{}, fmt.Errorf("unsupported migration source %q (use agy, claude, or codex)", source)
	}

	sc := strings.ToLower(strings.TrimSpace(scope))
	if sc == "" {
		sc = "user"
	}
	switch sc {
	case "user":
		if strings.TrimSpace(home) == "" {
			return MigratePlan{}, fmt.Errorf("user scope migration requires a home directory")
		}
	case "repo":
		if strings.TrimSpace(cwd) == "" {
			return MigratePlan{}, fmt.Errorf("repo scope migration requires a working directory")
		}
	default:
		return MigratePlan{}, fmt.Errorf("unsupported migration scope %q (use user or repo)", scope)
	}

	plan := MigratePlan{
		Source:  src,
		Scope:   sc,
		Applied: apply,
	}

	var destInstr, destSkillsDir, destMCP string
	var dirPerm, filePerm os.FileMode
	if sc == "user" {
		gRoot := filepath.Join(home, ".config", "gravity")
		destInstr = filepath.Join(gRoot, "GEMINI.md")
		destSkillsDir = filepath.Join(gRoot, "skills")
		destMCP = filepath.Join(gRoot, "mcp.json")
		dirPerm, filePerm = 0o700, 0o600
	} else {
		destInstr = filepath.Join(cwd, "GEMINI.md")
		destSkillsDir = filepath.Join(cwd, ".agents", "skills")
		destMCP = filepath.Join(cwd, ".gravity", "mcp.json")
		dirPerm, filePerm = 0o755, 0o644
	}

	srcInstrFiles, srcSkillDirs, srcMCPFiles := sourceLocations(src, sc, cwd, home)

	repoBoundary := ""
	if sc == "repo" {
		repoBoundary = cwd
	}

	// 1. Instruction files
	if err := migrateInstructions(&plan, srcInstrFiles, destInstr, repoBoundary, dirPerm, filePerm, apply, now); err != nil {
		return plan, err
	}

	// 2. Skills
	if err := migrateSkills(&plan, srcSkillDirs, destSkillsDir, repoBoundary, dirPerm, filePerm, apply, now); err != nil {
		return plan, err
	}

	// 3. Deduplicated MCP servers (zero secret copying)
	if err := migrateMCP(&plan, srcMCPFiles, destMCP, repoBoundary, apply, now); err != nil {
		return plan, err
	}

	sort.Strings(plan.SecretsSkipped)
	return plan, nil
}

func sourceLocations(source, scope, cwd, home string) (instrFiles, skillDirs, mcpFiles []string) {
	switch source {
	case "agy":
		if scope == "user" {
			gem := filepath.Join(home, ".gemini")
			instrFiles = []string{filepath.Join(gem, "GEMINI.md")}
			skillDirs = []string{
				filepath.Join(gem, "antigravity-cli", "skills"),
				filepath.Join(gem, "skills"),
			}
			mcpFiles = []string{
				filepath.Join(gem, "config", "mcp_config.json"),
				filepath.Join(gem, "antigravity-cli", "settings.json"),
				filepath.Join(gem, "settings.json"),
			}
		} else {
			gem := filepath.Join(cwd, ".gemini")
			instrFiles = []string{filepath.Join(gem, "GEMINI.md")}
			skillDirs = []string{filepath.Join(gem, "skills")}
			mcpFiles = []string{
				filepath.Join(gem, "mcp_config.json"),
				filepath.Join(gem, "settings.json"),
			}
		}
	case "claude":
		if scope == "user" {
			cl := filepath.Join(home, ".claude")
			instrFiles = []string{filepath.Join(cl, "CLAUDE.md")}
			skillDirs = []string{filepath.Join(cl, "skills")}
			mcpFiles = []string{
				filepath.Join(home, ".claude.json"),
				filepath.Join(cl, "settings.json"),
			}
		} else {
			cl := filepath.Join(cwd, ".claude")
			instrFiles = []string{
				filepath.Join(cwd, "CLAUDE.md"),
				filepath.Join(cl, "CLAUDE.md"),
			}
			skillDirs = []string{filepath.Join(cl, "skills")}
			mcpFiles = []string{
				filepath.Join(cwd, ".mcp.json"),
				filepath.Join(cl, "settings.json"),
			}
		}
	case "codex":
		if scope == "user" {
			cx := filepath.Join(home, ".codex")
			instrFiles = []string{
				filepath.Join(cx, "AGENTS.md"),
				filepath.Join(cx, "instructions.md"),
			}
			skillDirs = []string{
				filepath.Join(cx, "skills"),
				filepath.Join(home, ".agents", "skills"),
			}
			mcpFiles = []string{
				filepath.Join(cx, "config.toml"),
				filepath.Join(cx, "mcp.json"),
			}
		} else {
			cx := filepath.Join(cwd, ".codex")
			instrFiles = []string{
				filepath.Join(cwd, "AGENTS.md"),
				filepath.Join(cx, "AGENTS.md"),
			}
			skillDirs = []string{filepath.Join(cx, "skills")}
			mcpFiles = []string{
				filepath.Join(cx, "config.toml"),
				filepath.Join(cx, "mcp.json"),
			}
		}
	}
	return instrFiles, skillDirs, mcpFiles
}

func migrateInstructions(plan *MigratePlan, srcFiles []string, dest, boundary string, dirPerm, filePerm os.FileMode, apply bool, now time.Time) error {
	destClean := filepath.Clean(dest)
	boundaryReal := evalPathReal(boundary)
	var parts []string
	var usedSources []string
	for _, src := range srcFiles {
		srcClean := filepath.Clean(src)
		if srcClean == destClean {
			continue
		}
		if isSecretFilename(filepath.Base(srcClean)) {
			plan.SecretsSkipped = append(plan.SecretsSkipped, filepath.Base(srcClean))
			continue
		}
		fi, err := os.Lstat(srcClean)
		if err != nil {
			continue
		}
		real, err := filepath.EvalSymlinks(srcClean)
		if err != nil {
			continue
		}
		// Unconditionally verify resolved real path stays inside boundary in repo
		// scope (catching both symlinked leaf files and symlinked parent dirs).
		if boundaryReal != "" {
			if !pathWithin(boundaryReal, real) {
				continue
			}
		} else if fi.Mode()&os.ModeSymlink != 0 {
			parentReal := evalPathReal(filepath.Dir(srcClean))
			if !pathWithin(parentReal, real) {
				continue
			}
		}
		rfi, err := os.Stat(real)
		if err != nil || rfi.IsDir() {
			continue
		}
		raw, err := os.ReadFile(real)
		if err != nil {
			return fmt.Errorf("read instruction file %s: %w", srcClean, err)
		}
		text := string(raw)
		if redact.Matches(text) {
			text = redact.Redact(text)
			plan.SecretsSkipped = append(plan.SecretsSkipped, filepath.Base(srcClean)+":secret-redacted")
		}
		usedSources = append(usedSources, srcClean)
		parts = append(parts, strings.TrimRight(text, "\n"))
	}
	if len(parts) == 0 {
		return nil
	}

	merged := strings.Join(parts, "\n\n") + "\n"
	exists := fileExists(destClean)
	op := "create"
	if exists {
		op = "update"
	}
	plan.Instructions = append(plan.Instructions, usedSources...)
	plan.Actions = append(plan.Actions, MigrateAction{
		Kind:       "instruction",
		Operation:  op,
		Source:     strings.Join(usedSources, ", "),
		Dest:       destClean,
		WillBackup: exists,
		Detail:     fmt.Sprintf("%d byte(s)", len(merged)),
	})

	if !apply {
		return nil
	}
	if exists {
		bak, err := backupFile(destClean, now, filePerm)
		if err != nil {
			return err
		}
		plan.Backups = append(plan.Backups, bak)
	}
	return writeFileAtomic(destClean, []byte(merged), dirPerm, filePerm)
}

func migrateSkills(plan *MigratePlan, srcDirs []string, destRoot, boundary string, dirPerm, filePerm os.FileMode, apply bool, now time.Time) error {
	destRootClean := filepath.Clean(destRoot)
	seenSkill := map[string]bool{}

	boundaryReal := boundary
	if boundary != "" {
		if br, err := filepath.EvalSymlinks(boundary); err == nil {
			boundaryReal = br
		}
	}

	for _, dir := range srcDirs {
		dirClean := filepath.Clean(dir)
		if dirClean == destRootClean {
			continue
		}
		ents, err := os.ReadDir(dirClean)
		if err != nil {
			continue
		}
		for _, e := range ents {
			name := e.Name()
			if seenSkill[name] || !validSkillName(name) {
				continue
			}
			skillSrc := filepath.Join(dirClean, name)
			// In repo scope, refuse top-level skill symlinks escaping the repository.
			if boundaryReal != "" {
				if real, rerr := filepath.EvalSymlinks(skillSrc); rerr != nil || !pathWithin(boundaryReal, real) {
					continue
				}
			}
			// Resolve symlink if skill entry is a symlink; skip broken or non-dir.
			fi, err := os.Stat(skillSrc)
			if err != nil || !fi.IsDir() {
				continue
			}
			mdPath := filepath.Join(skillSrc, "SKILL.md")
			if mfi, err := os.Stat(mdPath); err != nil || mfi.IsDir() {
				continue
			}

			seenSkill[name] = true
			skillDest := filepath.Join(destRootClean, name)
			if !pathWithin(destRootClean, skillDest) {
				continue
			}
			exists := fileExists(filepath.Join(skillDest, "SKILL.md"))
			op := "create"
			if exists {
				op = "update"
			}
			plan.Skills = append(plan.Skills, name)
			plan.Actions = append(plan.Actions, MigrateAction{
				Kind:       "skill",
				Operation:  op,
				Source:     skillSrc,
				Dest:       skillDest,
				WillBackup: exists,
			})

			// Always inspect files (even on dry-run) so secret skips are reported accurately.
			if err := copySkillDir(plan, name, skillSrc, skillDest, dirPerm, filePerm, apply, now); err != nil {
				return err
			}
		}
	}
	sort.Strings(plan.Skills)
	return nil
}

func copySkillDir(plan *MigratePlan, skillName, srcDir, destDir string, dirPerm, filePerm os.FileMode, apply bool, now time.Time) error {
	srcReal := srcDir
	if r, err := filepath.EvalSymlinks(srcDir); err == nil {
		srcReal = r
	}
	return filepath.WalkDir(srcReal, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, err := filepath.Rel(srcReal, path)
		if err != nil || rel == "." {
			return nil
		}
		if d.Name() == ".git" && d.IsDir() {
			return filepath.SkipDir
		}
		// Never follow symlinks escaping the skill directory, and skip symlinks
		// that resolve to directories (avoiding WalkDir read-of-directory errors).
		if d.Type()&os.ModeSymlink != 0 {
			target, rerr := filepath.EvalSymlinks(path)
			if rerr != nil || !pathWithin(srcReal, target) {
				return nil
			}
			if tfi, serr := os.Stat(target); serr != nil || tfi.IsDir() {
				return nil
			}
		}
		if d.IsDir() {
			return nil
		}
		if isSecretFilename(d.Name()) {
			plan.SecretsSkipped = append(plan.SecretsSkipped, fmt.Sprintf("skill:%s/%s", skillName, filepath.ToSlash(rel)))
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read skill file %s: %w", path, err)
		}
		if redact.Matches(string(data)) {
			data = []byte(redact.Redact(string(data)))
			plan.SecretsSkipped = append(plan.SecretsSkipped, fmt.Sprintf("skill:%s/%s:secret-redacted", skillName, filepath.ToSlash(rel)))
		}
		if !apply {
			return nil
		}
		targetPath := filepath.Join(destDir, rel)
		if !pathWithin(destDir, targetPath) {
			return fmt.Errorf("skill path %q escapes destination", rel)
		}
		if fileExists(targetPath) {
			bak, err := backupFile(targetPath, now, filePerm)
			if err != nil {
				return err
			}
			plan.Backups = append(plan.Backups, bak)
		}
		return writeFileAtomic(targetPath, data, dirPerm, filePerm)
	})
}

func migrateMCP(plan *MigratePlan, srcFiles []string, destMCP, boundary string, apply bool, now time.Time) error {
	existingCfg, err := mcp.LoadConfig(destMCP)
	if err != nil {
		return fmt.Errorf("load existing MCP config %s: %w", destMCP, err)
	}
	seenName := map[string]bool{}
	seenEndpoint := map[string]bool{}
	for _, s := range existingCfg.Servers {
		seenName[s.Name] = true
		for _, k := range serverDedupKeys(s) {
			seenEndpoint[k] = true
		}
	}

	boundaryReal := evalPathReal(boundary)
	var candidates []mcp.ServerConfig
	for _, path := range srcFiles {
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			continue
		}
		if boundaryReal != "" && !pathWithin(boundaryReal, real) {
			continue
		}
		fi, err := os.Stat(real)
		if err != nil || fi.IsDir() {
			continue
		}
		var parsed []mcp.ServerConfig
		var perr error
		if strings.HasSuffix(strings.ToLower(path), ".toml") {
			parsed, perr = parseCodexTOMLMCP(real, plan)
		} else {
			parsed, perr = parseJSONMCPFile(real, plan)
		}
		if perr != nil {
			continue
		}
		candidates = append(candidates, parsed...)
	}

	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].Name < candidates[j].Name })

	destExists := fileExists(destMCP)
	for _, srv := range candidates {
		dup := seenName[srv.Name]
		if !dup {
			for _, k := range serverDedupKeys(srv) {
				if seenEndpoint[k] {
					dup = true
					break
				}
			}
		}
		if dup {
			plan.MCPDeduped = append(plan.MCPDeduped, srv.Name)
			plan.Actions = append(plan.Actions, MigrateAction{
				Kind:      "mcp",
				Operation: "dedupe",
				Source:    srv.Name,
				Dest:      destMCP,
				Detail:    "already configured",
			})
			continue
		}
		seenName[srv.Name] = true
		for _, k := range serverDedupKeys(srv) {
			seenEndpoint[k] = true
		}
		plan.MCPAdded = append(plan.MCPAdded, srv)
		op := "create"
		if destExists {
			op = "update"
		}
		plan.Actions = append(plan.Actions, MigrateAction{
			Kind:       "mcp",
			Operation:  op,
			Source:     srv.Name,
			Dest:       destMCP,
			WillBackup: destExists,
			Detail:     string(srv.Transport),
		})
	}

	if !apply || len(plan.MCPAdded) == 0 {
		return nil
	}
	if destExists {
		bak, err := backupFile(destMCP, now, 0o600)
		if err != nil {
			return err
		}
		plan.Backups = append(plan.Backups, bak)
	}
	for _, srv := range plan.MCPAdded {
		if err := existingCfg.AddServer(srv); err != nil {
			return fmt.Errorf("add migrated MCP server %q: %w", srv.Name, err)
		}
	}
	return existingCfg.Save(destMCP)
}

func serverDedupKeys(s mcp.ServerConfig) []string {
	var keys []string
	if s.Command != "" {
		// Key stdio servers by their exact (command, args) tuple so distinct
		// `npx`/`uvx` servers sharing the same launcher command are never
		// falsely deduplicated against each other.
		tuple := make([]string, 0, 1+len(s.Args))
		tuple = append(tuple, s.Command)
		tuple = append(tuple, s.Args...)
		keys = append(keys, "stdio:"+strings.Join(tuple, "\x00"))
	}
	if s.URL != "" {
		keys = append(keys, "http:"+strings.TrimRight(s.URL, "/"))
	}
	return keys
}

func evalPathReal(p string) string {
	if p == "" {
		return ""
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return filepath.Clean(p)
}

func parseJSONMCPFile(path string, plan *MigratePlan) ([]mcp.ServerConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	var out []mcp.ServerConfig

	// Format A: {"mcpServers": {"name": {...}}}
	if rawMap, ok := root["mcpServers"].(map[string]any); ok {
		names := make([]string, 0, len(rawMap))
		for n := range rawMap {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, name := range names {
			entry, ok := rawMap[name].(map[string]any)
			if !ok {
				continue
			}
			if srv, ok := buildSanitizedServer(name, entry, plan); ok {
				out = append(out, srv)
			}
		}
	}

	// Format B: {"servers": [{"name": ..., "transport": ...}]}
	if rawList, ok := root["servers"].([]any); ok {
		for _, item := range rawList {
			entry, ok := item.(map[string]any)
			if !ok {
				continue
			}
			name, _ := entry["name"].(string)
			if name == "" {
				continue
			}
			if srv, ok := buildSanitizedServer(name, entry, plan); ok {
				out = append(out, srv)
			}
		}
	}
	return out, nil
}

func buildSanitizedServer(name string, entry map[string]any, plan *MigratePlan) (mcp.ServerConfig, bool) {
	srv := mcp.ServerConfig{Name: name}
	if cmd, ok := entry["command"].(string); ok && strings.TrimSpace(cmd) != "" {
		srv.Transport = mcp.Stdio
		srv.Command = strings.TrimSpace(cmd)
		if rawArgs, ok := entry["args"].([]any); ok {
			for _, a := range rawArgs {
				s := fmt.Sprint(a)
				if redact.Matches(s) {
					s = redact.Redact(s)
					plan.SecretsSkipped = append(plan.SecretsSkipped, "mcp:"+name+".args")
				}
				srv.Args = append(srv.Args, s)
			}
		}
	} else {
		rawURL := ""
		for _, k := range []string{"url", "serverUrl", "httpUrl"} {
			if u, ok := entry[k].(string); ok && strings.TrimSpace(u) != "" {
				rawURL = strings.TrimSpace(u)
				break
			}
		}
		if rawURL == "" {
			return mcp.ServerConfig{}, false
		}
		srv.Transport = mcp.HTTP
		srv.URL = sanitizeServerURL(name, rawURL, plan)
	}

	if rawEnv, ok := entry["env"].(map[string]any); ok && len(rawEnv) > 0 {
		cleanEnv := sanitizeServerEnv(name, rawEnv, plan)
		if len(cleanEnv) > 0 {
			srv.Env = cleanEnv
		}
	}

	// Never copy literal HTTP headers carrying secrets.
	if rawHeaders, ok := entry["headers"].(map[string]any); ok {
		for k, v := range rawHeaders {
			val := fmt.Sprint(v)
			if !isSecretRef(val) && (looksLikeSecretKey(k) || redact.Matches(val)) {
				plan.SecretsSkipped = append(plan.SecretsSkipped, "mcp:"+name+".header."+k)
			}
		}
	}

	return srv, true
}

// parseCodexTOMLMCP parses `[mcp_servers.<name>]` and `[mcp_servers.<name>.env]`
// blocks from Codex's config.toml without external TOML dependencies.
func parseCodexTOMLMCP(path string, plan *MigratePlan) ([]mcp.ServerConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	type rawEntry struct {
		command string
		args    []string
		url     string
		env     map[string]any
		headers map[string]any
	}
	entries := map[string]*rawEntry{}
	get := func(name string) *rawEntry {
		if e, ok := entries[name]; ok {
			return e
		}
		e := &rawEntry{env: map[string]any{}, headers: map[string]any{}}
		entries[name] = e
		return e
	}

	var curName, curSub string
	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(stripTOMLComment(rawLine))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section := strings.TrimSpace(line[1 : len(line)-1])
			curName, curSub = "", ""
			if strings.HasPrefix(section, "mcp_servers.") {
				rest := strings.TrimPrefix(section, "mcp_servers.")
				parts := splitTOMLPath(rest)
				if len(parts) == 1 {
					curName = parts[0]
				} else if len(parts) == 2 && (parts[1] == "env" || parts[1] == "http_headers" || parts[1] == "headers") {
					curName, curSub = parts[0], parts[1]
				}
			}
			continue
		}
		if curName == "" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.Trim(strings.TrimSpace(k), `"'`)
		v = strings.TrimSpace(v)
		e := get(curName)
		switch curSub {
		case "env":
			e.env[k] = unquoteTOMLString(v)
		case "http_headers", "headers":
			e.headers[k] = unquoteTOMLString(v)
		default:
			switch k {
			case "command":
				e.command = unquoteTOMLString(v)
			case "url":
				e.url = unquoteTOMLString(v)
			case "args":
				e.args = parseTOMLStringArray(v)
			case "bearer_token_env_var":
				// Safe env-var name reference, not a secret.
			}
		}
	}

	names := make([]string, 0, len(entries))
	for n := range entries {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []mcp.ServerConfig
	for _, name := range names {
		e := entries[name]
		raw := map[string]any{
			"command": e.command,
			"url":     e.url,
			"env":     e.env,
			"headers": e.headers,
		}
		if len(e.args) > 0 {
			anyArgs := make([]any, len(e.args))
			for i, a := range e.args {
				anyArgs[i] = a
			}
			raw["args"] = anyArgs
		}
		if srv, ok := buildSanitizedServer(name, raw, plan); ok {
			out = append(out, srv)
		}
	}
	return out, nil
}

func stripTOMLComment(line string) string {
	inSingle, inDouble, esc := false, false, false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if esc {
			esc = false
			continue
		}
		if c == '\\' && inDouble {
			esc = true
			continue
		}
		if c == '\'' && !inDouble {
			inSingle = !inSingle
		} else if c == '"' && !inSingle {
			inDouble = !inDouble
		} else if c == '#' && !inSingle && !inDouble {
			return line[:i]
		}
	}
	return line
}

func splitTOMLPath(s string) []string {
	var parts []string
	var cur strings.Builder
	inQuote := byte(0)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inQuote != 0 {
			if c == inQuote {
				inQuote = 0
			} else {
				cur.WriteByte(c)
			}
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

func unquoteTOMLString(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		var u string
		if json.Unmarshal([]byte(s), &u) == nil {
			return u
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
	var out []string
	if json.Unmarshal([]byte(s), &out) == nil {
		return out
	}
	inner := strings.TrimSpace(s[1 : len(s)-1])
	if inner == "" {
		return nil
	}
	for _, part := range strings.Split(inner, ",") {
		if v := unquoteTOMLString(part); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func sanitizeServerEnv(serverName string, raw map[string]any, plan *MigratePlan) map[string]string {
	clean := map[string]string{}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		val := fmt.Sprint(raw[k])
		if isSecretRef(val) {
			clean[k] = val
			continue
		}
		if looksLikeSecretKey(k) || redact.Matches(val) {
			plan.SecretsSkipped = append(plan.SecretsSkipped, "mcp:"+serverName+".env."+k)
			continue
		}
		clean[k] = val
	}
	return clean
}

func sanitizeServerURL(serverName, rawURL string, plan *MigratePlan) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		if redact.Matches(rawURL) {
			plan.SecretsSkipped = append(plan.SecretsSkipped, "mcp:"+serverName+".url")
			return redact.Redact(rawURL)
		}
		return rawURL
	}
	changed := false
	if u.User != nil {
		u.User = nil
		changed = true
	}
	q := u.Query()
	for k, vals := range q {
		drop := looksLikeSecretKey(k)
		if !drop {
			for _, v := range vals {
				if redact.Matches(v) {
					drop = true
					break
				}
			}
		}
		if drop {
			q.Del(k)
			changed = true
		}
	}
	if changed {
		u.RawQuery = q.Encode()
		plan.SecretsSkipped = append(plan.SecretsSkipped, "mcp:"+serverName+".url")
	}
	res := u.String()
	if redact.Matches(res) {
		plan.SecretsSkipped = append(plan.SecretsSkipped, "mcp:"+serverName+".url")
		return redact.Redact(res)
	}
	return res
}

func isSecretRef(val string) bool {
	v := strings.TrimSpace(val)
	if strings.HasPrefix(v, "${") && strings.HasSuffix(v, "}") && len(v) > 3 {
		return true
	}
	if strings.HasPrefix(v, "keyring:") && len(v) > len("keyring:") {
		return true
	}
	return false
}

func looksLikeSecretKey(key string) bool {
	up := strings.ToUpper(key)
	for _, tok := range []string{"TOKEN", "SECRET", "API_KEY", "APIKEY", "PASSWORD", "PASSWD", "AUTH", "CREDENTIAL", "PRIVATE_KEY", "BEARER", "COOKIE"} {
		if strings.Contains(up, tok) {
			return true
		}
	}
	return up == "KEY" || strings.HasSuffix(up, "_KEY")
}

func isSecretFilename(name string) bool {
	low := strings.ToLower(name)
	if low == ".env" || strings.HasPrefix(low, ".env.") {
		return low != ".env.example"
	}
	for _, exact := range []string{
		"credentials.json", ".credentials.json", "auth.json", "oauth_creds.json",
		"tokens.json", "accounts.json", "google_accounts.json", "id_rsa", "id_ed25519",
	} {
		if low == exact {
			return true
		}
	}
	for _, suf := range []string{".pem", ".key", ".p12", ".pfx", ".keystore"} {
		if strings.HasSuffix(low, suf) {
			return true
		}
	}
	return false
}

func validSkillName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, `/\`) {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func fileExists(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && !fi.IsDir()
}

func pathWithin(base, target string) bool {
	baseAbs, err1 := filepath.Abs(base)
	targetAbs, err2 := filepath.Abs(target)
	if err1 != nil || err2 != nil {
		return false
	}
	rel, err := filepath.Rel(baseAbs, targetAbs)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func backupFile(path string, now time.Time, perm os.FileMode) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("backup %s: %w", path, err)
	}
	ts := now.UTC().Format("20060102T150405Z")
	baseBak := fmt.Sprintf("%s.bak.%s", path, ts)
	bakPath := baseBak
	for i := 1; fileExists(bakPath); i++ {
		bakPath = fmt.Sprintf("%s.%d", baseBak, i)
	}
	if perm == 0 {
		perm = 0o600
	}
	if err := os.WriteFile(bakPath, data, perm); err != nil {
		return "", fmt.Errorf("write backup %s: %w", bakPath, err)
	}
	return bakPath, nil
}

func writeFileAtomic(path string, data []byte, dirPerm, filePerm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".gty-migrate-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if err := tmp.Chmod(filePerm); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, path)
}
