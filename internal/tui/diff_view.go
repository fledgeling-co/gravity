package tui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/theme"
)

// Interactive scrollable unified `/diff` viewer modal (PRD v2 GIT-6, GIT-1,
// TUI-3, TUI-4, TUI-12, TUI-17, TUI-18).
//
// DiffView loads uncommitted workspace changes (staged + unstaged + untracked
// summary) using strictly read-only git commands, renders syntax-banded unified
// hunks in WCAG-AA light/dark or plain NO_COLOR, supports per-file
// expand/collapse, line/page scrolling, hunk navigation (`n`/`p`), and `c` to
// ask the model to draft a commit/PR summary (NEVER auto-committing per GIT-1).

// DiffHunk is one unified diff hunk belonging to a DiffFile.
type DiffHunk struct {
	Header string     // e.g. "@@ -10,6 +10,8 @@ func foo()"
	Staged bool       // true when hunk originates from the git index
	Lines  []DiffLine // context (' '), added ('+'), removed ('-')
}

// DiffFile describes uncommitted changes for a single workspace path.
type DiffFile struct {
	Path      string
	OldPath   string
	Status    string // "modified", "added", "deleted", "renamed", "untracked"
	Staged    bool
	Unstaged  bool
	Binary    bool
	SizeBytes int64 // populated for untracked file summaries
	Added     int
	Removed   int
	Hunks     []DiffHunk
	Collapsed bool
}

// DiffSnapshot is a point-in-time snapshot of uncommitted workspace changes.
type DiffSnapshot struct {
	Files          []DiffFile
	TotalAdded     int
	TotalRemoved   int
	StagedCount    int
	UnstagedCount  int
	UntrackedCount int
}

// DiffClosedMsg is emitted when the user closes DiffView with Esc/q/Ctrl+C.
type DiffClosedMsg struct{}

// DiffCommitDraftMsg is emitted when the user presses `c` to ask the model to
// draft a commit or PR summary for the current uncommitted changes. Pressing
// `c` NEVER runs `git commit` or mutates git state (GIT-1, GIT-6).
type DiffCommitDraftMsg struct {
	Snapshot DiffSnapshot
	Prompt   string
}

// DiffViewOption configures DiffView.
type DiffViewOption func(*diffViewConfig)

type diffViewConfig struct {
	caps    theme.Caps
	mode    theme.Mode
	hasCaps bool
	width   int
	height  int
	ascii   bool
	title   string
}

// WithDiffTheme configures DiffView's colour capabilities and light/dark mode.
func WithDiffTheme(caps theme.Caps, mode theme.Mode) DiffViewOption {
	return func(c *diffViewConfig) {
		c.caps = caps
		c.mode = mode
		c.hasCaps = true
	}
}

// WithDiffSize sets the initial viewport width and height in terminal cells.
func WithDiffSize(width, height int) DiffViewOption {
	return func(c *diffViewConfig) {
		c.width = width
		c.height = height
	}
}

// WithDiffASCII switches DiffView to ASCII-only indicators (TUI-12).
func WithDiffASCII(ascii bool) DiffViewOption {
	return func(c *diffViewConfig) { c.ascii = ascii }
}

// WithDiffTitle overrides the panel header title (default "diff").
func WithDiffTitle(title string) DiffViewOption {
	return func(c *diffViewConfig) { c.title = title }
}

// LoadGitDiff gathers uncommitted staged, unstaged, and untracked changes from
// dir using strictly read-only git commands (GIT-2, GIT-6). Diff text is
// scrubbed through default secret patterns and sanitized against terminal escapes.
func LoadGitDiff(ctx context.Context, dir string) (DiffSnapshot, error) {
	return LoadGitDiffWithRedactor(ctx, dir, nil)
}

// LoadGitDiffWithRedactor is LoadGitDiff using an optional workspace redactor
// (e.g. redactorFor(cwd)) layered on top of default secret patterns so `.env`
// and named env-var literals are also scrubbed in `/diff` (SEC-2, WS-6).
func LoadGitDiffWithRedactor(ctx context.Context, dir string, red *redact.Redactor) (DiffSnapshot, error) {
	if strings.TrimSpace(dir) == "" {
		var err error
		dir, err = os.Getwd()
		if err != nil {
			return DiffSnapshot{}, err
		}
	}
	topOut, err := runReadOnlyGit(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return DiffSnapshot{}, fmt.Errorf("not inside a git repository: %w", err)
	}
	top := strings.TrimSpace(topOut)
	if top == "" {
		return DiffSnapshot{}, fmt.Errorf("git rev-parse returned empty toplevel")
	}

	unstagedRaw, err := runReadOnlyGit(ctx, top, "diff", "--no-color", "--no-ext-diff", "--no-textconv", "--unified=3")
	if err != nil {
		return DiffSnapshot{}, fmt.Errorf("git diff: %w", err)
	}
	stagedRaw, err := runReadOnlyGit(ctx, top, "diff", "--cached", "--no-color", "--no-ext-diff", "--no-textconv", "--unified=3")
	if err != nil {
		return DiffSnapshot{}, fmt.Errorf("git diff --cached: %w", err)
	}
	statusRaw, err := runReadOnlyGit(ctx, top, "status", "--porcelain=v1", "-z", "-uall")
	if err != nil {
		return DiffSnapshot{}, fmt.Errorf("git status: %w", err)
	}

	stagedFiles := ParseUnifiedDiffWithRedactor(stagedRaw, true, red)
	unstagedFiles := ParseUnifiedDiffWithRedactor(unstagedRaw, false, red)
	untrackedFiles := parseUntrackedStatus(top, statusRaw)

	return MergeDiffFiles(stagedFiles, unstagedFiles, untrackedFiles), nil
}

// ParseUnifiedDiff parses standard `git diff --no-color` output into DiffFile
// records, redacting default secret patterns and preserving line numbers.
func ParseUnifiedDiff(raw string, staged bool) []DiffFile {
	return ParseUnifiedDiffWithRedactor(raw, staged, nil)
}

// ParseUnifiedDiffWithRedactor is ParseUnifiedDiff applying an optional custom
// redactor layered with default secret patterns (SEC-2).
func ParseUnifiedDiffWithRedactor(raw string, staged bool, red *redact.Redactor) []DiffFile {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	scrub := func(s string) string {
		if red != nil {
			s = red.Redact(s)
		}
		return redact.Redact(s)
	}
	var files []DiffFile
	var cur *DiffFile
	var curHunk *DiffHunk
	oldLine, newLine := 0, 0

	flushHunk := func() {
		if cur != nil && curHunk != nil {
			cur.Hunks = append(cur.Hunks, *curHunk)
		}
		curHunk = nil
	}
	flushFile := func() {
		flushHunk()
		if cur != nil && cur.Path != "" {
			if cur.Status == "" {
				cur.Status = "modified"
			}
			files = append(files, *cur)
		}
		cur = nil
	}

	for _, line := range strings.Split(strings.TrimSuffix(raw, "\n"), "\n") {
		if strings.HasPrefix(line, "diff --git ") {
			flushFile()
			oldP, newP := parseDiffGitPaths(line)
			cur = &DiffFile{
				Path:     newP,
				OldPath:  oldP,
				Staged:   staged,
				Unstaged: !staged,
			}
			continue
		}
		if cur == nil {
			continue
		}
		switch {
		case strings.HasPrefix(line, "new file mode "):
			cur.Status = "added"
		case strings.HasPrefix(line, "deleted file mode "):
			cur.Status = "deleted"
		case strings.HasPrefix(line, "rename from "):
			cur.OldPath = strings.TrimPrefix(line, "rename from ")
			cur.Status = "renamed"
		case strings.HasPrefix(line, "rename to "):
			cur.Path = strings.TrimPrefix(line, "rename to ")
			cur.Status = "renamed"
		case strings.HasPrefix(line, "Binary files ") || line == "GIT binary patch":
			cur.Binary = true
		case strings.HasPrefix(line, "--- "):
			if p := strings.TrimPrefix(line, "--- "); p != "/dev/null" {
				cur.OldPath = strings.TrimPrefix(p, "a/")
			}
		case strings.HasPrefix(line, "+++ "):
			if p := strings.TrimPrefix(line, "+++ "); p != "/dev/null" {
				cur.Path = strings.TrimPrefix(p, "b/")
			}
		case strings.HasPrefix(line, "@@ "):
			flushHunk()
			o, n := parseHunkStart(line)
			oldLine, newLine = o, n
			curHunk = &DiffHunk{
				Header: sanitizeDiffCodeLine(scrub(line)),
				Staged: staged,
			}
		case curHunk != nil:
			if strings.HasPrefix(line, "+") {
				curHunk.Lines = append(curHunk.Lines, DiffLine{
					Kind: '+',
					New:  newLine,
					Text: scrub(line[1:]),
				})
				newLine++
				cur.Added++
			} else if strings.HasPrefix(line, "-") {
				curHunk.Lines = append(curHunk.Lines, DiffLine{
					Kind: '-',
					Old:  oldLine,
					Text: scrub(line[1:]),
				})
				oldLine++
				cur.Removed++
			} else if strings.HasPrefix(line, " ") {
				curHunk.Lines = append(curHunk.Lines, DiffLine{
					Kind: ' ',
					Old:  oldLine,
					New:  newLine,
					Text: scrub(line[1:]),
				})
				oldLine++
				newLine++
			} else if strings.HasPrefix(line, `\ `) {
				curHunk.Lines = append(curHunk.Lines, DiffLine{
					Kind: ' ',
					Text: line,
				})
			}
		}
	}
	flushFile()
	return files
}

// MergeDiffFiles combines staged, unstaged, and untracked files into one
// DiffSnapshot with accurate aggregate counts.
func MergeDiffFiles(staged, unstaged, untracked []DiffFile) DiffSnapshot {
	byPath := map[string]int{}
	var merged []DiffFile

	addOrMerge := func(f DiffFile) {
		if idx, exists := byPath[f.Path]; exists {
			dst := &merged[idx]
			dst.Staged = dst.Staged || f.Staged
			dst.Unstaged = dst.Unstaged || f.Unstaged
			dst.Binary = dst.Binary || f.Binary
			dst.Added += f.Added
			dst.Removed += f.Removed
			dst.Hunks = append(dst.Hunks, f.Hunks...)
			if dst.OldPath == "" {
				dst.OldPath = f.OldPath
			}
			return
		}
		byPath[f.Path] = len(merged)
		merged = append(merged, f)
	}

	for _, f := range staged {
		addOrMerge(f)
	}
	for _, f := range unstaged {
		addOrMerge(f)
	}
	for _, f := range untracked {
		if _, exists := byPath[f.Path]; !exists {
			byPath[f.Path] = len(merged)
			merged = append(merged, f)
		}
	}

	snap := DiffSnapshot{Files: merged}
	for _, f := range snap.Files {
		snap.TotalAdded += f.Added
		snap.TotalRemoved += f.Removed
		if f.Status == "untracked" {
			snap.UntrackedCount++
			continue
		}
		if f.Staged {
			snap.StagedCount++
		}
		if f.Unstaged {
			snap.UnstagedCount++
		}
	}
	return snap
}

func parseUntrackedStatus(repoRoot, statusZ string) []DiffFile {
	if statusZ == "" {
		return nil
	}
	var out []DiffFile
	records := strings.Split(statusZ, "\x00")
	// git status --porcelain=v1 -z terminates every record with NUL, so the
	// last split element is empty unless output was truncated at the byte cap.
	limit := len(records)
	if !strings.HasSuffix(statusZ, "\x00") && limit > 0 {
		limit--
	}
	for i := 0; i < limit; i++ {
		rec := records[i]
		if len(rec) < 4 {
			continue
		}
		if rec[0] == 'R' || rec[0] == 'C' || rec[1] == 'R' || rec[1] == 'C' {
			i++
			continue
		}
		if rec[0] == '?' && rec[1] == '?' && rec[2] == ' ' {
			rel := rec[3:]
			var size int64
			if fi, err := os.Lstat(filepath.Join(repoRoot, filepath.FromSlash(rel))); err == nil && fi.Mode().IsRegular() {
				size = fi.Size()
			}
			out = append(out, DiffFile{
				Path:      rel,
				Status:    "untracked",
				Unstaged:  true,
				SizeBytes: size,
			})
		}
	}
	return out
}

func parseDiffGitPaths(header string) (oldPath, newPath string) {
	rest := strings.TrimPrefix(header, "diff --git ")
	// Standard git format: "a/<old> b/<new>" (quoted if special chars).
	parts := strings.SplitN(rest, " b/", 2)
	if len(parts) == 2 {
		oldP := strings.TrimPrefix(strings.Trim(parts[0], `"`), "a/")
		newP := strings.Trim(parts[1], `"`)
		return oldP, newP
	}
	fields := strings.Fields(rest)
	if len(fields) >= 2 {
		return strings.TrimPrefix(fields[0], "a/"), strings.TrimPrefix(fields[1], "b/")
	}
	return rest, rest
}

func parseHunkStart(header string) (oldStart, newStart int) {
	// Format: "@@ -oldStart[,oldCount] +newStart[,newCount] @@ ..."
	oldStart, newStart = 1, 1
	parts := strings.Fields(header)
	for _, tok := range parts {
		if strings.HasPrefix(tok, "-") && len(tok) > 1 {
			num := strings.SplitN(tok[1:], ",", 2)[0]
			if n, err := strconv.Atoi(num); err == nil {
				oldStart = n
			}
		} else if strings.HasPrefix(tok, "+") && len(tok) > 1 {
			num := strings.SplitN(tok[1:], ",", 2)[0]
			if n, err := strconv.Atoi(num); err == nil {
				newStart = n
			}
		}
	}
	return oldStart, newStart
}

const (
	// Hard memory ceilings for read-only git inspection in /diff (PERF-4).
	maxReadOnlyGitStdoutBytes = 4 << 20 // 4 MiB
	maxReadOnlyGitStderrBytes = 64 << 10
	diffLoadTimeout           = 10 * time.Second
)

// readOnlyGitHardenedFlags neutralize repo-local hooks, fsmonitor daemons,
// external diff drivers, pagers, SSH commands, and attribute files when
// inspecting an untrusted workspace.
var readOnlyGitHardenedFlags = []string{
	"-c", "core.fsmonitor=false",
	"-c", "core.hooksPath=/dev/null",
	"-c", "diff.external=",
	"-c", "core.pager=cat",
	"-c", "core.sshCommand=false",
	"-c", "core.attributesFile=/dev/null",
}

func readOnlyGitArgs(dir string, args ...string) []string {
	full := make([]string, 0, len(readOnlyGitHardenedFlags)+2+len(args))
	full = append(full, readOnlyGitHardenedFlags...)
	full = append(full, "-C", dir)
	full = append(full, args...)
	return full
}

func readOnlyGitEnv() []string {
	return append(allowlistedStatuslineEnv(), "GIT_TERMINAL_PROMPT=0")
}

func runReadOnlyGit(ctx context.Context, dir string, args ...string) (string, error) {
	return runReadOnlyGitWithLimit(ctx, dir, maxReadOnlyGitStdoutBytes, maxReadOnlyGitStderrBytes, args...)
}

func runReadOnlyGitWithLimit(ctx context.Context, dir string, stdoutLimit, stderrLimit int, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", readOnlyGitArgs(dir, args...)...)
	cmd.Env = readOnlyGitEnv()
	out := limitedBuffer{limit: stdoutLimit}
	errBuf := limitedBuffer{limit: stderrLimit}
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errBuf.String())
		if msg != "" {
			return "", fmt.Errorf("%s: %w", msg, err)
		}
		return "", err
	}
	return out.String(), nil
}

// diffLoadedMsg delivers the result of loading `/diff` asynchronously off the
// Bubble Tea Update loop.
type diffLoadedMsg struct {
	snap DiffSnapshot
	err  error
}

func loadDiffCmd(cwd string, red *redact.Redactor) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), diffLoadTimeout)
		defer cancel()
		snap, err := LoadGitDiffWithRedactor(ctx, cwd, red)
		return diffLoadedMsg{snap: snap, err: err}
	}
}

// ---------------------------------------------------------------------------
// DiffView — Interactive Scrollable Bubble Tea Modal (GIT-6)
// ---------------------------------------------------------------------------

type diffRowKind int

const (
	diffRowFileHeader diffRowKind = iota
	diffRowHunkHeader
	diffRowLine
	diffRowNotice
)

type diffRow struct {
	kind    diffRowKind
	fileIdx int
	hunkIdx int
	lineIdx int
	notice  string
}

// DiffView is an interactive scrollable unified diff modal implementing tea.Model.
type DiffView struct {
	snap   DiffSnapshot
	caps   theme.Caps
	mode   theme.Mode
	st     theme.Styles
	w, h   int
	ascii  bool
	title  string
	rows   []diffRow
	cursor int
	scroll int
	closed bool
}

// NewDiffView builds an interactive DiffView over snap.
func NewDiffView(snap DiffSnapshot, opts ...DiffViewOption) DiffView {
	cfg := diffViewConfig{
		mode:   theme.ModeAuto,
		width:  80,
		height: 24,
		title:  "diff",
	}
	for _, o := range opts {
		if o != nil {
			o(&cfg)
		}
	}
	if !cfg.hasCaps {
		cfg.caps = theme.Detect()
	}
	// Copy slice so per-file Collapse toggles never mutate caller's snapshot.
	filesCopy := make([]DiffFile, len(snap.Files))
	copy(filesCopy, snap.Files)
	snap.Files = filesCopy

	d := DiffView{
		snap:  snap,
		caps:  cfg.caps,
		mode:  cfg.mode,
		st:    theme.NewStylesForMode(cfg.caps, cfg.mode),
		w:     cfg.width,
		h:     cfg.height,
		ascii: cfg.ascii,
		title: cfg.title,
	}
	d.rebuildRows()
	return d
}

// NewDiffViewFromRepo loads uncommitted git changes from dir and opens a DiffView.
func NewDiffViewFromRepo(ctx context.Context, dir string, opts ...DiffViewOption) (DiffView, error) {
	return NewDiffViewFromRepoWithRedactor(ctx, dir, nil, opts...)
}

// NewDiffViewFromRepoWithRedactor loads uncommitted git changes scrubbed with
// red (e.g. workspace .env literals) and opens a DiffView (SEC-2, GIT-6).
func NewDiffViewFromRepoWithRedactor(ctx context.Context, dir string, red *redact.Redactor, opts ...DiffViewOption) (DiffView, error) {
	snap, err := LoadGitDiffWithRedactor(ctx, dir, red)
	if err != nil {
		return DiffView{}, err
	}
	return NewDiffView(snap, opts...), nil
}

// Init implements tea.Model.
func (d DiffView) Init() tea.Cmd { return nil }

// Closed reports whether the user closed the modal.
func (d DiffView) Closed() bool { return d.closed }

// Snapshot returns the current DiffSnapshot (including file collapse state).
func (d DiffView) Snapshot() DiffSnapshot { return d.snap }

// Cursor returns the currently highlighted flattened row index.
func (d DiffView) Cursor() int { return d.cursor }

// ScrollOffset returns the first visible flattened row index.
func (d DiffView) ScrollOffset() int { return d.scroll }

// RowCount returns the total number of currently visible flattened rows.
func (d DiffView) RowCount() int { return len(d.rows) }

// FileCollapsed reports whether file index idx is collapsed.
func (d DiffView) FileCollapsed(idx int) bool {
	if idx < 0 || idx >= len(d.snap.Files) {
		return false
	}
	return d.snap.Files[idx].Collapsed
}

// ToggleFile flips the expand/collapse state for file index idx and keeps the
// cursor anchored on that file's header.
func (d *DiffView) ToggleFile(idx int) {
	if idx < 0 || idx >= len(d.snap.Files) {
		return
	}
	d.snap.Files[idx].Collapsed = !d.snap.Files[idx].Collapsed
	d.rebuildRows()
	for i, r := range d.rows {
		if r.kind == diffRowFileHeader && r.fileIdx == idx {
			d.cursor = i
			break
		}
	}
	d.ensureCursorVisible()
}

// NextHunk moves the cursor to the next hunk header (or next file header when
// no hunks exist), wrapping cleanly at the end.
func (d *DiffView) NextHunk() {
	if len(d.rows) == 0 {
		return
	}
	target := d.findTargetRow(d.cursor+1, 1, diffRowHunkHeader)
	if target < 0 {
		target = d.findTargetRow(d.cursor+1, 1, diffRowFileHeader)
	}
	if target >= 0 {
		d.cursor = target
		d.ensureCursorVisible()
	}
}

// PrevHunk moves the cursor to the previous hunk header (or previous file
// header when no hunks exist), wrapping cleanly at the start.
func (d *DiffView) PrevHunk() {
	if len(d.rows) == 0 {
		return
	}
	target := d.findTargetRow(d.cursor-1, -1, diffRowHunkHeader)
	if target < 0 {
		target = d.findTargetRow(d.cursor-1, -1, diffRowFileHeader)
	}
	if target >= 0 {
		d.cursor = target
		d.ensureCursorVisible()
	}
}

func (d DiffView) findTargetRow(start, step int, kind diffRowKind) int {
	n := len(d.rows)
	if n == 0 {
		return -1
	}
	for off := 0; off < n; off++ {
		idx := ((start+off*step)%n + n) % n
		if d.rows[idx].kind == kind {
			return idx
		}
	}
	return -1
}

// Update implements tea.Model.
func (d DiffView) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m := msg.(type) {
	case tea.WindowSizeMsg:
		if m.Width > 0 {
			d.w = m.Width
		}
		if m.Height > 0 {
			d.h = m.Height
		}
		d.ensureCursorVisible()
		return d, nil
	case tea.KeyMsg:
		return d.handleKey(m)
	}
	return d, nil
}

func (d DiffView) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc, tea.KeyCtrlC:
		d.closed = true
		return d, func() tea.Msg { return DiffClosedMsg{} }
	case tea.KeyDown:
		d.move(1)
		return d, nil
	case tea.KeyUp:
		d.move(-1)
		return d, nil
	case tea.KeyPgDown, tea.KeyCtrlD, tea.KeyCtrlF:
		d.move(d.viewportBodyRows())
		return d, nil
	case tea.KeyPgUp, tea.KeyCtrlU, tea.KeyCtrlB:
		d.move(-d.viewportBodyRows())
		return d, nil
	case tea.KeyHome:
		d.cursor = 0
		d.ensureCursorVisible()
		return d, nil
	case tea.KeyEnd:
		if len(d.rows) > 0 {
			d.cursor = len(d.rows) - 1
		}
		d.ensureCursorVisible()
		return d, nil
	case tea.KeyEnter, tea.KeySpace, tea.KeyTab:
		if len(d.rows) > 0 && d.cursor < len(d.rows) {
			d.ToggleFile(d.rows[d.cursor].fileIdx)
		}
		return d, nil
	case tea.KeyRunes:
		if len(msg.Runes) == 1 {
			switch msg.Runes[0] {
			case 'q':
				d.closed = true
				return d, func() tea.Msg { return DiffClosedMsg{} }
			case 'j':
				d.move(1)
				return d, nil
			case 'k':
				d.move(-1)
				return d, nil
			case 'g':
				d.cursor = 0
				d.ensureCursorVisible()
				return d, nil
			case 'G':
				if len(d.rows) > 0 {
					d.cursor = len(d.rows) - 1
				}
				d.ensureCursorVisible()
				return d, nil
			case 'n':
				d.NextHunk()
				return d, nil
			case 'p':
				d.PrevHunk()
				return d, nil
			case 'e':
				d.setAllCollapsed(false)
				return d, nil
			case 'z', 'E':
				d.setAllCollapsed(true)
				return d, nil
			case 'c':
				if len(d.snap.Files) == 0 {
					return d, nil
				}
				snapCopy := d.snap
				prompt := buildCommitDraftPrompt(snapCopy)
				return d, func() tea.Msg {
					return DiffCommitDraftMsg{Snapshot: snapCopy, Prompt: prompt}
				}
			}
		}
	}
	return d, nil
}

func (d *DiffView) setAllCollapsed(collapsed bool) {
	curFile := -1
	if len(d.rows) > 0 && d.cursor >= 0 && d.cursor < len(d.rows) {
		curFile = d.rows[d.cursor].fileIdx
	}
	for i := range d.snap.Files {
		d.snap.Files[i].Collapsed = collapsed
	}
	d.rebuildRows()
	if curFile >= 0 {
		for i, r := range d.rows {
			if r.kind == diffRowFileHeader && r.fileIdx == curFile {
				d.cursor = i
				break
			}
		}
	}
	d.ensureCursorVisible()
}

func (d *DiffView) move(delta int) {
	if len(d.rows) == 0 {
		d.cursor = 0
		d.scroll = 0
		return
	}
	d.cursor += delta
	if d.cursor < 0 {
		d.cursor = 0
	}
	if d.cursor >= len(d.rows) {
		d.cursor = len(d.rows) - 1
	}
	d.ensureCursorVisible()
}

func (d *DiffView) rebuildRows() {
	d.rows = d.rows[:0]
	for fi, f := range d.snap.Files {
		d.rows = append(d.rows, diffRow{kind: diffRowFileHeader, fileIdx: fi})
		if f.Collapsed {
			continue
		}
		if f.Status == "untracked" {
			note := "untracked file"
			if f.SizeBytes > 0 {
				note = fmt.Sprintf("untracked file (%d bytes)", f.SizeBytes)
			}
			d.rows = append(d.rows, diffRow{kind: diffRowNotice, fileIdx: fi, notice: note})
			continue
		}
		if f.Binary {
			d.rows = append(d.rows, diffRow{kind: diffRowNotice, fileIdx: fi, notice: "binary file differs"})
			continue
		}
		if len(f.Hunks) == 0 {
			d.rows = append(d.rows, diffRow{kind: diffRowNotice, fileIdx: fi, notice: f.Status + " (no text hunks)"})
			continue
		}
		for hi, h := range f.Hunks {
			d.rows = append(d.rows, diffRow{kind: diffRowHunkHeader, fileIdx: fi, hunkIdx: hi})
			for li := range h.Lines {
				d.rows = append(d.rows, diffRow{kind: diffRowLine, fileIdx: fi, hunkIdx: hi, lineIdx: li})
			}
		}
	}
	if d.cursor >= len(d.rows) {
		d.cursor = max0(len(d.rows) - 1)
	}
	d.ensureCursorVisible()
}

func (d DiffView) panelWidth() int {
	if d.w < 40 {
		return 80
	}
	return d.w
}

func (d DiffView) viewportBodyRows() int {
	h := d.h
	if h <= 0 {
		h = 24
	}
	// Panel chrome: top border (1) + summary line (1) + bottom border (1) = 3 lines.
	rows := h - 3
	if rows < 3 {
		rows = 3
	}
	return rows
}

func (d *DiffView) ensureCursorVisible() {
	win := d.viewportBodyRows()
	if d.cursor < d.scroll {
		d.scroll = d.cursor
	}
	if d.cursor >= d.scroll+win {
		d.scroll = d.cursor - win + 1
	}
	maxScroll := max0(len(d.rows) - win)
	if d.scroll > maxScroll {
		d.scroll = maxScroll
	}
	if d.scroll < 0 {
		d.scroll = 0
	}
}

// View implements tea.Model, rendering a bordered WCAG-AA light/dark & NO_COLOR
// safe unified diff viewer fitting strictly within the terminal viewport.
func (d DiffView) View() string {
	w := d.panelWidth()
	inner := w - 4
	win := d.viewportBodyRows()

	right := fmt.Sprintf("%d files  +%d -%d", len(d.snap.Files), d.snap.TotalAdded, d.snap.TotalRemoved)
	if len(d.snap.Files) == 1 {
		right = fmt.Sprintf("1 file  +%d -%d", d.snap.TotalAdded, d.snap.TotalRemoved)
	}

	var body []string
	summary := d.formatSummaryBar()
	body = append(body, d.st.Dim.Render(truncatePlain(summary, inner)))

	if len(d.rows) == 0 {
		body = append(body, d.st.Dim.Render("working tree clean — no uncommitted changes"))
		return renderPanelBox(w, d.st, d.title, "clean", "esc close", body)
	}

	addBand, delBand, addStat, delStat := d.diffStyles()

	start := d.scroll
	if start < 0 {
		start = 0
	}
	end := start + win
	if end > len(d.rows) {
		end = len(d.rows)
	}
	for i := start; i < end; i++ {
		r := d.rows[i]
		selected := i == d.cursor
		body = append(body, d.renderRow(r, selected, inner, addBand, delBand, addStat, delStat))
	}

	bottom := "j/k scroll · enter toggle · n/p hunk · c draft commit · esc close"
	if w < 90 {
		bottom = "j/k · enter fold · n/p hunk · c draft · esc"
	}
	if len(d.rows) > win {
		bottom = fmt.Sprintf("%d/%d · ", d.cursor+1, len(d.rows)) + bottom
	}
	return renderPanelBox(w, d.st, d.title, right, bottom, body)
}

func (d DiffView) formatSummaryBar() string {
	var parts []string
	if d.snap.StagedCount > 0 {
		parts = append(parts, fmt.Sprintf("%d staged", d.snap.StagedCount))
	}
	if d.snap.UnstagedCount > 0 {
		parts = append(parts, fmt.Sprintf("%d unstaged", d.snap.UnstagedCount))
	}
	if d.snap.UntrackedCount > 0 {
		parts = append(parts, fmt.Sprintf("%d untracked", d.snap.UntrackedCount))
	}
	if len(parts) == 0 {
		return "no uncommitted changes"
	}
	return strings.Join(parts, " · ")
}

func (d DiffView) diffStyles() (addBand, delBand, addStat, delStat lipgloss.Style) {
	if d.caps.NoColor {
		plain := lipgloss.NewStyle()
		return plain, plain, plain, plain
	}
	if theme.ResolveMode(d.mode) == theme.ModeLight {
		return lipgloss.NewStyle().Foreground(theme.LightDiffAdd.Lip()).Background(theme.LightDiffAddBG.Lip()),
			lipgloss.NewStyle().Foreground(theme.LightDiffRemove.Lip()).Background(theme.LightDiffRemoveBG.Lip()),
			lipgloss.NewStyle().Foreground(theme.LightOK.Lip()),
			lipgloss.NewStyle().Foreground(theme.LightDanger.Lip())
	}
	return lipgloss.NewStyle().Foreground(theme.DiffAdd.Lip()).Background(theme.DiffAddBG.Lip()),
		lipgloss.NewStyle().Foreground(theme.DiffRemove.Lip()).Background(theme.DiffRemoveBG.Lip()),
		lipgloss.NewStyle().Foreground(theme.OK.Lip()),
		lipgloss.NewStyle().Foreground(theme.Danger.Lip())
}

func (d DiffView) renderRow(r diffRow, selected bool, inner int, addBand, delBand, addStat, delStat lipgloss.Style) string {
	cursor := "  "
	if selected {
		if d.ascii {
			cursor = "> "
		} else {
			cursor = "❯ "
		}
	}
	cursorRendered := cursor
	if selected {
		cursorRendered = d.st.Accent.Render(cursor)
	}

	switch r.kind {
	case diffRowFileHeader:
		f := d.snap.Files[r.fileIdx]
		fold := "▾ "
		if f.Collapsed {
			fold = "▸ "
		}
		if d.ascii {
			fold = "v "
			if f.Collapsed {
				fold = "> "
			}
		}
		badge := formatFileScopeBadge(f)
		pathStr := sanitizePickerText(f.Path)
		if f.Status == "renamed" && f.OldPath != "" && f.OldPath != f.Path {
			pathStr = sanitizePickerText(f.OldPath) + " -> " + pathStr
		}
		statsPlain := fmt.Sprintf("+%d -%d", f.Added, f.Removed)
		if f.Status == "untracked" {
			statsPlain = "new"
		} else if f.Binary {
			statsPlain = "binary"
		}
		availPath := inner - 2 - lipgloss.Width(fold) - lipgloss.Width(badge) - 2 - lipgloss.Width(statsPlain) - 2
		if availPath < 12 {
			availPath = 12
		}
		pathCell := truncatePlain(pathStr, availPath)
		var statsStyled string
		if f.Status == "untracked" || f.Binary {
			statsStyled = d.st.Dim.Render(statsPlain)
		} else {
			statsStyled = addStat.Render(fmt.Sprintf("+%d", f.Added)) + " " + delStat.Render(fmt.Sprintf("-%d", f.Removed))
		}
		nameStyled := d.st.Text.Render(pathCell)
		if selected {
			nameStyled = d.st.Strong.Render(pathCell)
		}
		return cursorRendered + d.st.Accent.Render(fold) + nameStyled + "  " + d.st.Dim.Render(badge) + "  " + statsStyled

	case diffRowHunkHeader:
		h := d.snap.Files[r.fileIdx].Hunks[r.hunkIdx]
		tag := ""
		if d.snap.Files[r.fileIdx].Staged && d.snap.Files[r.fileIdx].Unstaged {
			if h.Staged {
				tag = "[staged] "
			} else {
				tag = "[unstaged] "
			}
		}
		hdr := truncatePlain(tag+sanitizeDiffCodeLine(h.Header), inner-2)
		if selected {
			return cursorRendered + d.st.Strong.Render(hdr)
		}
		return cursorRendered + d.st.Accent.Render(hdr)

	case diffRowNotice:
		return cursorRendered + d.st.Dim.Render(truncatePlain("  "+sanitizePickerText(r.notice), inner-2))

	case diffRowLine:
		dl := d.snap.Files[r.fileIdx].Hunks[r.hunkIdx].Lines[r.lineIdx]
		num := dl.New
		if dl.Kind == '-' {
			num = dl.Old
		}
		numStr := "     "
		if num > 0 {
			numStr = fmt.Sprintf("%4d ", num)
		}
		code := sanitizeDiffCodeLine(dl.Text)
		raw := fmt.Sprintf("%s%c %s", numStr, dl.Kind, code)
		bandW := inner - 2
		if lipgloss.Width(raw) > bandW {
			raw = ansi.Truncate(raw, bandW, "…")
		}
		raw += strings.Repeat(" ", max0(bandW-lipgloss.Width(raw)))
		switch dl.Kind {
		case '+':
			return cursorRendered + addBand.Render(raw)
		case '-':
			return cursorRendered + delBand.Render(raw)
		default:
			if selected {
				return cursorRendered + d.st.Text.Render(raw)
			}
			return cursorRendered + d.st.Dim.Render(raw)
		}
	}
	return ""
}

func formatFileScopeBadge(f DiffFile) string {
	if f.Status == "untracked" {
		return "[untracked]"
	}
	scope := "unstaged"
	if f.Staged && f.Unstaged {
		scope = "staged+unstaged"
	} else if f.Staged {
		scope = "staged"
	}
	if f.Status != "" && f.Status != "modified" {
		return "[" + sanitizePickerText(f.Status) + " · " + scope + "]"
	}
	return "[" + scope + "]"
}

// buildCommitDraftPrompt creates a concise, redacted prompt asking the model to
// draft a commit/PR summary without running git commit (GIT-1, GIT-6).
func buildCommitDraftPrompt(snap DiffSnapshot) string {
	var b strings.Builder
	b.WriteString("Draft a concise commit message and PR summary for these uncommitted changes (do NOT run git commit or git push):\n")
	fmt.Fprintf(&b, "Totals: %d file(s), +%d -%d\n", len(snap.Files), snap.TotalAdded, snap.TotalRemoved)
	const maxFiles = 30
	for i, f := range snap.Files {
		if i >= maxFiles {
			fmt.Fprintf(&b, "... and %d more file(s)\n", len(snap.Files)-maxFiles)
			break
		}
		fmt.Fprintf(&b, "- %s (%s, +%d -%d)\n", sanitizePickerText(f.Path), formatFileScopeBadge(f), f.Added, f.Removed)
	}
	return b.String()
}

// sanitizeDiffCodeLine strips all 7-bit and 8-bit ANSI/OSC/CSI/DCS/C0/C1/DEL
// and bidi escapes while preserving leading and internal code indentation.
func sanitizeDiffCodeLine(s string) string { return sanitizeTerminal(s, diffCodeLineOpts) }

// diffCodeLineOpts keeps code indentation: tabs expand, CR/LF become spaces,
// invalid UTF-8 is dropped.
var diffCodeLineOpts = sanitizeOpts{Newline: " ", CR: " ", Tab: "    "}
