package ext

import (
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
// [--scope repo|user] [--apply]`. Dry-run computes and validates an exact
// migration plan without touching disk; `--apply` executes instruction file,
// skill, and deduplicated MCP server migrations with automatic timestamped
// `.bak` backups and zero secret copying (SEC-1, SEC-2).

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

type plannedFileWrite struct {
	dest   string
	data   []byte
	backup bool
}

type plannedMCPWrite struct {
	dest        string
	destExists  bool
	existingCfg *mcp.Config
	added       []mcp.ServerConfig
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
		gRoot := gravityConfigDir(home)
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
	mcpScope := mcp.ScopeUser
	if sc == "repo" {
		repoBoundary = cwd
		mcpScope = mcp.ScopeProject
	}

	// Phase 1: plan and validate ALL items (including destination symlink
	// containment and mcp.ValidateServerConfig) BEFORE writing any files or
	// backups to disk.
	instrWrite, err := planInstructions(&plan, srcInstrFiles, destInstr, repoBoundary)
	if err != nil {
		return plan, err
	}
	skillWrites, err := planSkills(&plan, srcSkillDirs, destSkillsDir, repoBoundary)
	if err != nil {
		return plan, err
	}
	mcpWrite, err := planMCP(&plan, srcMCPFiles, destMCP, repoBoundary, mcpScope)
	if err != nil {
		return plan, err
	}

	sort.Strings(plan.SecretsSkipped)
	if !apply {
		return plan, nil
	}

	// Phase 2: apply validated writes atomically with timestamped backups.
	if instrWrite != nil {
		if err := applyFileWrite(&plan, *instrWrite, repoBoundary, dirPerm, filePerm, now); err != nil {
			return plan, err
		}
	}
	for _, sw := range skillWrites {
		if err := applyFileWrite(&plan, sw, repoBoundary, dirPerm, filePerm, now); err != nil {
			return plan, err
		}
	}
	if mcpWrite != nil && len(mcpWrite.added) > 0 {
		if err := verifyDestContained(repoBoundary, mcpWrite.dest); err != nil {
			return plan, err
		}
		if mcpWrite.destExists {
			bak, err := backupFile(mcpWrite.dest, now, 0o600)
			if err != nil {
				return plan, err
			}
			plan.Backups = append(plan.Backups, bak)
		}
		for _, srv := range mcpWrite.added {
			if err := mcpWrite.existingCfg.AddServer(srv); err != nil {
				return plan, fmt.Errorf("add migrated MCP server %q: %w", srv.Name, err)
			}
		}
		if err := mcpWrite.existingCfg.Save(mcpWrite.dest); err != nil {
			return plan, err
		}
	}
	return plan, nil
}

func applyFileWrite(plan *MigratePlan, fw plannedFileWrite, boundary string, dirPerm, filePerm os.FileMode, now time.Time) error {
	if err := verifyDestContained(boundary, fw.dest); err != nil {
		return err
	}
	if fw.backup {
		bak, err := backupFile(fw.dest, now, filePerm)
		if err != nil {
			return err
		}
		plan.Backups = append(plan.Backups, bak)
	}
	return writeFileAtomic(fw.dest, fw.data, dirPerm, filePerm)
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

func planInstructions(plan *MigratePlan, srcFiles []string, dest, boundary string) (*plannedFileWrite, error) {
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
			return nil, fmt.Errorf("read instruction file %s: %w", srcClean, err)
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
		return nil, nil
	}
	if err := verifyDestContained(boundary, destClean); err != nil {
		return nil, err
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
	return &plannedFileWrite{dest: destClean, data: []byte(merged), backup: exists}, nil
}

func planSkills(plan *MigratePlan, srcDirs []string, destRoot, boundary string) ([]plannedFileWrite, error) {
	destRootClean := filepath.Clean(destRoot)
	seenSkill := map[string]bool{}
	boundaryReal := evalPathReal(boundary)

	var writes []plannedFileWrite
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
			skillReal, rerr := filepath.EvalSymlinks(skillSrc)
			if rerr != nil {
				continue
			}
			// In repo scope, refuse top-level skill symlinks escaping the repository.
			if boundaryReal != "" && !pathWithin(boundaryReal, skillReal) {
				continue
			}
			fi, err := os.Stat(skillReal)
			if err != nil || !fi.IsDir() {
				continue
			}
			mdPath := filepath.Join(skillSrc, "SKILL.md")
			mdReal, merr := filepath.EvalSymlinks(mdPath)
			if merr != nil {
				continue
			}
			if !pathWithin(skillReal, mdReal) {
				continue
			}
			if boundaryReal != "" && !pathWithin(boundaryReal, mdReal) {
				continue
			}
			if mfi, err := os.Stat(mdReal); err != nil || mfi.IsDir() {
				continue
			}

			seenSkill[name] = true
			skillDest := filepath.Join(destRootClean, name)
			if !pathWithin(destRootClean, skillDest) {
				continue
			}
			if err := verifyDestContained(boundary, skillDest); err != nil {
				return nil, err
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

			sw, err := collectSkillWrites(plan, name, skillReal, skillDest, boundary)
			if err != nil {
				return nil, err
			}
			writes = append(writes, sw...)
		}
	}
	sort.Strings(plan.Skills)
	return writes, nil
}

func collectSkillWrites(plan *MigratePlan, skillName, srcReal, destDir, boundary string) ([]plannedFileWrite, error) {
	var writes []plannedFileWrite
	err := filepath.WalkDir(srcReal, func(path string, d fs.DirEntry, err error) error {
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
		targetPath := filepath.Join(destDir, rel)
		if !pathWithin(destDir, targetPath) {
			return fmt.Errorf("skill path %q escapes destination", rel)
		}
		if err := verifyDestContained(boundary, targetPath); err != nil {
			return err
		}
		writes = append(writes, plannedFileWrite{
			dest:   targetPath,
			data:   data,
			backup: fileExists(targetPath),
		})
		return nil
	})
	return writes, err
}

func planMCP(plan *MigratePlan, srcFiles []string, destMCP, boundary, mcpScope string) (*plannedMCPWrite, error) {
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
		raw, err := os.ReadFile(real)
		if err != nil {
			return nil, fmt.Errorf("read MCP config %s: %w", path, err)
		}
		var parsed []mcp.ServerConfig
		var perr error
		if strings.HasSuffix(strings.ToLower(path), ".toml") {
			parsed, perr = mcp.ParseCodexTOML(raw)
		} else {
			parsed, perr = mcp.ParseMCPConfigJSON(raw)
		}
		if perr != nil {
			return nil, fmt.Errorf("parse MCP config %s: %w", path, perr)
		}
		for _, srv := range parsed {
			if sanitized, ok := sanitizeMigratedServer(srv, mcpScope, plan); ok {
				candidates = append(candidates, sanitized)
			}
		}
	}

	if len(candidates) == 0 {
		return nil, nil
	}
	if err := verifyDestContained(boundary, destMCP); err != nil {
		return nil, err
	}

	existingCfg, err := mcp.LoadConfig(destMCP)
	if err != nil {
		return nil, fmt.Errorf("load existing MCP config %s: %w", destMCP, err)
	}
	seenName := map[string]bool{}
	seenEndpoint := map[string]bool{}
	for _, s := range existingCfg.Servers {
		seenName[s.Name] = true
		if k := mcp.DedupTargetKey(s); k != "" {
			seenEndpoint[k] = true
		}
	}

	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].Name < candidates[j].Name })

	destExists := fileExists(destMCP)
	var added []mcp.ServerConfig
	for _, srv := range candidates {
		dup := seenName[srv.Name]
		tk := mcp.DedupTargetKey(srv)
		if !dup && tk != "" && seenEndpoint[tk] {
			dup = true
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
		// Validate every server during planning/dry-run before any disk writes occur.
		if err := mcp.ValidateServerConfig(srv); err != nil {
			return nil, fmt.Errorf("invalid migrated MCP server %q: %w", srv.Name, err)
		}
		seenName[srv.Name] = true
		if tk != "" {
			seenEndpoint[tk] = true
		}
		added = append(added, srv)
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

	return &plannedMCPWrite{
		dest:        destMCP,
		destExists:  destExists,
		existingCfg: existingCfg,
		added:       added,
	}, nil
}

// sanitizeMigratedServer scrubs raw credentials from a parsed external MCP
// server config while preserving safe `${ENV_VAR}` / `keyring:<entry>` headers
// and env references, scope, and disabled state. Unlike `mcp.PlanImport`,
// secret-bearing URLs and command args are redacted in place rather than
// dropping the whole server so users keep the migrated server skeleton.
func sanitizeMigratedServer(srv mcp.ServerConfig, scope string, plan *MigratePlan) (mcp.ServerConfig, bool) {
	srv.Name = strings.TrimSpace(srv.Name)
	if srv.Name == "" {
		return mcp.ServerConfig{}, false
	}
	srv.Scope = scope

	switch srv.Transport {
	case mcp.Stdio:
		srv.Command = strings.TrimSpace(srv.Command)
		if srv.Command == "" {
			return mcp.ServerConfig{}, false
		}
		if len(srv.Args) > 0 {
			cleanArgs := make([]string, 0, len(srv.Args))
			redactedArg := false
			for _, a := range srv.Args {
				if redact.Matches(a) {
					a = redact.Redact(a)
					redactedArg = true
				}
				cleanArgs = append(cleanArgs, a)
			}
			if redactedArg {
				plan.SecretsSkipped = append(plan.SecretsSkipped, "mcp:"+srv.Name+".args")
			}
			srv.Args = cleanArgs
		}
	case mcp.HTTP:
		srv.URL = strings.TrimSpace(srv.URL)
		if srv.URL == "" {
			return mcp.ServerConfig{}, false
		}
		srv.URL = sanitizeServerURL(srv.Name, srv.URL, plan)
	default:
		return mcp.ServerConfig{}, false
	}

	if len(srv.Env) > 0 {
		cleanEnv := sanitizeServerEnv(srv.Name, srv.Env, plan)
		if len(cleanEnv) == 0 {
			srv.Env = nil
		} else {
			srv.Env = cleanEnv
		}
	}

	if len(srv.Headers) > 0 {
		cleanHeaders := map[string]string{}
		hkeys := make([]string, 0, len(srv.Headers))
		for k := range srv.Headers {
			hkeys = append(hkeys, k)
		}
		sort.Strings(hkeys)
		for _, k := range hkeys {
			val := srv.Headers[k]
			if mcp.ValidateHeaderName(k) == nil && mcp.ValidateHeaderValue(k, val) == nil {
				cleanHeaders[k] = val
				continue
			}
			plan.SecretsSkipped = append(plan.SecretsSkipped, "mcp:"+srv.Name+".header."+k)
		}
		if len(cleanHeaders) == 0 {
			srv.Headers = nil
		} else {
			srv.Headers = cleanHeaders
		}
	}

	return srv, true
}

func sanitizeServerEnv(serverName string, raw map[string]string, plan *MigratePlan) map[string]string {
	clean := map[string]string{}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		val := raw[k]
		if mcp.IsSecretRef(val) {
			clean[k] = strings.TrimSpace(val)
			continue
		}
		if mcp.LooksLikeSecretEnvKey(k) || redact.Matches(val) {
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
		drop := mcp.LooksLikeSecretEnvKey(k)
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

// verifyDestContained ensures that in repo scope (boundary != ""), destPath
// stays lexically inside boundary, has no leaf symlink, and has no existing
// symlinked ancestor that redirects writes or backups outside EvalSymlinks(boundary).
func verifyDestContained(boundary, destPath string) error {
	if strings.TrimSpace(boundary) == "" {
		return nil
	}
	boundaryAbs, err := filepath.Abs(boundary)
	if err != nil {
		return err
	}
	boundaryReal := evalPathReal(boundaryAbs)
	destAbs, err := filepath.Abs(destPath)
	if err != nil {
		return err
	}
	if !pathWithin(boundaryAbs, destAbs) && !pathWithin(boundaryReal, destAbs) {
		return fmt.Errorf("migration destination %q escapes repository root", destPath)
	}
	// Walk from destAbs up to boundaryAbs/boundaryReal, rejecting any existing
	// leaf or ancestor symlink and confirming every existing component resolves
	// inside boundaryReal.
	for cur := destAbs; ; cur = filepath.Dir(cur) {
		if cur == boundaryAbs || cur == boundaryReal {
			break
		}
		if lfi, lerr := os.Lstat(cur); lerr == nil {
			if lfi.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("refusing to write or back up through symlink %q in repo scope", cur)
			}
			if curReal, rerr := filepath.EvalSymlinks(cur); rerr == nil && !pathWithin(boundaryReal, curReal) {
				return fmt.Errorf("migration destination %q resolves outside repository root", cur)
			}
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
	}
	return nil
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
	if err := writeFileAtomic(bakPath, data, 0o700, perm); err != nil {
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
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if err := tmp.Chmod(filePerm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
