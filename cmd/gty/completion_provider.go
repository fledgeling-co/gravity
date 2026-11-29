package main

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/fledgeling-co/gravity/internal/config"
	"github.com/fledgeling-co/gravity/internal/ext"
	"github.com/fledgeling-co/gravity/internal/plugins"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/tui"
	"github.com/fledgeling-co/gravity/internal/workspace"
)

// Completion provider wiring (TUI-20, TUI-21, PERF-10):
//
// Implements tui.CompletionProvider over:
//   1. Built-in slash commands (prioritized when typing at token 0),
//   2. Markdown slash commands discovered from user/repo/plugin dirs (EXT-8),
//   3. Indexed SKILL.md skills addressable by short name (/skill) AND
//      plugin-namespaced name (/plugin:skill), supporting multiple skills per
//      prompt (TUI-20), and
//   4. An asynchronously refreshed, lock-free workspace file/directory index
//      respecting .gitignore and .gravityignore by default while supporting the
//      `@@` include-ignored override (TUI-21, PERF-10 <= 20ms p95 over 10k files).

var _ tui.CompletionProvider = (*completionProvider)(nil)

const (
	defaultMaxSlashResults = 50
	defaultMaxFileResults  = 50
)

// BuiltinCommandMeta describes one built-in slash command offered by CompleteSlash.
type BuiltinCommandMeta struct {
	Name        string
	Description string
}

// defaultBuiltinCommands covers Gravity's shipped v1.0 and v2.0 built-in slash
// commands with concise sentence-case descriptions.
var defaultBuiltinCommands = []BuiltinCommandMeta{
	{Name: "/account", Description: "the signed-in account"},
	{Name: "/add-dir", Description: "grant workspace access to an extra companion directory"},
	{Name: "/agents", Description: "inspect active and settled sessions and subagents"},
	{Name: "/analyze", Description: "analyze media (needs billing)"},
	{Name: "/btw", Description: "ask a read-only side question without interrupting the active turn"},
	{Name: "/clear", Description: "clear the conversation"},
	{Name: "/compact", Description: "compact the conversation to free context"},
	{Name: "/context", Description: "inspect working-view token breakdown"},
	{Name: "/copy", Description: "copy the last assistant reply"},
	{Name: "/cost", Description: "this session's tokens and cost"},
	{Name: "/diff", Description: "inspect uncommitted git changes in a scrollable diff viewer"},
	{Name: "/doctor", Description: "run environment and integration diagnostics"},
	{Name: "/export", Description: "export this session to markdown or zip"},
	{Name: "/fast", Description: "toggle low-latency fast routing for this session"},
	{Name: "/files", Description: "manage uploaded files (needs billing)"},
	{Name: "/fork", Description: "fork this session"},
	{Name: "/help", Description: "every command, searchable"},
	{Name: "/hooks", Description: "inspect configured lifecycle hooks"},
	{Name: "/image", Description: "generate an image (needs billing)"},
	{Name: "/init", Description: "analyze this repo and preview/write AGENTS.md or GEMINI.md"},
	{Name: "/jobs", Description: "background jobs"},
	{Name: "/login", Description: "add or replace your Gemini API key"},
	{Name: "/marketplaces", Description: "manage plugin marketplaces"},
	{Name: "/mcp", Description: "manage MCP servers and their tools"},
	{Name: "/memory", Description: "list, view, add, recall, forget, or toggle persistent memory"},
	{Name: "/mode", Description: "plan · ask · accept-edits · auto"},
	{Name: "/model", Description: "choose the gemini model"},
	{Name: "/permissions", Description: "inspect active permission rules"},
	{Name: "/plan", Description: "the current todo list"},
	{Name: "/plugins", Description: "manage plugins"},
	{Name: "/policy", Description: "check what policy allows: /policy <command>"},
	{Name: "/quit", Description: "quit gravity"},
	{Name: "/rename", Description: "rename this session and update the window title"},
	{Name: "/research", Description: "deep research, in the background (needs billing)"},
	{Name: "/resume", Description: "continue a previous session"},
	{Name: "/rewind", Description: "undo the last turn's edits and conversation"},
	{Name: "/schedule", Description: "manage bounded recurring session tasks (list|add|pause|resume|stop)"},
	{Name: "/skills", Description: "list available skills"},
	{Name: "/status", Description: "show active session, model and sandbox status"},
	{Name: "/steer", Description: "redirect the active turn after the current tool batch"},
	{Name: "/theme", Description: "switch between auto, light and dark themes"},
	{Name: "/think", Description: "set the thinking level"},
	{Name: "/transcribe", Description: "transcribe audio (needs billing)"},
	{Name: "/tts", Description: "text to speech (needs billing)"},
	{Name: "/usage", Description: "remaining quota and credits"},
	{Name: "/video", Description: "generate video (needs billing)"},
	{Name: "/vim", Description: "toggle vim modal composer keybindings (/vim on|off|toggle)"},
	{Name: "/voice", Description: "push-to-talk voice dictation or transcribe an audio file (opt-in)"},
	{Name: "/zdr", Description: "toggle Zero Data Retention routing (fail closed)"},
}

// --- Pre-indexed workspace file index (TUI-21, PERF-10) ---------------------

type indexedFile struct {
	rel     string // slash-separated path relative to workspace root
	lowRel  string // pre-lowercased rel
	lowBase string // pre-lowercased base name
	dir     string // parent directory for display description
	mask    uint64 // 64-bit ASCII presence mask for O(1) rejection
	isDir   bool
	ignored bool
}

type fileSnapshot struct {
	visible []indexedFile // non-ignored files & dirs (default `@`)
	all     []indexedFile // visible + gitignored files & dirs (`@@`)
}

// WorkspaceFileIndex maintains a lock-free, pre-lowercased index of workspace
// files and directories for sub-20ms fuzzy `@` completion (TUI-21, PERF-10).
type WorkspaceFileIndex struct {
	root       string
	snap       atomic.Pointer[fileSnapshot]
	maxRegular int
	maxIgnored int

	refreshMu sync.Mutex
}

// NewWorkspaceFileIndex creates a file index rooted at dir. Call Refresh or
// RefreshAsync to populate it; empty snapshots safely return zero matches
// without blocking startup (PERF-2).
func NewWorkspaceFileIndex(root string) *WorkspaceFileIndex {
	abs := root
	if a, err := filepath.Abs(root); err == nil {
		abs = a
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}
	idx := &WorkspaceFileIndex{root: abs}
	idx.snap.Store(&fileSnapshot{})
	return idx
}

// NewWorkspaceFileIndexFromEntries builds a WorkspaceFileIndex directly from
// pre-built entries (useful for deterministic benchmarks and tests).
func NewWorkspaceFileIndexFromEntries(root string, entries []WorkspaceFileEntry) *WorkspaceFileIndex {
	idx := &WorkspaceFileIndex{root: root}
	s := buildFileSnapshot(entries)
	idx.snap.Store(s)
	return idx
}

// WorkspaceFileEntry describes one workspace path for index construction.
type WorkspaceFileEntry struct {
	Rel     string
	IsDir   bool
	Ignored bool
}

func buildFileSnapshot(entries []WorkspaceFileEntry) *fileSnapshot {
	s := &fileSnapshot{
		visible: make([]indexedFile, 0, len(entries)),
		all:     make([]indexedFile, 0, len(entries)),
	}
	for _, e := range entries {
		rel := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(e.Rel)), "./")
		if rel == "" || rel == "." {
			continue
		}
		lowRel := strings.ToLower(rel)
		base := filepath.Base(rel)
		dir := filepath.ToSlash(filepath.Dir(rel))
		if dir == "." {
			dir = ""
		}
		f := indexedFile{
			rel:     rel,
			lowRel:  lowRel,
			lowBase: strings.ToLower(base),
			dir:     dir,
			mask:    tui.ASCIIBitmask(lowRel),
			isDir:   e.IsDir,
			ignored: e.Ignored,
		}
		s.all = append(s.all, f)
		if !f.ignored {
			s.visible = append(s.visible, f)
		}
	}
	sort.Slice(s.all, func(i, j int) bool { return s.all[i].rel < s.all[j].rel })
	sort.Slice(s.visible, func(i, j int) bool { return s.visible[i].rel < s.visible[j].rel })
	return s
}

// Refresh walks the workspace root, respects .gitignore and .gravityignore for
const (
	// defaultMaxWorkspaceEntries bounds non-ignored indexed paths in RAM (PERF-8).
	defaultMaxWorkspaceEntries = 20000
	// defaultMaxIgnoredEntries bounds ignored-tree paths (e.g. node_modules,
	// target, .venv) indexed for `@@` so monorepo vendor trees cannot blow RAM.
	defaultMaxIgnoredEntries = 2000
)

// Refresh walks idx.root, loads .gitignore/.gravityignore, hides ignored paths
// from the default index, retains ignored paths up to a bounded cap for the
// `@@` index (always skipping .git internals), and atomically swaps the
// snapshot.
func (idx *WorkspaceFileIndex) Refresh(ctx context.Context) error {
	if idx == nil || idx.root == "" {
		return nil
	}
	idx.refreshMu.Lock()
	defer idx.refreshMu.Unlock()

	maxRegular := idx.maxRegular
	if maxRegular <= 0 {
		maxRegular = defaultMaxWorkspaceEntries
	}
	maxIgnored := idx.maxIgnored
	if maxIgnored <= 0 {
		maxIgnored = defaultMaxIgnoredEntries
	}

	ign := loadRepoIgnorer(idx.root)
	var entries []WorkspaceFileEntry
	ignoredDirs := map[string]bool{}
	regularCount := 0
	ignoredCount := 0

	err := filepath.WalkDir(idx.root, func(path string, d fs.DirEntry, walkErr error) error {
		if ctx != nil && ctx.Err() != nil {
			return ctx.Err()
		}
		if walkErr != nil {
			// Skip unreadable entries rather than aborting the whole index.
			return nil
		}
		if path == idx.root {
			return nil
		}
		name := d.Name()
		if name == ".git" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(idx.root, path)
		if err != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		isDir := d.IsDir()

		parentIgnored := false
		if slash := strings.LastIndexByte(relSlash, '/'); slash > 0 {
			parentIgnored = ignoredDirs[relSlash[:slash]]
		}
		ignored := parentIgnored || ign.Match(relSlash, isDir)
		if isDir && ignored {
			ignoredDirs[relSlash] = true
		}

		if ignored {
			if ignoredCount >= maxIgnored {
				if isDir || parentIgnored {
					return filepath.SkipDir
				}
				return nil
			}
			ignoredCount++
		} else {
			if regularCount >= maxRegular {
				if isDir {
					return filepath.SkipDir
				}
				return nil
			}
			regularCount++
		}

		entries = append(entries, WorkspaceFileEntry{
			Rel:     relSlash,
			IsDir:   isDir,
			Ignored: ignored,
		})
		return nil
	})
	if err != nil && (ctx == nil || ctx.Err() == nil) {
		return err
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}

	idx.snap.Store(buildFileSnapshot(entries))
	return nil
}

// RefreshAsync refreshes the workspace file index on a background goroutine
// without blocking the caller (PERF-2).
func (idx *WorkspaceFileIndex) RefreshAsync(ctx context.Context) <-chan error {
	done := make(chan error, 1)
	go func() {
		done <- idx.Refresh(ctx)
		close(done)
	}()
	return done
}

// Count returns (visibleCount, totalCount) currently indexed.
func (idx *WorkspaceFileIndex) Count() (visible, total int) {
	if idx == nil {
		return 0, 0
	}
	s := idx.snap.Load()
	if s == nil {
		return 0, 0
	}
	return len(s.visible), len(s.all)
}

// Match returns up to limit fuzzy-ranked file and directory CompletionItems.
// Lock-free via atomic snapshot load and 64-bit ASCII mask rejection (PERF-10).
func (idx *WorkspaceFileIndex) Match(prefix string, includeIgnored bool, limit int) []tui.CompletionItem {
	if idx == nil {
		return nil
	}
	s := idx.snap.Load()
	if s == nil {
		return nil
	}
	pool := s.visible
	if includeIgnored {
		pool = s.all
	}
	if len(pool) == 0 {
		return nil
	}
	if limit <= 0 {
		limit = defaultMaxFileResults
	}

	q := strings.ToLower(strings.TrimPrefix(filepath.ToSlash(prefix), "./"))
	if q == "" {
		n := len(pool)
		if n > limit {
			n = limit
		}
		out := make([]tui.CompletionItem, 0, n)
		for i := 0; i < n; i++ {
			out = append(out, fileToCompletionItem(&pool[i], includeIgnored, 100))
		}
		return out
	}

	qMask := tui.ASCIIBitmask(q)
	type scoredFile struct {
		file  *indexedFile
		score int
	}

	// Maintain a bounded top-K list so scanning 10,000+ entries avoids sorting
	// thousands of weak matches (PERF-10).
	top := make([]scoredFile, 0, limit+1)
	minScore := -1 << 30

	for i := range pool {
		f := &pool[i]
		if (f.mask & qMask) != qMask {
			continue
		}
		score, ok := scoreFileEntry(q, f)
		if !ok {
			continue
		}
		if len(top) == limit && score <= minScore {
			continue
		}
		// Insert into sorted top slice (descending score, then rel ascending).
		pos := len(top)
		for pos > 0 {
			prev := top[pos-1]
			if prev.score > score || (prev.score == score && prev.file.rel < f.rel) {
				break
			}
			pos--
		}
		if len(top) < limit {
			top = append(top, scoredFile{})
			copy(top[pos+1:], top[pos:])
			top[pos] = scoredFile{file: f, score: score}
		} else if pos < limit {
			copy(top[pos+1:], top[pos:limit-1])
			top[pos] = scoredFile{file: f, score: score}
		}
		if len(top) == limit {
			minScore = top[limit-1].score
		}
	}

	out := make([]tui.CompletionItem, 0, len(top))
	for _, sf := range top {
		out = append(out, fileToCompletionItem(sf.file, includeIgnored, sf.score))
	}
	return out
}

func fileToCompletionItem(f *indexedFile, includeIgnored bool, score int) tui.CompletionItem {
	label := "@" + f.rel
	insert := label
	if includeIgnored && (f.ignored || f.isDir) {
		insert = "@@" + f.rel
	}
	kind := tui.CompletionFile
	desc := f.dir
	if f.isDir {
		label += "/"
		insert += "/"
		kind = tui.CompletionDir
		if desc == "" {
			desc = "directory"
		}
	}
	source := "workspace"
	if f.ignored {
		source = "ignored"
	}
	return tui.CompletionItem{
		Label:       label,
		InsertText:  insert,
		Description: desc,
		Kind:        kind,
		Source:      source,
		Score:       score,
	}
}

// scoreFileEntry scores lowercase query q against a pre-lowercased indexedFile
// with zero allocations, favouring basename exact/prefix matches and shallow
// paths.
func scoreFileEntry(q string, f *indexedFile) (int, bool) {
	// 1. Exact path match.
	if q == f.lowRel {
		return 1200, true
	}
	// 2. Exact basename match (e.g. "app.go" -> "internal/tui/app.go").
	if q == f.lowBase {
		return 1050 - len(f.lowRel), true
	}
	// 3. Full path prefix match (e.g. "internal/tui/").
	if strings.HasPrefix(f.lowRel, q) {
		return 850 - (len(f.lowRel) - len(q)), true
	}
	// 4. Basename prefix match (e.g. "comp" -> "internal/tui/composer.go").
	if strings.HasPrefix(f.lowBase, q) {
		return 780 - (len(f.lowRel) - len(q)), true
	}
	// 5. Substring match on full path.
	if idx := strings.Index(f.lowRel, q); idx >= 0 {
		score := 550 - idx - (len(f.lowRel) - len(q))
		if idx == 0 || f.lowRel[idx-1] == '/' || f.lowRel[idx-1] == '_' || f.lowRel[idx-1] == '-' || f.lowRel[idx-1] == '.' {
			score += 90
		}
		return score, true
	}
	// 6. Fuzzy subsequence match across full path.
	qi := 0
	score := 200
	prev := -2
	for ci := 0; ci < len(f.lowRel) && qi < len(q); ci++ {
		if f.lowRel[ci] == q[qi] {
			if ci == prev+1 {
				score += 20
			}
			if ci == 0 || f.lowRel[ci-1] == '/' || f.lowRel[ci-1] == '_' || f.lowRel[ci-1] == '-' || f.lowRel[ci-1] == '.' {
				score += 35
			}
			prev = ci
			qi++
		}
	}
	if qi != len(q) {
		return 0, false
	}
	return score - (len(f.lowRel) - len(q)), true
}

func loadRepoIgnorer(root string) *workspace.Ignorer {
	lines := []string{".git/"}
	for _, name := range []string{".gitignore", ".gravityignore"} {
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			continue
		}
		lines = append(lines, strings.Split(string(data), "\n")...)
	}
	return workspace.NewIgnorer(lines...)
}

// --- CompletionProvider implementation (TUI-20, TUI-21) ---------------------

type indexedCommand struct {
	name    string
	lowName string
	lowDesc string
	desc    string
	source  string
	builtin bool
	mask    uint64
}

// CompletionProviderConfig configures a completionProvider instance.
type CompletionProviderConfig struct {
	Workspace        *workspace.Workspace
	Builtins         []BuiltinCommandMeta
	MarkdownCommands []ext.Command
	SkillIndex       *ext.SkillIndex
	FileIndex        *WorkspaceFileIndex
}

type completionProvider struct {
	ws       *workspace.Workspace
	builtins []indexedCommand
	mdCmds   []indexedCommand
	skills   *ext.SkillIndex
	files    *WorkspaceFileIndex
}

// newCompletionProvider builds the production tui.CompletionProvider from the
// active workspace, runtime environment, and plugin store (TUI-20, TUI-21).
// File indexing runs asynchronously so startup stays within PERF-2.
func newCompletionProvider(ctx context.Context, cwd string, env *runtime.Environment, store *plugins.Store) *completionProvider {
	ws, _ := workspace.New(cwd)
	home, _ := os.UserHomeDir()

	// Build skill sources in precedence order: user > repo > extra/other-harness
	// dirs (EXT-13) > enabled installed plugins (with plugin namespace preserved
	// so /plugin:skill works alongside /skill).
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
	baseDirs := ext.SkillDirsWithOptions(cwd, home, extraDirs, discoverOther)
	var sources []ext.SkillSource
	for i, dir := range baseDirs {
		src := "repo"
		switch {
		case i == 0 && home != "" && strings.HasPrefix(dir, home):
			src = "user"
		case strings.Contains(dir, ".claude") || strings.Contains(dir, ".codex") || strings.Contains(dir, ".gemini"):
			src = "harness"
		case cwd != "" && !strings.HasPrefix(dir, cwd):
			src = "extra"
		}
		sources = append(sources, ext.SkillSource{Dir: dir, Source: src})
	}
	if store != nil {
		for _, installed := range store.Plugins {
			if !installed.Enabled {
				continue
			}
			contrib, err := plugins.Resolve(installed.Root)
			if err != nil {
				continue
			}
			for _, sdir := range contrib.SkillDirs {
				sources = append(sources, ext.SkillSource{
					Dir:       sdir,
					Namespace: installed.Plugin,
					Source:    installed.Plugin,
				})
			}
		}
	}
	skillIdx := ext.NewSkillIndex(ext.DiscoverIndexedSkills(sources))

	var mdCmds []ext.Command
	if env != nil {
		mdCmds = env.Commands
	} else {
		cmdDirs := ext.CommandDirs(cwd, home)
		if store != nil {
			for _, c := range store.Contributions() {
				cmdDirs = append(cmdDirs, c.CommandDirs...)
			}
		}
		mdCmds = ext.DiscoverCommands(cmdDirs)
	}

	fileIdx := NewWorkspaceFileIndex(cwd)
	if ctx == nil {
		ctx = context.Background()
	}
	fileIdx.RefreshAsync(ctx)

	return newCompletionProviderFromConfig(CompletionProviderConfig{
		Workspace:        ws,
		Builtins:         defaultBuiltinCommands,
		MarkdownCommands: mdCmds,
		SkillIndex:       skillIdx,
		FileIndex:        fileIdx,
	})
}

// newCompletionProviderFromConfig creates a completionProvider with explicit
// dependencies (used by production wiring, unit tests, and PERF-10 benchmarks).
func newCompletionProviderFromConfig(cfg CompletionProviderConfig) *completionProvider {
	builtinsSrc := cfg.Builtins
	if len(builtinsSrc) == 0 {
		builtinsSrc = defaultBuiltinCommands
	}
	builtins := make([]indexedCommand, 0, len(builtinsSrc))
	for _, b := range builtinsSrc {
		name := b.Name
		if !strings.HasPrefix(name, "/") {
			name = "/" + name
		}
		low := strings.ToLower(strings.TrimPrefix(name, "/"))
		builtins = append(builtins, indexedCommand{
			name:    name,
			lowName: low,
			lowDesc: strings.ToLower(b.Description),
			desc:    b.Description,
			source:  "built-in",
			builtin: true,
			mask:    tui.ASCIIBitmask(low),
		})
	}
	sort.Slice(builtins, func(i, j int) bool { return builtins[i].name < builtins[j].name })

	mdCmds := make([]indexedCommand, 0, len(cfg.MarkdownCommands))
	for _, c := range cfg.MarkdownCommands {
		name := c.Name
		if !strings.HasPrefix(name, "/") {
			name = "/" + name
		}
		low := strings.ToLower(strings.TrimPrefix(name, "/"))
		mdCmds = append(mdCmds, indexedCommand{
			name:    name,
			lowName: low,
			lowDesc: strings.ToLower(c.Description),
			desc:    c.Description,
			source:  "command",
			builtin: false,
			mask:    tui.ASCIIBitmask(low),
		})
	}
	sort.Slice(mdCmds, func(i, j int) bool { return mdCmds[i].name < mdCmds[j].name })

	return &completionProvider{
		ws:       cfg.Workspace,
		builtins: builtins,
		mdCmds:   mdCmds,
		skills:   cfg.SkillIndex,
		files:    cfg.FileIndex,
	}
}

// CompleteSlash returns matching built-in commands, Markdown commands, and
// SKILL.md skills (short and plugin-namespaced). Built-in commands are
// prioritized only when atStart is true (token 0); mid-prompt completions
// prioritize skills so multi-skill prompts stay effortless (TUI-20).
func (p *completionProvider) CompleteSlash(prefix string, atStart bool) []tui.CompletionItem {
	if p == nil {
		return nil
	}
	q := strings.ToLower(strings.TrimPrefix(prefix, "/"))
	qMask := tui.ASCIIBitmask(q)
	hasColon := strings.Contains(q, ":")

	items := make([]tui.CompletionItem, 0, 32)
	seenLabel := map[string]bool{}

	addSkills := func(skillBonus int) {
		if p.skills == nil {
			return
		}
		matches := p.skills.Search(q, defaultMaxSlashResults)
		for _, m := range matches {
			if seenLabel[m.Token] {
				continue
			}
			seenLabel[m.Token] = true
			src := m.Entry.Source
			if m.Entry.Namespace != "" {
				src = m.Entry.Namespace
			}
			items = append(items, tui.CompletionItem{
				Label:       m.Token,
				InsertText:  m.Token,
				Description: m.Entry.Description,
				Kind:        tui.CompletionSkill,
				Source:      src,
				Score:       m.Score + skillBonus,
			})
		}
	}

	addMarkdown := func(mdBonus int) {
		if hasColon {
			return
		}
		for i := range p.mdCmds {
			c := &p.mdCmds[i]
			if q != "" && (c.mask&qMask) != qMask {
				continue
			}
			score, ok := scoreCommand(q, c)
			if !ok {
				continue
			}
			if seenLabel[c.name] {
				continue
			}
			seenLabel[c.name] = true
			items = append(items, tui.CompletionItem{
				Label:       c.name,
				InsertText:  c.name,
				Description: c.desc,
				Kind:        tui.CompletionCommand,
				Source:      c.source,
				Score:       score + mdBonus,
			})
		}
	}

	addBuiltins := func(builtinBonus int) {
		if hasColon {
			return
		}
		for i := range p.builtins {
			c := &p.builtins[i]
			if q != "" && (c.mask&qMask) != qMask {
				continue
			}
			score, ok := scoreCommand(q, c)
			if !ok {
				continue
			}
			if seenLabel[c.name] {
				continue
			}
			seenLabel[c.name] = true
			items = append(items, tui.CompletionItem{
				Label:       c.name,
				InsertText:  c.name,
				Description: c.desc,
				Kind:        tui.CompletionCommand,
				Source:      c.source,
				Score:       score + builtinBonus,
			})
		}
	}

	if atStart {
		// Token 0 prioritizes built-in and Markdown commands, then skills.
		addBuiltins(250)
		addMarkdown(150)
		addSkills(50)
	} else {
		// Mid-prompt prioritizes skills (including name-colliding skills) over built-ins.
		addSkills(250)
		addMarkdown(60)
		addBuiltins(-200)
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].Score != items[j].Score {
			return items[i].Score > items[j].Score
		}
		return items[i].Label < items[j].Label
	})
	if len(items) > defaultMaxSlashResults {
		items = items[:defaultMaxSlashResults]
	}
	return items
}

func scoreCommand(q string, c *indexedCommand) (int, bool) {
	if q == "" {
		return 100, true
	}
	return tui.FuzzyMatchScore(q, c.lowName)
}

// CompleteFile returns fuzzy-matched workspace files and directories for prefix,
// honouring .gitignore/.gravityignore unless includeIgnored is true (TUI-21).
func (p *completionProvider) CompleteFile(prefix string, includeIgnored bool) []tui.CompletionItem {
	if p == nil || p.files == nil {
		return nil
	}
	return p.files.Match(prefix, includeIgnored, defaultMaxFileResults)
}

// ResolveInvokedSkills extracts every referenced `/skill` and `/plugin:skill`
// token in prompt and returns their resolved SKILL.md metadata for `<invoked_skills>`
// user-turn injection (TUI-20).
func (p *completionProvider) ResolveInvokedSkills(prompt string) ([]tui.InvokedSkill, error) {
	if p == nil || p.skills == nil {
		return nil, nil
	}
	resolved := p.skills.ResolvePrompt(prompt)
	if len(resolved) == 0 {
		return nil, nil
	}
	out := make([]tui.InvokedSkill, 0, len(resolved))
	for _, r := range resolved {
		out = append(out, tui.InvokedSkill{
			Token:       r.Token,
			Name:        r.Entry.Name,
			Namespace:   r.Entry.Namespace,
			Description: r.Entry.Description,
			Path:        r.Entry.Path,
		})
	}
	return out, nil
}

// AttachMentionedFiles extracts `@file` / `@dir` mentions from prompt and
// formats bounded, secret-redacted workspace attachments (TUI-21).
func (p *completionProvider) AttachMentionedFiles(prompt string, redactor *redact.Redactor, home string) (string, []tui.FileAttachmentResult, error) {
	if p == nil || p.ws == nil {
		return "", nil, nil
	}
	mentions := tui.ExtractFileMentions(prompt)
	if len(mentions) == 0 {
		return "", nil, nil
	}
	return tui.FormatFileAttachments(
		p.ws, redactor, mentions, home,
		tui.DefaultAttachmentFileBytes, tui.DefaultAttachmentTotalBytes,
	)
}
