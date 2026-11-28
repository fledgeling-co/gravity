package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/fledgeling-co/gravity/internal/account"
	"github.com/fledgeling-co/gravity/internal/cli"
	gctx "github.com/fledgeling-co/gravity/internal/ctx"
	"github.com/fledgeling-co/gravity/internal/edit"
	"github.com/fledgeling-co/gravity/internal/errs"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/prompt"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/session"
	"github.com/fledgeling-co/gravity/internal/theme"
	"github.com/fledgeling-co/gravity/internal/tools"
	"github.com/fledgeling-co/gravity/internal/tui"
)

// Wave 1A CLI & TUI Session Management (SESS-8, SESS-9, SESS-10).
//
// cmdSessionsV2 implements the full `gty sessions` subcommand surface:
//   list | describe | resume | fork | search | delete | archive | unarchive | export | import
// without colliding with legacy cmdSessions in dispatch.go until Wave 1
// Integration swaps the hub router.
//
// sessionManagerAdapter implements the Phase 0 frozen tui.SessionManager
// contract over tuiConvo and an explicit sessions root, testable standalone.

// sessionResumeLauncher launches an interactive session for `gty sessions resume`.
type sessionResumeLauncher func(root, cwd string, target session.Summary) int

// cmdSessionsV2 dispatches `gty sessions <subcommand>` against session.DefaultRoot().
func cmdSessionsV2(inv cli.Invocation, w io.Writer) int {
	cwd, _ := os.Getwd()
	return cmdSessionsV2In(session.DefaultRoot(), cwd, inv, w, os.Stderr, launchResumedSessionTUI)
}

// cmdSessionsV2In executes `gty sessions <subcommand>` against an explicit root,
// cwd, writers, and resume launcher (used directly in unit tests).
func cmdSessionsV2In(root, cwd string, inv cli.Invocation, w, errW io.Writer, launcher sessionResumeLauncher) int {
	switch inv.Command {
	case "list", "":
		return cmdSessionsV2List(root, cwd, inv, w, errW)
	case "describe":
		return cmdSessionsV2Describe(root, cwd, inv, w, errW)
	case "resume":
		return cmdSessionsV2Resume(root, cwd, inv, w, errW, launcher)
	case "fork":
		return cmdSessionsV2Fork(root, cwd, inv, w, errW)
	case "search":
		return cmdSessionsV2Search(root, cwd, inv, w, errW)
	case "delete":
		return cmdSessionsV2Delete(root, cwd, inv, w, errW)
	case "archive":
		return cmdSessionsV2Archive(root, cwd, inv, true, w, errW)
	case "unarchive":
		return cmdSessionsV2Archive(root, cwd, inv, false, w, errW)
	case "export":
		return cmdSessionsV2Export(root, cwd, inv, w, errW)
	case "import":
		return cmdSessionsV2Import(root, inv, w, errW)
	default:
		fmt.Fprintf(errW, "gty sessions: unknown subcommand %q (use list, describe, resume, fork, search, delete, archive, unarchive, export, or import)\n", inv.Command)
		return outcome.ExitUsage
	}
}

func cmdSessionsV2List(root, cwd string, inv cli.Invocation, w, errW io.Writer) int {
	q := session.Query{
		IncludeArchived: inv.Bools["archived"] || inv.Bools["all"],
		OnlyArchived:    inv.Bools["only-archived"],
		Branch:          inv.Flags["branch"],
		Text:            inv.Flags["query"],
		SortBy:          session.SortField(inv.Flags["sort"]),
	}
	if inv.Bools["cwd"] || inv.Bools["here"] {
		q.WorkDir = cwd
	} else if dir := inv.Flags["workdir"]; dir != "" {
		q.WorkDir = dir
	}
	if limStr := inv.Flags["limit"]; limStr != "" {
		n, err := strconv.Atoi(strings.TrimSpace(limStr))
		if err != nil || n < 0 {
			fmt.Fprintf(errW, "gty sessions list: --limit must be a non-negative integer, got %q\n", limStr)
			return outcome.ExitUsage
		}
		q.Limit = n
	}

	list, err := session.List(root, q)
	if err != nil {
		fmt.Fprintln(errW, "gty:", err)
		return outcome.ExitError
	}
	if len(list) == 0 {
		fmt.Fprintln(w, "no sessions yet")
		return outcome.ExitDone
	}
	for _, s := range list {
		title := session.SanitizeWindowTitle(s.Title)
		if title == "" {
			title = "-"
		}
		branch := session.SanitizeWindowTitle(s.GitBranch)
		if branch == "" {
			branch = "-"
		}
		out := session.SanitizeWindowTitle(s.Outcome)
		if out == "" {
			out = "open"
		}
		flags := ""
		if s.Archived {
			flags = " [archived]"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%dt\t%s\t%s%s\n",
			s.ID, title, branch, s.Turns, out, session.SanitizeWindowTitle(s.WorkDir), flags)
	}
	return outcome.ExitDone
}

func cmdSessionsV2Describe(root, cwd string, inv cli.Invocation, w, errW io.Writer) int {
	if len(inv.Positionals) == 0 {
		fmt.Fprintln(errW, "gty sessions describe: needs a session id or title")
		return outcome.ExitUsage
	}
	sum, err := session.ResolveSession(root, cwd, inv.Positionals[0])
	if err != nil {
		fmt.Fprintln(errW, "gty:", err)
		return outcome.ExitError
	}
	fmt.Fprintf(w, "id:       %s\n", sum.ID)
	fmt.Fprintf(w, "schema:   v%d\n", sum.Schema)
	if sum.Title != "" {
		fmt.Fprintf(w, "title:    %s\n", session.SanitizeWindowTitle(sum.Title))
	}
	if sum.WorkDir != "" {
		fmt.Fprintf(w, "workdir:  %s\n", session.SanitizeWindowTitle(sum.WorkDir))
	}
	if sum.GitBranch != "" {
		fmt.Fprintf(w, "branch:   %s\n", session.SanitizeWindowTitle(sum.GitBranch))
	}
	fmt.Fprintf(w, "turns:    %d\n", sum.Turns)
	fmt.Fprintf(w, "events:   %d\n", sum.Events)
	if sum.Outcome != "" {
		fmt.Fprintf(w, "outcome:  %s\n", session.SanitizeWindowTitle(sum.Outcome))
	}
	fmt.Fprintf(w, "archived: %v\n", sum.Archived)
	fmt.Fprintf(w, "settled:  %v\n", sum.Settled)
	if !sum.SnoozedUntil.IsZero() {
		fmt.Fprintf(w, "snoozed:  %s\n", sum.SnoozedUntil.UTC().Format(time.RFC3339))
	}
	if !sum.UpdatedAt.IsZero() {
		fmt.Fprintf(w, "updated:  %s\n", sum.UpdatedAt.UTC().Format(time.RFC3339))
	}
	return outcome.ExitDone
}

func cmdSessionsV2Resume(root, cwd string, inv cli.Invocation, w, errW io.Writer, launcher sessionResumeLauncher) int {
	var target session.Summary
	if len(inv.Positionals) > 0 {
		sum, err := session.ResolveSession(root, cwd, inv.Positionals[0])
		if err != nil {
			fmt.Fprintln(errW, "gty:", err)
			return outcome.ExitError
		}
		target = sum
	} else {
		// Default to the most recent session with history in cwd, or latest in cwd.
		cand, ok := session.FindResumeCandidateWithHistory(root, cwd)
		if !ok {
			cand, ok = session.FindResumeCandidate(root, cwd)
		}
		if !ok {
			fmt.Fprintln(errW, "gty sessions resume: no resumable session found in this directory")
			return outcome.ExitError
		}
		sum, err := session.Inspect(root, cand.ID)
		if err != nil {
			fmt.Fprintln(errW, "gty:", err)
			return outcome.ExitError
		}
		target = sum
	}

	if target.Locked {
		fmt.Fprintf(errW, "gty: %v\n", errs.New(errs.ReasonSessionLocked, "another process holds this session",
			map[string]string{"session": target.ID}))
		return outcome.ExitError
	}
	if launcher == nil {
		launcher = launchResumedSessionTUI
	}
	return launcher(root, cwd, target)
}

func cmdSessionsV2Fork(root, cwd string, inv cli.Invocation, w, errW io.Writer) int {
	if len(inv.Positionals) == 0 {
		fmt.Fprintln(errW, "gty sessions fork: needs a source session id or title")
		return outcome.ExitUsage
	}
	src, err := session.ResolveSession(root, cwd, inv.Positionals[0])
	if err != nil {
		fmt.Fprintln(errW, "gty:", err)
		return outcome.ExitError
	}
	dst := strings.TrimSpace(inv.Flags["name"])
	if dst == "" && len(inv.Positionals) >= 2 {
		dst = strings.TrimSpace(inv.Positionals[1])
	}
	if dst == "" {
		dst = src.ID + "-fork"
	}
	atTurn := 0
	if raw := strings.TrimSpace(inv.Flags["at-turn"]); raw != "" {
		n, perr := strconv.Atoi(raw)
		if perr != nil || n < 0 {
			fmt.Fprintf(errW, "gty sessions fork: --at-turn must be a non-negative integer, got %q\n", raw)
			return outcome.ExitUsage
		}
		atTurn = n
	}
	forked, err := session.Fork(root, src.ID, dst, atTurn)
	if err != nil {
		fmt.Fprintln(errW, "gty:", err)
		return outcome.ExitError
	}
	_ = forked.Close()
	if atTurn > 0 {
		fmt.Fprintf(w, "forked %s → %s at turn %d\n", src.ID, dst, atTurn)
	} else {
		fmt.Fprintf(w, "forked %s → %s\n", src.ID, dst)
	}
	return outcome.ExitDone
}

func cmdSessionsV2Search(root, cwd string, inv cli.Invocation, w, errW io.Writer) int {
	if len(inv.Positionals) == 0 {
		fmt.Fprintln(errW, "gty sessions search: needs a query")
		return outcome.ExitUsage
	}
	q := session.Query{
		Text:            strings.Join(inv.Positionals, " "),
		IncludeArchived: inv.Bools["archived"] || inv.Bools["all"],
		Branch:          inv.Flags["branch"],
	}
	if inv.Bools["cwd"] || inv.Bools["here"] {
		q.WorkDir = cwd
	}
	hits, err := session.SearchAll(root, q)
	if err != nil {
		fmt.Fprintln(errW, "gty:", err)
		return outcome.ExitError
	}
	if len(hits) == 0 {
		fmt.Fprintf(w, "no sessions match %q\n", q.Text)
		return outcome.ExitDone
	}
	for _, h := range hits {
		title := session.SanitizeWindowTitle(h.Summary.Title)
		if title == "" {
			title = h.Summary.ID
		}
		if h.Snippet != "" {
			fmt.Fprintf(w, "%s\t%d match(es)\t%s\t%s\n", h.Summary.ID, h.MatchCount, title, h.Snippet)
		} else {
			fmt.Fprintf(w, "%s\t%d match(es)\t%s\n", h.Summary.ID, h.MatchCount, title)
		}
	}
	return outcome.ExitDone
}

func cmdSessionsV2Delete(root, cwd string, inv cli.Invocation, w, errW io.Writer) int {
	if len(inv.Positionals) == 0 {
		fmt.Fprintln(errW, "gty sessions delete: needs a session id or title")
		return outcome.ExitUsage
	}
	sum, err := session.ResolveSession(root, cwd, inv.Positionals[0])
	if err != nil {
		fmt.Fprintln(errW, "gty:", err)
		return outcome.ExitError
	}
	if err := session.Delete(root, sum.ID); err != nil {
		fmt.Fprintln(errW, "gty:", err)
		return outcome.ExitError
	}
	fmt.Fprintf(w, "deleted session %s\n", sum.ID)
	return outcome.ExitDone
}

func cmdSessionsV2Archive(root, cwd string, inv cli.Invocation, archived bool, w, errW io.Writer) int {
	verb := "archive"
	past := "archived"
	if !archived {
		verb = "unarchive"
		past = "unarchived"
	}
	if len(inv.Positionals) == 0 {
		fmt.Fprintf(errW, "gty sessions %s: needs a session id or title\n", verb)
		return outcome.ExitUsage
	}
	sum, err := session.ResolveSession(root, cwd, inv.Positionals[0])
	if err != nil {
		fmt.Fprintln(errW, "gty:", err)
		return outcome.ExitError
	}
	if err := session.SetArchived(root, sum.ID, archived); err != nil {
		fmt.Fprintln(errW, "gty:", err)
		return outcome.ExitError
	}
	fmt.Fprintf(w, "%s session %s\n", past, sum.ID)
	return outcome.ExitDone
}

func cmdSessionsV2Export(root, cwd string, inv cli.Invocation, w, errW io.Writer) int {
	if len(inv.Positionals) == 0 {
		fmt.Fprintln(errW, "gty sessions export: needs a session id or title")
		return outcome.ExitUsage
	}
	sum, err := session.ResolveSession(root, cwd, inv.Positionals[0])
	if err != nil {
		fmt.Fprintln(errW, "gty:", err)
		return outcome.ExitError
	}
	dest := firstNonEmpty(inv.Flags["output"], inv.Flags["out"], inv.Flags["o"])
	if dest == "" && len(inv.Positionals) >= 2 {
		dest = inv.Positionals[1]
	}
	format := strings.ToLower(strings.TrimSpace(firstNonEmpty(inv.Flags["type"], inv.Flags["as"], inv.Flags["format"])))
	if format == "" {
		if strings.HasSuffix(strings.ToLower(dest), ".zip") {
			format = "zip"
		} else {
			format = "md"
		}
	}

	red := redact.New()
	if cwd != "" {
		red = redactorFor(cwd)
		rescanSecrets(cwd, red)
	}

	var written string
	switch format {
	case "md", "markdown":
		written, err = session.ExportMarkdownFile(root, sum.ID, dest, red)
	case "zip":
		written, err = session.ExportZipFile(root, sum.ID, dest, red)
	default:
		fmt.Fprintf(errW, "gty sessions export: unknown format %q (use md or zip)\n", format)
		return outcome.ExitUsage
	}
	if err != nil {
		fmt.Fprintln(errW, "gty:", err)
		return outcome.ExitError
	}
	fmt.Fprintf(w, "exported %s → %s\n", sum.ID, written)
	return outcome.ExitDone
}

func cmdSessionsV2Import(root string, inv cli.Invocation, w, errW io.Writer) int {
	if len(inv.Positionals) == 0 {
		fmt.Fprintln(errW, "gty sessions import: needs an archive.zip path")
		return outcome.ExitUsage
	}
	sum, err := session.ImportZip(root, inv.Positionals[0], session.ImportOptions{
		TargetID: inv.Flags["id"],
	})
	if err != nil {
		fmt.Fprintln(errW, "gty:", err)
		return outcome.ExitError
	}
	if sum.Title != "" {
		fmt.Fprintf(w, "imported session %s (%s)\n", sum.ID, session.SanitizeWindowTitle(sum.Title))
	} else {
		fmt.Fprintf(w, "imported session %s\n", sum.ID)
	}
	return outcome.ExitDone
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// launchResumedSessionTUI opens the target session as writer, loads its saved
// history into a fresh tuiConvo, wires the live TUI runner onto that session,
// and starts the Bubble Tea program (SESS-9).
func launchResumedSessionTUI(root, cwd string, target session.Summary) int {
	workDir := cwd
	if target.WorkDir != "" {
		if fi, err := os.Stat(target.WorkDir); err == nil && fi.IsDir() {
			workDir = target.WorkDir
		}
	}
	opened, err := session.Open(root, target.ID)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return outcome.ExitError
	}
	if opened.ReadOnly {
		_ = opened.Close()
		fmt.Fprintln(os.Stderr, "gty:", errs.New(errs.ReasonSessionLocked, "another process holds this session",
			map[string]string{"session": target.ID}))
		return outcome.ExitError
	}
	opened.Redactor = redactorFor(workDir)

	var restored []model.Content
	if data, ok := session.HistoryBytes(root, target.ID); ok {
		_ = json.Unmarshal(data, &restored)
	}

	modelID := defaultModelID()
	mcpEnv := buildEnvironment(workDir)
	var curMode, curModel, curThink atomic.Value
	curMode.Store(defaultPermission())
	curModel.Store(modelID)
	curThink.Store(string(sessionThinking()))
	modeOf := func() string { return curMode.Load().(string) }
	modelOf := func() string { return curModel.Load().(string) }
	thinkOf := func() string { return curThink.Load().(string) }
	settings := tuiSettings{mode: modeOf, model: modelOf, think: thinkOf}

	convo := newTuiConvo(workDir)
	applyRestoredHistory(convo, restored)
	cleanup := func() {
		convo.closeSession()
		mcpEnv.Close()
	}
	defer cleanup()

	attachResumed := func(r tui.Runner) tui.Runner {
		// tuiRunner/tuiDriveRunner start a fresh empty session on convo; swap
		// it cleanly to the resumed session and discard the unused empty dir.
		_, tempID := convo.activeSession()
		convo.setSession(opened)
		if tempID != "" && tempID != opened.ID {
			_ = session.Delete(session.DefaultRoot(), tempID)
		}
		return r
	}

	keySink := func(key string) (tui.Runner, error) {
		if err := storeAPIKey(key); err != nil {
			return nil, err
		}
		factory := func(id string, allowExternal bool) (model.Transport, error) {
			return apiKeyTransport(mcpEnv, id, key, allowExternal && webSearchEnabled())
		}
		if _, err := factory(modelOf(), true); err != nil {
			return nil, err
		}
		return attachResumed(tuiRunner(workDir, factory, mcpEnv, nil, settings, convo)), nil
	}

	reg := model.NewRegistry()
	var choices []tui.ModelChoice
	for _, md := range reg.List() {
		choices = append(choices, tui.ModelChoice{ID: md.ID, Detail: md.Description})
	}
	thinkLevels := func(id string) []string {
		if md, ok := reg.Get(id); ok {
			out := make([]string, 0, len(md.Levels))
			for _, l := range md.Levels {
				out = append(out, string(l))
			}
			return out
		}
		return []string{"low", "medium", "high"}
	}

	opts := []tui.Option{
		tui.WithThemeMode(theme.Mode(setting("theme"))),
		tui.WithContext(modelID, modeOf(), workDir),
		tui.WithExtensions(newExtManager(workDir)),
		tui.WithKeyEntry(keySink),
		tui.WithCommandInfo(commandInfo(workDir, modelOf, convo)),
		tui.WithModeControl(modeOf(), func(s string) { curMode.Store(s) }),
		tui.WithModelControl(choices, func(s string) { curModel.Store(s) }),
		tui.WithThinkControl(thinkLevels, func(s string) { curThink.Store(s) }),
		tui.WithRewind(convo.rewind),
		tui.WithClear(convo.clear),
		tui.WithCommands(markdownCommands(mcpEnv)),
	}

	store, _ := account.Load(accountsPath())
	active, hasActive := account.Account{}, false
	if store != nil {
		active, hasActive = store.Active()
	}
	choice := resolveBackend(active, hasActive, selectedBackend)
	if choice.Blocked == "" {
		if choice.Mode == account.Subscription && driveAgyEnabled() {
			r, driveCleanup := tuiDriveRunner(workDir, settings, convo)
			defer driveCleanup()
			opts = append(opts, tui.WithRunner(attachResumed(r)))
		} else if choice.Mode == account.Subscription {
			res := buildSubscriptionTransport(modelID, runSurface(mcpEnv, modelID))
			if res.TOSViolation && hasActive && store.MarkTOSDisabled(active.ID) {
				_ = store.Save(accountsPath())
			}
			if res.Blocked == "" {
				var subMu sync.Mutex
				subs := map[string]model.Transport{modelID: res.Transport}
				newTransport := func(id string, _ bool) (model.Transport, error) {
					subMu.Lock()
					defer subMu.Unlock()
					if t, ok := subs[id]; ok {
						return t, nil
					}
					r := buildSubscriptionTransport(id, runSurface(mcpEnv, id))
					if r.Blocked != "" {
						return nil, fmt.Errorf("%s", r.Blocked)
					}
					subs[id] = r.Transport
					return r.Transport, nil
				}
				var failover func(error) (model.Transport, string)
				if hasActive {
					applyConfigFailover(store)
					failover = buildFailover(store, active.ID, func(id string) (model.Transport, error) {
						return newTransport(id, true)
					})
				}
				opts = append(opts, tui.WithRunner(attachResumed(tuiRunner(workDir, newTransport, mcpEnv, failover, settings, convo))))
			}
		} else if apiKey := resolveAPIKey(); apiKey != "" {
			newTransport := func(id string, allowExternal bool) (model.Transport, error) {
				return apiKeyTransport(mcpEnv, id, apiKey, allowExternal && webSearchEnabled())
			}
			opts = append(opts, tui.WithRunner(attachResumed(tuiRunner(workDir, newTransport, mcpEnv, nil, settings, convo))))
		}
	}

	// Ensure the resumed session stays attached even when no backend runner was wired yet.
	if cur, _ := convo.activeSession(); cur == nil {
		convo.setSession(opened)
	}

	p := tea.NewProgram(tui.New(!splashEnabled(), opts...))
	if _, err := p.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return outcome.ExitError
	}
	return outcome.ExitDone
}

// ---------------------------------------------------------------------------
// sessionManagerAdapter — concrete tui.SessionManager implementation (SESS-7..10)
// ---------------------------------------------------------------------------

// Compile-time check that sessionManagerAdapter satisfies the frozen contract.
var _ tui.SessionManager = (*sessionManagerAdapter)(nil)

// sessionManagerAdapter implements tui.SessionManager over a tuiConvo and
// session storage root. It is safe for concurrent use and testable standalone.
type sessionManagerAdapter struct {
	root     string
	cwd      string
	convo    *tuiConvo
	redactor session.Redactor
}

// newSessionManagerAdapter constructs a concrete tui.SessionManager bound to
// root (defaulting to session.DefaultRoot() when empty), cwd, and convo.
func newSessionManagerAdapter(root, cwd string, convo *tuiConvo) *sessionManagerAdapter {
	if strings.TrimSpace(root) == "" {
		root = session.DefaultRoot()
	}
	if convo == nil {
		convo = newTuiConvo(cwd)
	}
	return &sessionManagerAdapter{
		root:  root,
		cwd:   cwd,
		convo: convo,
	}
}

func (a *sessionManagerAdapter) effectiveRedactor() session.Redactor {
	if a.redactor != nil {
		return a.redactor
	}
	if a.cwd != "" {
		r := redactorFor(a.cwd)
		rescanSecrets(a.cwd, r)
		return r
	}
	return redact.New()
}

// CurrentID returns the active session identifier, or "" if none is open.
func (a *sessionManagerAdapter) CurrentID() string {
	_, id := a.convo.activeSession()
	return id
}

// Title returns the active session's persisted title, or "" if unset.
func (a *sessionManagerAdapter) Title() string {
	sess, _ := a.convo.activeSession()
	if sess == nil {
		return ""
	}
	return sess.Title()
}

// Rename atomically updates the active session's title on disk (SESS-8).
func (a *sessionManagerAdapter) Rename(title string) error {
	clean := session.SanitizeWindowTitle(title)
	if clean == "" {
		return fmt.Errorf("session title cannot be empty")
	}
	sess, _ := a.convo.activeSession()
	if sess == nil {
		return fmt.Errorf("no active session to rename")
	}
	return sess.Rename(clean)
}

// Clear resets conversation history, marks, plan, and edit tracker, closes the
// prior session cleanly, and opens a fresh session log (SESS-7).
func (a *sessionManagerAdapter) Clear() error {
	return a.convo.clear()
}

// List returns persisted non-archived sessions matching query; when cwdOnly is
// true, results are restricted to a.cwd (SESS-9).
func (a *sessionManagerAdapter) List(cwdOnly bool, query string) ([]tui.SessionSummary, error) {
	q := session.Query{
		Text:   strings.TrimSpace(query),
		SortBy: session.SortUpdated,
	}
	if cwdOnly {
		q.WorkDir = a.cwd
	}
	sums, err := session.List(a.root, q)
	if err != nil {
		return nil, err
	}
	out := make([]tui.SessionSummary, len(sums))
	for i, s := range sums {
		out[i] = toTUISummary(s)
	}
	return out, nil
}

// Resume loads the named session by ID, ID prefix, or title (or the newest
// session with history in cwd when idOrTitle is empty), attaches it as writer
// on convo (closing the prior session), and restores its conversation history (SESS-9).
func (a *sessionManagerAdapter) Resume(idOrTitle string) (string, error) {
	needle := strings.TrimSpace(idOrTitle)
	var target session.Summary
	if needle == "" {
		cand, ok := session.FindResumeCandidateWithHistory(a.root, a.cwd)
		if !ok {
			cand, ok = session.FindResumeCandidate(a.root, a.cwd)
		}
		if !ok {
			return "", fmt.Errorf("no previous session to resume in this directory")
		}
		sum, err := session.Inspect(a.root, cand.ID)
		if err != nil {
			return "", err
		}
		target = sum
	} else {
		sum, err := session.ResolveSession(a.root, a.cwd, needle)
		if err != nil {
			return "", err
		}
		target = sum
	}

	if cur, curID := a.convo.activeSession(); cur != nil && curID == target.ID {
		return fmt.Sprintf("already attached to session %s", displaySessionLabel(target)), nil
	}

	opened, err := session.Open(a.root, target.ID)
	if err != nil {
		return "", err
	}
	if opened.ReadOnly {
		_ = opened.Close()
		return "", errs.New(errs.ReasonSessionLocked, "another process holds this session",
			map[string]string{"session": target.ID})
	}
	opened.Redactor = a.effectiveRedactor()

	var hist []model.Content
	if data, ok := session.HistoryBytes(a.root, target.ID); ok && len(data) > 2 {
		if uerr := json.Unmarshal(data, &hist); uerr != nil {
			_ = opened.Close()
			return "", fmt.Errorf("read history for session %s: %w", target.ID, uerr)
		}
	}

	a.convo.setSession(opened)
	applyRestoredHistory(a.convo, hist)

	turns := countUserTurns(hist)
	if turns == 0 {
		turns = target.Turns
	}
	return fmt.Sprintf("resumed %s — %d turns restored", displaySessionLabel(target), turns), nil
}

// Fork branches the active session at atTurn (<= 0 means current/all turns)
// under name (empty generates a timestamped name) (SESS-10).
func (a *sessionManagerAdapter) Fork(atTurn int, name string) (string, error) {
	sess, id := a.convo.activeSession()
	if sess == nil || id == "" {
		return "", fmt.Errorf("no active session to fork yet — send a prompt first")
	}
	dst := strings.TrimSpace(name)
	if dst == "" {
		dst = fmt.Sprintf("%s-fork-%d", id, time.Now().Unix())
	}
	forked, err := session.Fork(a.root, id, dst, atTurn)
	if err != nil {
		return "", err
	}
	_ = forked.Close()
	if atTurn > 0 {
		return fmt.Sprintf("forked session %s → %s (at turn %d)", id, dst, atTurn), nil
	}
	return fmt.Sprintf("forked session %s → %s", id, dst), nil
}

// Turns lists the active session's turns for `/fork --pick` (SESS-10).
func (a *sessionManagerAdapter) Turns() ([]tui.ForkTurnItem, error) {
	sess, id := a.convo.activeSession()
	if sess == nil || id == "" {
		return nil, fmt.Errorf("no active session")
	}
	turns, err := sess.Turns()
	if err != nil {
		return nil, err
	}
	out := make([]tui.ForkTurnItem, len(turns))
	for i, t := range turns {
		out[i] = tui.ForkTurnItem{
			Turn:      t.Turn,
			Prompt:    t.Prompt,
			ToolCalls: t.ToolCalls,
			Outcome:   t.Outcome,
			Time:      t.Time,
		}
	}
	return out, nil
}

// Export writes the active session in format ("md" or "zip") to destPath
// (empty chooses a default filename in cwd) and returns the written path (SESS-10).
func (a *sessionManagerAdapter) Export(format, destPath string) (string, error) {
	sess, id := a.convo.activeSession()
	if sess == nil || id == "" {
		return "", fmt.Errorf("no active session to export")
	}
	fmtNorm := strings.ToLower(strings.TrimSpace(format))
	dest := strings.TrimSpace(destPath)
	if fmtNorm == "" {
		if strings.HasSuffix(strings.ToLower(dest), ".zip") {
			fmtNorm = "zip"
		} else {
			fmtNorm = "md"
		}
	}
	if dest == "" {
		ext := ".md"
		if fmtNorm == "zip" {
			ext = ".zip"
		}
		if a.cwd != "" {
			dest = filepath.Join(a.cwd, id+ext)
		} else {
			dest = id + ext
		}
	}
	red := a.effectiveRedactor()
	switch fmtNorm {
	case "md", "markdown":
		return session.ExportMarkdownFile(a.root, id, dest, red)
	case "zip":
		return session.ExportZipFile(a.root, id, dest, red)
	default:
		return "", fmt.Errorf("unsupported export format %q (use md or zip)", format)
	}
}

// ContextBreakdown computes bucketed token accounting for the active working
// view from the assembled system prompt, core tools, live conversation history,
// and resolved context config keys (TUI-28, TUI-29, CTX-11).
func (a *sessionManagerAdapter) ContextBreakdown() tui.ContextStats {
	sysTok := estimateTokens(prompt.Assemble(false))

	coreToolBytes := 0
	for _, decl := range tools.Core().All() {
		if b, err := json.Marshal(decl); err == nil {
			coreToolBytes += len(b)
		}
	}
	coreToolTok := (coreToolBytes + 3) / 4

	a.convo.mu.Lock()
	histCopy := append([]model.Content(nil), a.convo.history...)
	a.convo.mu.Unlock()
	histTok := estimateHistoryTokens(histCopy)

	budget := gctx.DefaultViewBudgetTokens
	autoCompact := true
	thresholdPct := 80
	if res := configResolver(); res != nil {
		if v, err := res.Get("context.working_view_tokens"); err == nil {
			if n, perr := strconv.Atoi(strings.TrimSpace(v)); perr == nil && n > 0 {
				budget = n
			}
		}
		if v, err := res.Get("context.auto_compact"); err == nil && strings.TrimSpace(v) == "false" {
			autoCompact = false
		}
		if v, err := res.Get("context.compact_threshold_pct"); err == nil {
			if n, perr := strconv.Atoi(strings.TrimSpace(v)); perr == nil && n >= 1 && n <= 100 {
				thresholdPct = n
			}
		}
	}

	total := sysTok + coreToolTok + histTok
	return tui.ContextStats{
		SystemTokens:        sysTok,
		CoreToolTokens:      coreToolTok,
		HistoryTokens:       histTok,
		TotalTokens:         total,
		BudgetTokens:        budget,
		AutoCompact:         autoCompact,
		CompactThresholdPct: thresholdPct,
	}
}

func toTUISummary(s session.Summary) tui.SessionSummary {
	return tui.SessionSummary{
		ID:           s.ID,
		Title:        s.Title,
		WorkDir:      s.WorkDir,
		Branch:       s.GitBranch,
		Turns:        s.Turns,
		Outcome:      s.Outcome,
		UpdatedAt:    s.UpdatedAt,
		Archived:     s.Archived,
		Settled:      s.Settled,
		SnoozedUntil: s.SnoozedUntil,
	}
}

func displaySessionLabel(s session.Summary) string {
	if t := session.SanitizeWindowTitle(s.Title); t != "" {
		return fmt.Sprintf("%q (%s)", t, s.ID)
	}
	return s.ID
}

func applyRestoredHistory(c *tuiConvo, hist []model.Content) {
	marks := computeHistoryMarks(hist)
	c.mu.Lock()
	c.history = append([]model.Content(nil), hist...)
	c.marks = marks
	c.turn = len(marks)
	c.editHist = edit.NewHistory()
	c.tracker = edit.NewTracker()
	c.resumeID = ""
	c.resumeTurns = 0
	c.gen++
	c.mu.Unlock()
}

func computeHistoryMarks(hist []model.Content) []int {
	var marks []int
	for i, c := range hist {
		if c.Role == model.RoleUser && !isFunctionResponseContent(c) {
			marks = append(marks, i)
		}
	}
	return marks
}

func countUserTurns(hist []model.Content) int {
	return len(computeHistoryMarks(hist))
}

// isFunctionResponseContent reports whether any part in c carries a
// FunctionResponse. A tool-response turn carrying trailing mid-turn steering
// text (e.g. [FunctionResponse, Text("<user_steering>")]) is still a tool
// response continuation rather than a new top-level user turn (MODEL-2).
func isFunctionResponseContent(c model.Content) bool {
	for _, p := range c.Parts {
		if p.FunctionResponse != nil {
			return true
		}
	}
	return false
}

func estimateTokens(s string) int {
	if len(s) == 0 {
		return 0
	}
	return (len(s) + 3) / 4
}

func estimateHistoryTokens(hist []model.Content) int {
	if len(hist) == 0 {
		return 0
	}
	totalBytes := 0
	for _, c := range hist {
		for _, p := range c.Parts {
			totalBytes += len(p.Text)
			if p.FunctionCall != nil {
				totalBytes += len(p.FunctionCall.Name)
				if b, err := json.Marshal(p.FunctionCall.Args); err == nil {
					totalBytes += len(b)
				}
			}
			if p.FunctionResponse != nil {
				totalBytes += len(p.FunctionResponse.Name)
				if b, err := json.Marshal(p.FunctionResponse.Response); err == nil {
					totalBytes += len(b)
				}
			}
		}
	}
	if totalBytes == 0 {
		return 0
	}
	return (totalBytes + 3) / 4
}
