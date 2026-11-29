// Command gty is Gravity: a coding agent for Gemini models. It runs headless
// (`gty -p "<prompt>"`) or as the terminal UI; the agent loop is the same, only
// the rendering differs (PRD §5.3). Subcommands dispatch to their packages.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	xterm "github.com/charmbracelet/x/term"

	"github.com/fledgeling-co/gravity/internal/account"
	"github.com/fledgeling-co/gravity/internal/agents"
	"github.com/fledgeling-co/gravity/internal/cli"
	"github.com/fledgeling-co/gravity/internal/codemode"
	"github.com/fledgeling-co/gravity/internal/config"
	gctx "github.com/fledgeling-co/gravity/internal/ctx"
	"github.com/fledgeling-co/gravity/internal/daemon"
	"github.com/fledgeling-co/gravity/internal/edit"
	"github.com/fledgeling-co/gravity/internal/git"
	"github.com/fledgeling-co/gravity/internal/keyring"
	"github.com/fledgeling-co/gravity/internal/mcp"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/perf"
	"github.com/fledgeling-co/gravity/internal/plan"
	"github.com/fledgeling-co/gravity/internal/policy"
	"github.com/fledgeling-co/gravity/internal/redact"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"github.com/fledgeling-co/gravity/internal/sandbox"
	"github.com/fledgeling-co/gravity/internal/schedule"
	"github.com/fledgeling-co/gravity/internal/session"
	"github.com/fledgeling-co/gravity/internal/shell"
	"github.com/fledgeling-co/gravity/internal/theme"
	"github.com/fledgeling-co/gravity/internal/tui"
	"github.com/fledgeling-co/gravity/internal/tui/splash"
	"github.com/fledgeling-co/gravity/internal/verify"
	"github.com/fledgeling-co/gravity/internal/workspace"
)

// version is a var (not const) so release builds can stamp it with -ldflags "-X main.version=...".
var version = "0.2.1"

// defaultModel is the model id used when none is configured (MODEL-11). It
// aliases model.DefaultModelID so cmd/gty and internal/model share one single
// source of truth for the built-in main-loop default.
const defaultModel = model.DefaultModelID

func main() {
	// bound GC headroom, the one memory cost inherent to Go (PERF-8)
	perf.ApplyMemLimit(perf.DefaultGoMemLimitBytes)
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	mcp.ClientVersion = version

	selectedConfig = ""
	selectedBackend = ""
	flagLayer = map[string]string{}
	runAllowedTools = nil
	runDisallowedTools = nil
	runAddDirs = nil
	runAppendSystemPrompt = ""
	runSystemPromptFile = ""

	tf, err := ParseTopFlags(args)
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return outcome.ExitUsage
	}
	if tf.Version {
		fmt.Println("gty", version)
		return 0
	}
	if tf.Help {
		return printHelp(tf.HelpGroup, os.Stdout)
	}

	selectedConfig = tf.Config
	selectedBackend = tf.Backend
	flagLayer = tf.FlagLayer
	runAllowedTools = tf.AllowedTools
	runDisallowedTools = tf.DisallowedTools
	runAddDirs = tf.AddDirs
	runAppendSystemPrompt = tf.AppendSystemPrompt
	runSystemPromptFile = tf.SystemPromptFile

	if len(tf.Rest) > 0 && tf.Rest[0] == "splash" {
		runSplashDemo(tf.Rest[1:])
		return 0
	}

	// Settings the files carry but Gravity refused are named before anything runs
	// (CFG-4); a --config naming no configuration stops here.
	if !reportConfigProblems(os.Stderr) {
		return outcome.ExitUsage
	}
	permission := tf.Permission
	if permission == "" {
		permission = defaultPermission()
	}
	noSplash := tf.NoSplash
	if !splashEnabled() {
		noSplash = true
	}

	// Open the diagnostic log (LOG-1) before any run; a bad --verbosity is a usage
	// error, everything else degrades to a discarding logger.
	closeLog, logErr := initLogging(tf.Verbosity, tf.LogFile)
	if logErr != nil {
		fmt.Fprintln(os.Stderr, "gty:", logErr)
		return outcome.ExitUsage
	}
	defer closeLog()

	// Subcommand dispatch (CLI-4): a known group routes to its package.
	if tf.IsSubcommand {
		if handled, code := dispatchSubcommand(tf.Rest, os.Stdout); handled {
			return code
		}
	}

	// GIT-5: launch inside a dedicated managed git worktree when -w/--worktree is set.
	if tf.Worktree {
		cwd, cwdErr := os.Getwd()
		if cwdErr != nil {
			fmt.Fprintln(os.Stderr, "gty:", cwdErr)
			return outcome.ExitError
		}
		wt, wtErr := git.CreateSessionWorktree(context.Background(), cwd, tf.WorktreeName, tf.WorktreeRef)
		if wtErr != nil {
			fmt.Fprintln(os.Stderr, "gty --worktree:", wtErr)
			return outcome.ExitError
		}
		if chErr := os.Chdir(wt.Path); chErr != nil {
			fmt.Fprintln(os.Stderr, "gty --worktree:", chErr)
			return outcome.ExitError
		}
		fmt.Fprintf(os.Stderr, "gty: worktree %s (%s) → %s\n", wt.Name, wt.Branch, wt.Path)
	}

	// TUI-31: opt-in detached background session supervisor (`gty --bg -p ...`).
	// Never spawned unless `--bg` / `--background` is explicitly passed (PERF-3).
	if tf.Background {
		bgPrompt := tf.Prompt
		if bgPrompt == "" {
			bgPrompt = tf.InteractivePrompt
		}
		return cmdBgStartWithFlags(tf, bgPrompt, permission, os.Stdout)
	}

	// Multi-turn NDJSON stdin driver (`--input-format stream-json`, CLI-9).
	if tf.InputFormat == "stream-json" {
		return runStreamJSONStdin(permission, tf.Backend, tf.JSONSchema)
	}

	// Headless run (CLI-4, CLI-9): -p drives a task with no TUI.
	if tf.HasPrompt || tf.Prompt != "" {
		if tf.Attempts > 1 {
			mode := runtime.PermissionMode(permission)
			if !runtime.ValidMode(mode) {
				fmt.Fprintf(os.Stderr, "gty: unknown --permission %q (use auto, accept-edits, ask or plan)\n", permission)
				return outcome.ExitUsage
			}
			f := runtime.OutputFormat(tf.OutputFormat)
			if !runtime.ValidFormat(f) {
				fmt.Fprintf(os.Stderr, "gty: unknown --output-format %q (use text, json or stream-json)\n", tf.OutputFormat)
				return outcome.ExitUsage
			}
			cwd, err := os.Getwd()
			if err != nil {
				fmt.Fprintln(os.Stderr, "gty:", err)
				return outcome.ExitError
			}
			return runMultiAttempts(context.Background(), cwd, tf.Prompt, f, mode, tf.Backend, tf.Review,
				verify.Attempts{N: tf.Attempts, Models: tf.AttemptModels}, os.Stdout)
		}
		return runHeadlessWithSchema(tf.Prompt, tf.OutputFormat, permission, tf.Backend, tf.Review, tf.JSONSchema)
	}
	if tf.ScreenReader {
		return runScreenReader(permission, tf.Backend)
	}

	if tf.Continue || tf.Resume {
		cwd, err := os.Getwd()
		if err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		return runResumeCLI(session.DefaultRoot(), cwd, tf.Continue, tf.ResumeTarget, noSplash, os.Stderr, launchResumedSessionTUIWithSplash)
	}

	// Inline renderer (no alt-screen) so the conversation stays in the normal
	// terminal buffer and can be selected and copied natively. The animated splash
	// is alt-screen-only, so the inline TUI starts on the first-run screen.
	opts, cleanupTUI, optErr := tuiOptions()
	if optErr != nil {
		fmt.Fprintln(os.Stderr, "gty:", optErr)
		return outcome.ExitError
	}
	defer cleanupTUI()
	if tf.InteractivePrompt != "" {
		opts = append(opts, tui.WithInitialPrompt(tf.InteractivePrompt))
	}
	p := tea.NewProgram(tui.New(noSplash, opts...), tea.WithReportFocus())
	if _, err := p.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return 1
	}
	return 0
}

// runResumeCLI resolves `-c`/`--continue` or `-r`/`--resume [id-or-title]` and
// launches the resumed TUI (or opens the interactive ResumePicker in a TTY when
// `-r` is passed with no target, SESS-9).
func runResumeCLI(
	root, cwd string,
	continueLast bool,
	targetArg string,
	noSplash bool,
	errW *os.File,
	launcher func(root, cwd string, target session.Summary, noSplash bool) int,
) int {
	var target session.Summary
	switch {
	case continueLast:
		cand, ok := session.FindResumeCandidateWithHistory(root, cwd)
		if !ok {
			cand, ok = session.FindResumeCandidate(root, cwd)
		}
		if !ok {
			fmt.Fprintln(errW, "gty --continue: no previous session found in this directory")
			return outcome.ExitError
		}
		sum, err := session.Inspect(root, cand.ID)
		if err != nil {
			fmt.Fprintln(errW, "gty:", err)
			return outcome.ExitError
		}
		target = sum
	case strings.TrimSpace(targetArg) != "":
		sum, err := session.ResolveSession(root, cwd, targetArg)
		if err != nil {
			fmt.Fprintln(errW, "gty:", err)
			return outcome.ExitError
		}
		target = sum
	default:
		if !xterm.IsTerminal(os.Stdin.Fd()) || !xterm.IsTerminal(os.Stdout.Fd()) {
			fmt.Fprintln(errW, "gty --resume: interactive picker requires a TTY; pass --resume=<id-or-title> or run `gty sessions list`")
			return outcome.ExitUsage
		}
		mgr := newSessionManagerAdapter(root, cwd, nil)
		picker := tui.NewResumePicker(
			mgr,
			tui.WithPickerWorkspace(cwd),
			tui.WithPickerTheme(theme.Detect(), theme.Mode(setting("theme"))),
		)
		resModel, err := tea.NewProgram(standaloneResumePicker{picker: picker}).Run()
		if err != nil {
			fmt.Fprintln(errW, "gty:", err)
			return outcome.ExitError
		}
		sp, ok := resModel.(standaloneResumePicker)
		if !ok || sp.picker.Cancelled() {
			return outcome.ExitDone
		}
		sel, picked := sp.picker.Selected()
		if !picked {
			return outcome.ExitDone
		}
		sum, err := session.Inspect(root, sel.ID)
		if err != nil {
			fmt.Fprintln(errW, "gty:", err)
			return outcome.ExitError
		}
		target = sum
	}
	if launcher == nil {
		launcher = launchResumedSessionTUIWithSplash
	}
	return launcher(root, cwd, target, noSplash)
}

// standaloneResumePicker adapts tui.ResumePicker for standalone `tea.NewProgram`
// execution (`gty -r` / `gty --resume` in a TTY), exiting cleanly with tea.Quit
// on ResumePickedMsg or ResumeCancelledMsg (SESS-9).
type standaloneResumePicker struct {
	picker tui.ResumePicker
}

func (s standaloneResumePicker) Init() tea.Cmd { return s.picker.Init() }
func (s standaloneResumePicker) View() string  { return s.picker.View() }
func (s standaloneResumePicker) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg.(type) {
	case tui.ResumePickedMsg, tui.ResumeCancelledMsg:
		return s, tea.Quit
	}
	next, cmd := s.picker.Update(msg)
	if rp, ok := next.(tui.ResumePicker); ok {
		s.picker = rp
	}
	return s, cmd
}

// tuiOptions wires the interactive TUI to a live loop in the current working
// directory. It delegates to buildTUIOptions so both fresh and resumed sessions
// receive the complete Wave 1 surface.
func tuiOptions() ([]tui.Option, func(), error) {
	cwd, _ := os.Getwd()
	return buildTUIOptions(cwd, nil, nil)
}

// buildTUIOptions wires every Wave 1 hub capability (Sessions, Composer v2,
// TurnController steering/queue/`/btw`, AlertNotifier, persistent statusline,
// interactive `/mcp` modal, 4-tab `/plugins` modal) for fresh or resumed TUI
// sessions while keeping startup lazy (PERF-2/PERF-3).
func buildTUIOptions(workDir string, resumed *session.Session, restored []model.Content) ([]tui.Option, func(), error) {
	return buildTUIOptionsResumed(workDir, resumed, "", restored)
}

// buildTUIOptionsResumed returns an error — and starts nothing — when the
// session cannot run safely: a policy file that fails to load (POL-1).
func buildTUIOptionsResumed(workDir string, resumed *session.Session, resumedTitle string, restored []model.Content) ([]tui.Option, func(), error) {
	// The TUI serves one workspace: every setting resolves against workDir (a
	// resumed session's repo, CFG-3), not the directory gty was launched from.
	restoreSettings := useSettingsDir(workDir)
	pol, perr := loadPolicy(workDir)
	if perr != nil {
		restoreSettings()
		return nil, func() {}, perr
	}
	cfgRes := configResolver()
	getSetting := func(key string) string {
		if cfgRes == nil {
			return ""
		}
		v, err := cfgRes.Get(key)
		if err != nil {
			return ""
		}
		return v
	}

	modelID := resolveModelIDWithNotice(getSetting("model.default"), os.Stderr)
	if modelID == "" {
		modelID = defaultModel
	}
	initMode := getSetting("permission.mode")
	if initMode == "" {
		initMode = string(runtime.ModeAsk)
	}
	initThink := getSetting("thinking.level")

	pluginStore, _ := openPluginStore()
	mcpEnv := buildEnvironment(workDir)
	home, _ := os.UserHomeDir()
	red := redactorFor(workDir)
	sbxState, sbxRefusal := runtime.DecideSandbox(getSetting("sandbox.mode"))

	// Resolve backend early so ZDR checks and /zdr status reflect the live path.
	store, _ := account.Load(accountsPath())
	active, hasActive := account.Account{}, false
	if store != nil {
		active, hasActive = store.Active()
	}
	choice := resolveBackend(active, hasActive, selectedBackend)
	gwURL, gwKey, gwOpenAI := "", "", false
	if selectedBackend == "gateway" {
		gwURL, gwKey, gwOpenAI = resolveGatewayEndpoint()
	}

	// Session settings the user changes from the TUI; the runner reads each at the
	// start of a turn, so a change applies to the next prompt.
	var curMode, curModel, curThink atomic.Value
	var curFast, curZDR atomic.Bool
	curMode.Store(initMode)
	curModel.Store(modelID)
	curThink.Store(initThink)
	curFast.Store(fastRoutingEnabled())
	curZDR.Store(zdrOnlyEnabled())
	modeOf := func() string { return curMode.Load().(string) }
	modelOf := func() string { return curModel.Load().(string) }
	thinkOf := func() string { return curThink.Load().(string) }
	fastOf := func() bool { return curFast.Load() }
	zdrOf := func() bool { return curZDR.Load() }
	checkZDR := func() error {
		return checkZDRForBackend(true, selectedBackend, choice.Mode, gwURL, gwOpenAI)
	}
	settings := tuiSettings{
		mode:     modeOf,
		model:    modelOf,
		think:    thinkOf,
		fast:     fastOf,
		zdr:      zdrOf,
		checkZDR: checkZDR,
	}

	// The conversation and edit history threaded across prompts (memory + /rewind).
	convo := newTuiConvo(workDir)
	for _, d := range runAddDirs {
		if _, derr := convo.addDir(d); derr != nil {
			fmt.Fprintf(os.Stderr, "gty --add-dir %q: %v\n", d, derr)
		}
	}
	if mcpEnv != nil {
		convo.setContextMeta(mcpEnv)
	}
	if lspEnabled() {
		if srvs := lspServers(); len(srvs) > 0 {
			convo.setLSPPool(edit.NewLSPPool(edit.LSPPoolConfig{
				WorkspaceRoot: workDir,
				Servers:       srvs,
				Sandbox: edit.LSPSandboxOptions{
					Enforce:   true,
					Outcome:   sandbox.Outcome{State: sbxState, CommandsAllowed: sbxRefusal == nil},
					Workspace: workDir,
					Home:      home,
				},
				Redactor: red,
			}))
		}
	}
	if resumed != nil {
		convo.setSession(resumed)
		applyRestoredHistory(convo, restored)
	}

	// Wave 3 session-scoped opt-in services (zero background procs/goroutines
	// at idle, PERF-3; zero mic/token spend when disabled by default).
	voiceSvc := NewVoiceServiceFromConfig(cfgRes, "", "", zdrOf, red)
	bgMgr := newBgSessionManager(daemon.DefaultRoot(), workDir)
	agentsStore := newAgentsDashAdapter(daemon.DefaultRoot(), session.DefaultRoot(), workDir)
	suggestions := tui.NewSuggestionController(tui.SuggestionConfig{
		Enabled:  getSetting("ui.prompt_suggestions") == "true",
		Redactor: red,
	})
	schedHolder := newSessionScheduler(
		func() string {
			if curSess, _ := convo.activeSession(); curSess != nil && curSess.Dir != "" {
				return curSess.Dir
			}
			return ""
		},
		ScheduleMaxIterations(cfgRes),
		red,
		newSessionScheduleRunner(
			workDir,
			selectedBackend,
			modelOf,
			modeOf,
			fastOf,
			zdrOf,
			checkZDR,
			convo.getExtraDirs,
			prepareLoopWithOverrides,
		),
	)
	convo.addOnClear(schedHolder.Reset)
	if resumed != nil && resumed.Dir != "" {
		_, _ = schedHolder.Current()
	}

	compCtx, cancelComp := context.WithCancel(context.Background())
	baseCleanup := func() {
		cancelComp()
		convo.stopAllJobs() // SHELL-2: no background process group outlives the TUI
		_ = schedHolder.Close()
		if suggestions != nil {
			suggestions.Close()
		}
		if voiceSvc != nil {
			voiceSvc.Cancel()
		}
		convo.closeLSPPool()
		convo.closeSession()
		mcpEnv.Close()
		restoreSettings()
	}

	// A resumable session with saved conversation history for this directory (TUI-15),
	// or a startup notice when launched directly into a resumed session (`gty -r`/`-c`).
	var resumeNote string
	var activeResumedTitle string
	if resumed == nil {
		if cand, ok := session.FindResumeCandidateWithHistory(session.DefaultRoot(), workDir); ok {
			if data, has := session.HistoryBytes(session.DefaultRoot(), cand.ID); has {
				var hist []model.Content
				if json.Unmarshal(data, &hist) == nil && len(hist) > 0 {
					turns := countUserTurns(hist)
					if turns == 0 {
						turns = len(hist)
					}
					convo.resumeRoot = session.DefaultRoot()
					convo.resumeID = cand.ID
					convo.resumeTurns = turns
					resumeNote = fmt.Sprintf("Found a previous session here (%s). Type /resume to continue it, or just start a new one.", formatTurnCount(turns))
				}
			}
		}
	} else {
		activeResumedTitle = firstNonEmpty(resumed.Title(), resumedTitle)
		turns := countUserTurns(restored)
		label := displaySessionLabel(session.Summary{ID: resumed.ID, Title: activeResumedTitle})
		if turns > 0 {
			resumeNote = fmt.Sprintf("resumed %s — %s restored", label, formatTurnCount(turns))
		} else {
			resumeNote = fmt.Sprintf("resumed %s", label)
		}
	}

	// The key sink stores a Gemini key in the keychain and returns a full wired
	// TurnController; it backs both first-run capture and `/login` key rotation so
	// steering (`Alt+Enter` / `/steer`) and `/btw` work immediately after entry.
	keyTurnSink := func(key string) (tui.TurnController, error) {
		if err := storeAPIKey(key); err != nil {
			return nil, err
		}
		// SEC-2: the new (or rotated) key is scrubbed from every later output.
		red.AddLiteral(strings.TrimSpace(key))
		factory := func(id string, allowExternal bool) (model.Transport, error) {
			return apiKeyTransport(mcpEnv, id, key, allowExternal && webSearchEnabled())
		}
		if _, err := factory(modelOf(), true); err != nil {
			return nil, err
		}
		return newTUITurnController(workDir, factory, mcpEnv, nil, settings, convo), nil
	}

	reg := model.NewRegistry()
	var choices []tui.ModelChoice
	for _, md := range reg.List() {
		choices = append(choices, tui.ModelChoice{ID: md.ID, Detail: md.Description})
	}
	thinkLevels := func(id string) []string {
		if md, ok := reg.Get(id); ok {
			var out []string
			for _, l := range md.Levels {
				out = append(out, string(l))
			}
			return out
		}
		return []string{"low", "medium", "high"} // the levels every current Gemini model accepts
	}

	// Wave 1C AlertNotifier (TUI-27): starts focused=true in an interactive
	// terminal so desktop popups only fire after DECSET 1004 BlurMsg.
	minSec := tui.DefaultNotifyMinSeconds
	if raw := strings.TrimSpace(getSetting("notifications.min_seconds")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 0 {
			minSec = n
		}
	}
	notifier := tui.NewAlertNotifier(tui.NotifyConfig{
		Mode:       tui.ParseNotifyMode(getSetting("notifications.mode")),
		Sound:      getSetting("notifications.sound") == "true",
		MinSeconds: minSec,
		Writer:     os.Stderr,
		Term:       os.Getenv("TERM"),
		TermProg:   os.Getenv("TERM_PROGRAM"),
	})
	notifier.SetFocused(true)

	sessRoot := session.DefaultRoot()
	if resumed != nil && resumed.Dir != "" {
		sessRoot = filepath.Dir(resumed.Dir)
	}
	sessMgr := newSessionManagerAdapter(sessRoot, workDir, convo)
	compProvider := newCompletionProvider(compCtx, workDir, mcpEnv, pluginStore)
	gitBranch := readGitBranch(workDir)

	opts := []tui.Option{
		tui.WithThemeMode(theme.Mode(getSetting("theme"))), // TUI-3: auto|light|dark
		tui.WithThemePersist(func(mode string) error {
			return config.WriteUser(selectedConfig, "theme", mode)
		}),
		tui.WithContext(modelID, modeOf(), workDir),
		tui.WithFastRouting(fastOf()),
		tui.WithGitBranch(gitBranch),
		tui.WithWindowTitle(getSetting("ui.set_window_title") != "false", filepath.Base(workDir)),
		tui.WithSessionManager(sessMgr),
		tui.WithSessionTitle(activeResumedTitle),
		tui.WithCompletionProvider(compProvider),
		tui.WithPromptHistory(tui.DefaultHistoryPath(), red),
		tui.WithShellEscape(tui.ShellEscapeConfig{
			WorkspaceRoot:  workDir,
			Home:           home,
			Sandbox:        sandbox.Outcome{State: sbxState, CommandsAllowed: sbxRefusal == nil},
			SandboxRefusal: sbxRefusal,
			Network:        networkFor(pol),
			Redactor:       red,
		}),
		tui.WithNotifier(notifier),
		tui.WithStatusline(tui.StatuslineExecConfig{
			Command:      getSetting("ui.statusline_command"),
			WorkDir:      workDir,
			Home:         home,
			SandboxState: sbxState,
			Redactor:     red,
		}),
		tui.WithMCPManager(newMCPManager(workDir)),
		tui.WithExtensionsV2(newExtManager(workDir).V2()), // 4-tab /plugins modal (EXT-10)
		tui.WithTurnKeyEntry(keyTurnSink),                 // /login rotation and first-run key capture
		tui.WithCommandInfo(commandInfoWithWave3Dynamic(workDir, modelOf, modeOf, gitBranch, sbxState, mcpEnv, convo, red, &curFast, &curZDR, checkZDR, schedHolder.Current, compCtx)), // read-only, Wave 2 & Wave 3 slash commands
		tui.WithModeControl(modeOf(), func(s string) { curMode.Store(s) }),      // /mode and shift+tab (TUI-11)
		tui.WithModelControl(choices, func(s string) { curModel.Store(s) }),     // /model picker
		tui.WithThinkControl(thinkLevels, func(s string) { curThink.Store(s) }), // /think picker (MODEL-5)
		tui.WithRewind(convo.rewind),                                            // /rewind (EDIT-10, SESS-3)
		tui.WithClear(convo.clear),                                              // /clear (SESS-7)
		tui.WithCommands(markdownCommands(mcpEnv)),                              // EXT-8: Markdown slash commands
		tui.WithResume(resumeNote),                                              // TUI-15: resume offer
		tui.WithMediaPasteConfig(tui.MediaPasteConfig{
			MaxBytes:      MaxAttachmentBytesFromResolver(cfgRes),
			Home:          home,
			WorkspaceRoot: workDir,
		}),
		tui.WithVoiceTranscriber(voiceSvc),
		tui.WithBgSessionManager(bgMgr),
		tui.WithAgentsDashStore(agentsStore),
		tui.WithKeyMode(getSetting("ui.key_mode"), func(km string) error {
			return config.WriteUser(selectedConfig, "ui.key_mode", km)
		}),
		tui.WithPromptSuggestions(suggestions),
	}

	// Select the backend by the active account's mode (decision 2026-11-24). A
	// subscription account latched for a ToS violation is blocked; an account with
	// no credential falls through to the key capture wired above.
	if choice.Blocked != "" {
		return opts, baseCleanup, nil
	}

	var newTransport func(id string, allowExternal bool) (model.Transport, error)
	var failover func(error) (model.Transport, string)
	if selectedBackend == "gateway" {
		if gwURL == "" || gwKey == "" {
			return opts, baseCleanup, nil
		}
		newTransport = func(id string, _ bool) (model.Transport, error) {
			if gwOpenAI {
				return &model.OpenAICompatTransport{
					BaseURL: gwURL,
					APIKey:  gwKey,
					Tools:   runSurface(mcpEnv, id).Declarations(),
					ZDR:     zdrOf(),
					Retry:   retryPolicy(),
				}, nil
			}
			return &model.GatewayTransport{BaseURL: gwURL, APIKey: gwKey, Retry: retryPolicy()}, nil
		}
	} else if choice.Mode == account.Subscription {
		if driveAgyEnabled() {
			r, driveCleanup := tuiDriveRunner(workDir, settings, convo)
			return append(opts, tui.WithRunner(r), tui.WithPromptQueue(runtime.NewPromptQueue())), func() {
				driveCleanup()
				baseCleanup()
			}, nil
		}
		res := buildSubscriptionTransport(active.ID, modelID, runSurface(mcpEnv, modelID))
		if res.TOSViolation && hasActive && store.MarkTOSDisabled(active.ID) {
			persistAccounts(store, os.Stderr)
		}
		if res.Blocked != "" {
			return opts, baseCleanup, nil
		}
		newTransport, failover = tuiSubscriptionTransports(store, active, hasActive, res.Transport, modelID, mcpEnv, modelOf, zdrOf)
	} else {
		apiKey := resolveAPIKey()
		if apiKey == "" {
			return opts, baseCleanup, nil // no credential yet; first-run key capture (keySink) is wired
		}
		newTransport = func(id string, allowExternal bool) (model.Transport, error) {
			return apiKeyTransport(mcpEnv, id, apiKey, allowExternal && webSearchEnabled())
		}
	}
	tc := newTUITurnController(workDir, newTransport, mcpEnv, failover, settings, convo)
	return append(opts, tui.WithTurnController(tc), tui.WithPromptQueue(tc.Queue())), baseCleanup, nil
}

// tuiSubscriptionTransports builds the TUI's per-turn transport factory and
// failover callback for the subscription backend (AUTH-13). Building a
// subscription transport runs the bootstrap call, so one is cached per
// (account, model) pair: after the chain advances, the next turn builds on the
// account it moved to — with that account's own token — instead of reusing the
// exhausted account's transport. The failover callback is handed an ACCOUNT id
// (never a model id) and builds for the live /model and /zdr state.
func tuiSubscriptionTransports(
	store *account.Store,
	active account.Account,
	hasActive bool,
	first model.Transport,
	firstModel string,
	mcpEnv *runtime.Environment,
	modelOf func() string,
	zdrOf func() bool,
) (func(id string, allowExternal bool) (model.Transport, error), func(error) (model.Transport, string)) {
	var subMu sync.Mutex
	key := func(acct, modelID string) string { return acct + "\x00" + modelID }
	subs := map[string]model.Transport{key(active.ID, firstModel): first}
	buildSub := func(acct, modelID string) (model.Transport, error) {
		subMu.Lock()
		defer subMu.Unlock()
		if t, ok := subs[key(acct, modelID)]; ok {
			return t, nil
		}
		r := buildSubscriptionTransport(acct, modelID, runSurface(mcpEnv, modelID))
		if r.Blocked != "" {
			return nil, errors.New(r.Blocked)
		}
		subs[key(acct, modelID)] = r.Transport
		return r.Transport, nil
	}
	current := func() account.Account {
		if store != nil {
			if a, ok := store.Active(); ok {
				return a
			}
		}
		return active
	}
	newTransport := func(id string, allowExternal bool) (model.Transport, error) {
		a := current()
		if a.Mode != account.Subscription && a.ID != "" {
			apiKey := resolveAPIKey()
			if apiKey == "" {
				return nil, fmt.Errorf("account %q needs an api-key credential", a.ID)
			}
			return apiKeyTransport(mcpEnv, id, apiKey, allowExternal && webSearchEnabled())
		}
		return buildSub(a.ID, id)
	}
	if !hasActive || store == nil {
		return newTransport, nil
	}
	applyConfigFailover(store) // AUTH-13: seed the chain from config if unset
	viaAccount := transportForAccount(mcpEnv, modelOf, webSearchEnabled(), zdrOf)
	failover := buildFailover(store, active.ID, func(acctID string) (model.Transport, error) {
		a, ok := store.Get(acctID)
		if !ok {
			return nil, fmt.Errorf("no account %q", acctID)
		}
		if a.Mode == account.Subscription {
			if err := checkZDRForBackend(zdrOf != nil && zdrOf(), "", a.Mode, "", false); err != nil {
				return nil, err
			}
			return buildSub(acctID, modelOf())
		}
		return viaAccount(acctID)
	})
	return newTransport, failover
}

// readGitBranch resolves the active git branch by reading `.git/HEAD` directly
// in pure Go (zero subprocesses, sub-millisecond, preserving PERF-2 and PERF-3).
func readGitBranch(dir string) string {
	cur := strings.TrimSpace(dir)
	if cur == "" {
		return ""
	}
	for {
		dotGit := filepath.Join(cur, ".git")
		fi, err := os.Stat(dotGit)
		if err == nil {
			gitDir := dotGit
			if !fi.IsDir() {
				// Linked worktree / submodule `.git` file: `gitdir: <path>`.
				if raw, rerr := os.ReadFile(dotGit); rerr == nil {
					line := strings.TrimSpace(string(raw))
					if target, ok := strings.CutPrefix(line, "gitdir:"); ok {
						target = strings.TrimSpace(target)
						if !filepath.IsAbs(target) {
							target = filepath.Join(cur, target)
						}
						gitDir = target
					}
				}
			}
			headBytes, rerr := os.ReadFile(filepath.Join(gitDir, "HEAD"))
			if rerr != nil {
				return ""
			}
			head := strings.TrimSpace(string(headBytes))
			if ref, ok := strings.CutPrefix(head, "ref: "); ok {
				ref = strings.TrimSpace(ref)
				if br, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
					return br
				}
				return ref
			}
			if len(head) >= 7 {
				return head[:7]
			}
			return head
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return ""
		}
		cur = parent
	}
}

// markdownCommands maps the environment's discovered Markdown slash commands by
// name for the TUI (EXT-8).
func markdownCommands(env *runtime.Environment) map[string]tui.MarkdownCommand {
	if env == nil {
		return nil
	}
	out := map[string]tui.MarkdownCommand{}
	for _, c := range env.Commands {
		out[c.Name] = tui.MarkdownCommand{Description: c.Description, Body: c.Body}
	}
	return out
}

// apiKeyTransport builds the api-key transport for the TUI, with the MCP tool
// declarations and (when enabled) the delegate tool, pointed at apiHost().
func apiKeyTransport(mcpEnv *runtime.Environment, modelID, apiKey string, webSearch bool) (model.Transport, error) {
	t, err := runtime.BuildAPIKeyTransport(nil, apiHost(), modelID, apiKey, webSearch, runSurface(mcpEnv, modelID))
	if err != nil {
		return nil, err
	}
	t.Retry = retryPolicy() // MODEL-8
	return t, nil
}

// storeAPIKey writes a Gemini api key to the OS keychain under Gravity's own
// service (AUTH-7, SEC-1 — the key lives in the keychain, never a config file).
func storeAPIKey(key string) error {
	key = strings.TrimSpace(key)
	if key == "" {
		return fmt.Errorf("the key is empty")
	}
	kr, err := keyring.OS()
	if err != nil {
		return fmt.Errorf("no keychain available: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return kr.Set(ctx, keyring.Service, apiKeyAccount, key)
}

// commandInfo answers the data-backed TUI slash commands (TUI-14) by calling the
// same read-only logic the CLI subcommands use and returning the text to show. It
// returns (_, false) for a command it does not own, so the TUI falls back to the
// command's one-line help.
// commandInfo answers the data-backed TUI slash commands (TUI-14) with default
// runtime context (preserved for direct callers and unit tests).
func commandInfo(cwd string, modelOf func() string, convo *tuiConvo) func(name, arg string) (string, bool) {
	sbxState, _ := runtime.DecideSandbox(setting("sandbox.mode"))
	return commandInfoWithContext(cwd, modelOf, defaultPermission, readGitBranch(cwd), sbxState, nil, convo)
}

func commandInfoWithContext(cwd string, modelOf, modeOf func() string, gitBranch string, sbxState sandbox.State, mcpEnv *runtime.Environment, convo *tuiConvo) func(name, arg string) (string, bool) {
	return commandInfoWithWave2(cwd, modelOf, modeOf, gitBranch, sbxState, mcpEnv, convo, redactorFor(cwd), nil, nil, nil)
}

func commandInfoWithWave2(
	cwd string,
	modelOf, modeOf func() string,
	gitBranch string,
	sbxState sandbox.State,
	mcpEnv *runtime.Environment,
	convo *tuiConvo,
	red *redact.Redactor,
	curFast, curZDR *atomic.Bool,
	checkZDR func() error,
) func(name, arg string) (string, bool) {
	return commandInfoWithWave3(cwd, modelOf, modeOf, gitBranch, sbxState, mcpEnv, convo, red, curFast, curZDR, checkZDR, nil)
}

func commandInfoWithWave3(
	cwd string,
	modelOf, modeOf func() string,
	gitBranch string,
	sbxState sandbox.State,
	mcpEnv *runtime.Environment,
	convo *tuiConvo,
	red *redact.Redactor,
	curFast, curZDR *atomic.Bool,
	checkZDR func() error,
	sched *schedule.Scheduler,
) func(name, arg string) (string, bool) {
	var schedOf func() (*schedule.Scheduler, error)
	if sched != nil {
		schedOf = func() (*schedule.Scheduler, error) { return sched, nil }
	}
	return commandInfoWithWave3Dynamic(cwd, modelOf, modeOf, gitBranch, sbxState, mcpEnv, convo, red, curFast, curZDR, checkZDR, schedOf, context.Background())
}

func commandInfoWithWave3Dynamic(
	cwd string,
	modelOf, modeOf func() string,
	gitBranch string,
	sbxState sandbox.State,
	mcpEnv *runtime.Environment,
	convo *tuiConvo,
	red *redact.Redactor,
	curFast, curZDR *atomic.Bool,
	checkZDR func() error,
	schedOf func() (*schedule.Scheduler, error),
	lifetime context.Context,
) func(name, arg string) (string, bool) {
	if lifetime == nil {
		lifetime = context.Background()
	}
	zdrNow := func() bool {
		if curZDR != nil {
			return curZDR.Load()
		}
		return zdrOnlyEnabled()
	}
	return func(name, arg string) (string, bool) {
		var b strings.Builder
		if gapiSlashCommands[name] {
			// GAPI-1/3: never block Update; run as a cancellable background job.
			if convo == nil {
				return name + " is not available in this session", true
			}
			return startGapiSlash(convo.apiJobManager(lifetime), name, arg, zdrNow(), red), true
		}
		switch name {
		case "/usage", "/cost":
			cmdUsage(cli.Invocation{}, &b)
		case "/account":
			cmdAuth(cli.Invocation{Command: "status"}, &b)
		case "/doctor":
			cmdDoctor(cli.Invocation{}, &b)
		case "/status":
			sess, sid := convo.activeSession()
			title := ""
			if sess != nil {
				title = sess.Title()
			}
			if sid == "" {
				sid = "(none)"
			}
			if title == "" {
				title = "(untitled)"
			}
			branch := gitBranch
			if branch == "" {
				branch = "-"
			}
			fmt.Fprintf(&b, "session:   %s · %s\n", sid, title)
			fmt.Fprintf(&b, "model:     %s\n", modelOf())
			fmt.Fprintf(&b, "mode:      %s\n", modeOf())
			fmt.Fprintf(&b, "sandbox:   %s\n", sbxState)
			fmt.Fprintf(&b, "workspace: %s (git: %s)\n", cwd, branch)
		case "/permissions":
			pol, perr := loadPolicy(cwd)
			fmt.Fprintf(&b, "permission mode: %s\n", modeOf())
			if perr != nil {
				fmt.Fprintf(&b, "policy: %v", perr)
			} else if len(pol.Rules) == 0 {
				fmt.Fprint(&b, "policy rules: none configured (check actions with /policy <command>)")
			} else {
				fmt.Fprintf(&b, "policy rules (%d):\n", len(pol.Rules))
				for _, r := range pol.Rules {
					var parts []string
					if r.Tool != "" {
						parts = append(parts, "tool="+r.Tool)
					}
					if r.CommandPrefix != "" {
						parts = append(parts, "cmd="+r.CommandPrefix)
					}
					if r.PathPrefix != "" {
						parts = append(parts, "path="+r.PathPrefix)
					}
					if r.Host != "" {
						parts = append(parts, "host="+r.Host)
					}
					fmt.Fprintf(&b, "  %-6s %s\n", r.Effect, strings.Join(parts, " "))
				}
			}
		case "/hooks":
			if mcpEnv == nil || mcpEnv.Hooks == nil || !mcpEnv.Hooks.Any() {
				fmt.Fprint(&b, "no lifecycle hooks configured")
			} else {
				lines := mcpEnv.Hooks.Summary()
				fmt.Fprintf(&b, "configured lifecycle hooks (%d):\n", len(lines))
				for _, l := range lines {
					fmt.Fprintf(&b, "  %s\n", l)
				}
			}
		case "/mcp":
			cmdMCPManage(cli.Invocation{Command: "list"}, &b)
		case "/model":
			fmt.Fprintf(&b, "model: %s", modelOf())
		case "/policy":
			if arg == "" {
				fmt.Fprint(&b, "check an action with /policy <command> — e.g. /policy rm -rf /")
			} else {
				cmdPolicyCheckIn(cwd, cli.Invocation{Command: "check", Positionals: []string{arg}}, &b, &b)
			}
		case "/jobs": // SHELL-2: the background jobs this session started; /jobs stop <id> ends one
			if id, ok := strings.CutPrefix(arg, "stop "); ok {
				fmt.Fprint(&b, convo.stopJob(strings.TrimSpace(id)))
			} else if id, ok := strings.CutPrefix(arg, "show "); ok {
				if out, found := convo.apiJobManager(lifetime).show(strings.TrimSpace(id), red); found {
					fmt.Fprint(&b, out)
				} else {
					fmt.Fprintf(&b, "no background Gemini API job %s", strings.TrimSpace(id))
				}
			} else if jl := convo.jobLines(); jl != "" {
				fmt.Fprint(&b, jl)
			} else {
				fmt.Fprint(&b, "no background jobs — /jobs stop <id> ends a running one")
			}
		case "/plan": // PLAN-1: the model's current todo list
			if pl := convo.planLines(); pl != "" {
				fmt.Fprint(&b, pl)
			} else {
				fmt.Fprint(&b, "no plan yet — the model maintains one with update_plan")
			}
		case "/compact": // CTX-5: free context now
			fmt.Fprint(&b, convo.compact())
		case "/resume": // TUI-15: continue the previous session in this directory
			fmt.Fprint(&b, convo.resume())
		case "/fork": // SESS-2: fork the current session
			fmt.Fprint(&b, convo.fork(arg))
		case "/agents": // AGENT-1..3: subagent kinds, tool subsets, and caps
			state := "off (enable with gty config set agents.enabled true)"
			if delegationEnabled() {
				state = "on"
			}
			fmt.Fprintf(&b, "subagents: %s · max depth %d · max concurrency %d\n", state, agents.MaxDepth, agents.MaxConcurrency)
			for _, k := range []agents.Kind{agents.Explore, agents.Review, agents.Worker} {
				fmt.Fprintf(&b, "  %-8s tools: %s\n", k, strings.Join(agents.ToolSubset(k), ", "))
			}
		case "/memory": // MEM-1: persistent global & per-repo memory
			fmt.Fprint(&b, handleMemorySlashCommand(cwd, arg, red))
		case "/init": // MEM-2: repo analyzer & AGENTS.md/GEMINI.md draft (preview-first)
			fmt.Fprint(&b, handleInitSlashCommand(cwd, arg))
		case "/add-dir": // WS-7: authorize companion workspace directory
			if strings.TrimSpace(arg) == "" {
				dirs := convo.getExtraDirs()
				if len(dirs) == 0 {
					fmt.Fprint(&b, "no extra directories added — usage: /add-dir <path>")
				} else {
					fmt.Fprintf(&b, "extra workspace directories (%d):\n  %s", len(dirs), strings.Join(dirs, "\n  "))
				}
			} else if added, err := convo.addDir(arg); err != nil {
				fmt.Fprintf(&b, "add-dir refused: %v", err)
			} else {
				fmt.Fprintf(&b, "added workspace directory: %s", added)
			}
		case "/fast": // MODEL-14: toggle low-latency fast routing
			next := true
			if curFast != nil {
				switch strings.ToLower(strings.TrimSpace(arg)) {
				case "on", "true", "enable":
					next = true
				case "off", "false", "disable":
					next = false
				default:
					next = !curFast.Load()
				}
				curFast.Store(next)
			} else if strings.EqualFold(strings.TrimSpace(arg), "off") {
				next = false
			}
			if next {
				fastModel, _ := resolveFastRouting(modelOf(), "", true)
				fmt.Fprintf(&b, "fast routing: on (tier: %s, thinking: low)", fastModel)
			} else {
				fmt.Fprint(&b, "fast routing: off")
			}
		case "/zdr": // MODEL-14: toggle Zero Data Retention fail-closed routing
			next := true
			if curZDR != nil {
				switch strings.ToLower(strings.TrimSpace(arg)) {
				case "on", "true", "enable":
					next = true
				case "off", "false", "disable":
					next = false
				default:
					next = !curZDR.Load()
				}
				curZDR.Store(next)
			} else if strings.EqualFold(strings.TrimSpace(arg), "off") {
				next = false
			}
			if next {
				if checkZDR != nil {
					if zerr := checkZDR(); zerr != nil {
						fmt.Fprintf(&b, "zdr routing: on (will fail closed on active backend: %v)", zerr)
						break
					}
				}
				fmt.Fprint(&b, "zdr routing: on (Zero Data Retention enforced)")
			} else {
				fmt.Fprint(&b, "zdr routing: off")
			}
		case "/schedule": // EXT-14b: bounded session-scoped recurring tasks
			if schedOf == nil {
				fmt.Fprint(&b, "scheduler is not available in this session")
			} else if sched, serr := schedOf(); serr != nil || sched == nil {
				if serr != nil {
					fmt.Fprintf(&b, "schedule error: %v", serr)
				} else {
					fmt.Fprint(&b, "scheduler is not available in this session")
				}
			} else if out, err := HandleScheduleCommand(sched, arg); err != nil {
				fmt.Fprintf(&b, "schedule error: %v", err)
			} else {
				fmt.Fprint(&b, out)
			}
		default:
			return "", false
		}
		return strings.TrimRight(b.String(), "\n"), true
	}
}

// tuiRunner builds the TUI's loop runner over one transport. One session spans
// the whole interactive conversation (SESS-1). failover is wired only for the
// subscription backend; nil for api-key.
// tuiConvo is the per-session conversation and edit state the TUI threads across
// prompts, so the agent has memory (SESS-1) and /rewind can undo the last turn's
// edits and drop it from the conversation (EDIT-10, SESS-3).
type tuiConvo struct {
	mu       sync.Mutex
	cwd      string
	ws       *workspace.Workspace
	history  []model.Content
	editHist *edit.History
	tracker  *edit.Tracker     // read-before-write record, shared across prompts (EDIT-1)
	jobs     *shell.JobManager // background jobs, shared across prompts (SHELL-2)
	plan     *plan.Plan        // the todo list, shared across prompts (PLAN-1)
	turn     int
	marks    []int // len(history) at the start of each prompt
	gen      int   // incremented on clear so long-lived runners start fresh sessions (SESS-7)
	onClears []func()

	sess        *session.Session // the live session, to save the conversation (TUI-15)
	resumeRoot  string           // where a resumable session lives (TUI-15)
	resumeID    string           // the resumable session's id, "" when none
	resumeTurns int              // how many turns it holds, for the offer

	// Wave 2 per-session state shared across TUI turns (EDIT-11, CTX-10/11, WS-7).
	extraDirs        []string
	multiWS          *workspace.MultiWorkspace
	lspPool          *edit.LSPPool
	nestedTracker    *gctx.NestedInstructionTracker
	mcpToolJSON      []string
	skillsText       string
	lastPromptTokens int
	lastCachedTokens int

	apiJobs *gapiSlashJobs // background Gemini API slash commands (GAPI-1/3)
}

func (c *tuiConvo) recordUsage(promptTokens, cachedTokens int) {
	if c == nil || promptTokens <= 0 {
		return
	}
	c.mu.Lock()
	c.lastPromptTokens = promptTokens
	c.lastCachedTokens = cachedTokens
	c.mu.Unlock()
}

func (c *tuiConvo) setContextMeta(env *runtime.Environment) {
	if env == nil {
		return
	}
	var mcpJSON []string
	for _, d := range env.MCPDecls {
		if b, err := json.Marshal(d); err == nil {
			mcpJSON = append(mcpJSON, string(b))
		}
	}
	c.mu.Lock()
	c.mcpToolJSON = mcpJSON
	c.skillsText = env.SkillsText
	c.mu.Unlock()
}

func (c *tuiConvo) setLSPPool(p *edit.LSPPool) {
	c.mu.Lock()
	old := c.lspPool
	c.lspPool = p
	c.mu.Unlock()
	if old != nil && old != p {
		_ = old.Close()
	}
}

func (c *tuiConvo) getLSPPool() *edit.LSPPool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.lspPool
}

func (c *tuiConvo) closeLSPPool() {
	c.setLSPPool(nil)
}

func (c *tuiConvo) addDir(raw string) (string, error) {
	c.mu.Lock()
	cwd := c.cwd
	cur := append([]string(nil), c.extraDirs...)
	c.mu.Unlock()

	target := strings.TrimSpace(raw)
	if target != "" && !filepath.IsAbs(target) && cwd != "" {
		target = filepath.Join(cwd, target)
	}
	home, _ := os.UserHomeDir()
	mw, err := workspace.NewMultiWithHome(cwd, home, cur...)
	if err != nil {
		return "", err
	}
	if err := mw.AddDir(target); err != nil {
		return "", err
	}
	added := ""
	if len(mw.ExtraRoots) > 0 {
		added = mw.ExtraRoots[len(mw.ExtraRoots)-1]
	} else {
		added = mw.Primary.Root
	}
	c.mu.Lock()
	c.extraDirs = append([]string(nil), mw.ExtraRoots...)
	c.multiWS = mw
	c.mu.Unlock()
	rescanSecrets(added, redactorFor(cwd))
	return added, nil
}

func (c *tuiConvo) getExtraDirs() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.extraDirs) == 0 {
		return nil
	}
	return append([]string(nil), c.extraDirs...)
}

func (c *tuiConvo) multiWorkspace() *workspace.MultiWorkspace {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.multiWS
}

// shareTracker gives the loop's edit engine the conversation's read tracker, so
// a file read on an earlier prompt can be edited on a later one.
func (c *tuiConvo) shareTracker(l *runtime.Loop) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.tracker == nil {
		c.tracker = edit.NewTracker()
	}
	l.Exec.Edit = edit.NewEngine(l.Exec.WS, c.tracker)
	l.Exec.Edit.Hist = c.editHist
	l.Exec.Edit.Turn = c.turn
	// Background jobs, plan, and nested-instruction deduplication persist across
	// prompts (SHELL-2, PLAN-1, CTX-10).
	if c.jobs == nil {
		c.jobs = l.Exec.Jobs
	} else {
		l.Exec.Jobs = c.jobs
	}
	if c.plan == nil {
		c.plan = l.Exec.Plan
	} else {
		l.Exec.Plan = c.plan
	}
	if c.nestedTracker == nil && l.NestedInstructions != nil {
		c.nestedTracker = l.NestedInstructions
	} else if c.nestedTracker != nil {
		l.NestedInstructions = c.nestedTracker
	}
}

// jobLines renders the shared background jobs for /jobs (SHELL-2); "" when none.
func (c *tuiConvo) jobLines() string {
	c.mu.Lock()
	jm := c.jobs
	api := c.apiJobs
	c.mu.Unlock()
	var b strings.Builder
	if jm != nil {
		for _, j := range jm.List() {
			state := "running"
			if !j.Running {
				state = fmt.Sprintf("exited %d", j.ExitCode)
			}
			fmt.Fprintf(&b, "%s  %s\n", j.ID, state)
		}
	}
	if al := api.lines(); al != "" {
		b.WriteString(al)
	}
	return strings.TrimRight(b.String(), "\n")
}

// stopJob ends a background job by id (SHELL-2) — a shell job or a
// background Gemini API slash command — and reports it.
func (c *tuiConvo) stopJob(id string) string {
	c.mu.Lock()
	jm := c.jobs
	api := c.apiJobs
	c.mu.Unlock()
	if id == "" {
		return "no job to stop"
	}
	if api != nil && api.owns(id) {
		return api.cancel(id)
	}
	if jm == nil {
		return "no job to stop"
	}
	jm.Stop(id)
	return "stopped " + id
}

// stopAllJobs ends every running background shell job and background Gemini
// API slash command this session started (SHELL-2), so neither /clear nor
// quitting the TUI leaves an orphaned process group or in-flight request.
func (c *tuiConvo) stopAllJobs() {
	if c == nil {
		return
	}
	c.mu.Lock()
	jm := c.jobs
	api := c.apiJobs
	c.mu.Unlock()
	if jm != nil {
		for _, j := range jm.List() {
			if j.Running {
				jm.Stop(j.ID)
			}
		}
	}
	if api != nil {
		api.cancelAll()
	}
}

// apiJobManager returns the session's background Gemini API job manager,
// creating it bound to parent (the TUI lifetime context) on first use.
func (c *tuiConvo) apiJobManager(parent context.Context) *gapiSlashJobs {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.apiJobs == nil {
		c.apiJobs = newGapiSlashJobs(parent)
	}
	return c.apiJobs
}

// saveHistory persists history to sess, reporting a failure instead of
// discarding it: a silently unsaved history is lost on the next resume.
func saveHistory(sess *session.Session, history []model.Content) error {
	if sess == nil {
		return nil
	}
	data, err := json.Marshal(history)
	if err != nil {
		return fmt.Errorf("encode conversation history: %w", err)
	}
	if err := sess.SaveHistory(data); err != nil {
		return fmt.Errorf("save conversation history: %w", err)
	}
	return nil
}

// reportHistoryErr logs a history persistence failure to stderr and the
// diagnostic log.
func reportHistoryErr(err error) {
	if err == nil {
		return
	}
	fmt.Fprintln(os.Stderr, "gty:", err)
	if diagLog != nil {
		diagLog.Warn("conversation history not saved", map[string]string{"error": err.Error()})
	}
}

// planLines renders the shared plan for /plan (PLAN-1); "" when empty.
func (c *tuiConvo) planLines() string {
	c.mu.Lock()
	p := c.plan
	c.mu.Unlock()
	if p == nil {
		return ""
	}
	items := p.Snapshot()
	if len(items) == 0 {
		return ""
	}
	mark := map[plan.Status]string{plan.Done: "☒", plan.InProgress: "◐", plan.Pending: "☐", plan.Blocked: "⊘"}
	var b strings.Builder
	for _, it := range items {
		m := mark[it.Status]
		if m == "" {
			m = "☐"
		}
		fmt.Fprintf(&b, "%s %s\n", m, it.Text)
	}
	return strings.TrimRight(b.String(), "\n")
}

// compact compacts the conversation now and returns a note for the user
// (/compact, CTX-5). It drops the middle of the transcript, keeping the goal and
// the recent turns, and shifts/clamps rewind marks to stay consistent with the
// compacted history slice.
func (c *tuiConvo) compact() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	before := len(c.history)
	out, dropped := runtime.ForceCompact(c.history)
	if dropped == 0 {
		return "nothing to compact yet"
	}
	c.history = out
	shift := before - len(out)
	for i, m := range c.marks {
		if m <= shift+1 {
			c.marks[i] = min(m, len(out))
			if m > 1 {
				c.marks[i] = 2 // after head + snapshot
			}
		} else {
			c.marks[i] = m - shift
		}
		if c.marks[i] > len(out) {
			c.marks[i] = len(out)
		}
	}
	if err := saveHistory(c.sess, c.history); err != nil {
		return fmt.Sprintf("compacted: %d turns summarised, %d kept — but %v", dropped, len(out), err)
	}
	return fmt.Sprintf("compacted: %d turns summarised, %d kept", dropped, len(out))
}

func (c *tuiConvo) setSession(sess *session.Session) {
	c.mu.Lock()
	old := c.sess
	c.sess = sess
	c.mu.Unlock()
	if old != nil && old != sess {
		_ = old.Close()
	}
}

func (c *tuiConvo) activeSession() (*session.Session, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sess == nil {
		return nil, ""
	}
	return c.sess, c.sess.ID
}

func (c *tuiConvo) generation() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gen
}

func (c *tuiConvo) addOnClear(fn func()) {
	if fn == nil {
		return
	}
	c.mu.Lock()
	c.onClears = append(c.onClears, fn)
	c.mu.Unlock()
}

func (c *tuiConvo) closeSession() {
	c.setSession(nil)
}

// clear resets conversation history, rewind marks, edit history/tracker, and
// plan, closes any active session cleanly, and opens a fresh session log in the
// same session root when one was attached (SESS-7).
func (c *tuiConvo) clear() error {
	// The cleared session's background jobs end with it (SHELL-2).
	c.stopAllJobs()
	c.mu.Lock()
	old := c.sess
	onClears := make([]func(), len(c.onClears))
	copy(onClears, c.onClears)
	cwd := c.cwd
	c.history = nil
	c.marks = nil
	c.turn = 0
	c.editHist = edit.NewHistory()
	c.tracker = edit.NewTracker()
	var planErr error
	if c.plan != nil {
		if err := c.plan.Replace(nil); err != nil {
			planErr = fmt.Errorf("reset plan: %w", err)
		}
	}
	c.plan = &plan.Plan{}
	c.jobs = nil
	if c.nestedTracker != nil {
		c.nestedTracker.Reset()
	}
	c.resumeID = ""
	c.resumeTurns = 0
	c.lastPromptTokens = 0
	c.lastCachedTokens = 0
	c.gen++
	c.sess = nil
	c.mu.Unlock()

	for _, fn := range onClears {
		if fn != nil {
			fn()
		}
	}
	if old == nil {
		return planErr
	}
	root := filepath.Dir(old.Dir)
	closeErr := old.Close()
	fresh, openErr := startSessionIn(root, cwd)
	if openErr == nil {
		c.setSession(fresh)
	}
	if closeErr != nil {
		return fmt.Errorf("close prior session: %w", closeErr)
	}
	if openErr != nil {
		return fmt.Errorf("open new session: %w", openErr)
	}
	return planErr
}

func newTuiConvo(cwd string) *tuiConvo {
	ws, _ := workspace.New(cwd)
	return &tuiConvo{cwd: cwd, ws: ws, editHist: edit.NewHistory()}
}

// begin starts a prompt: it bumps the turn, marks where the history stands, and
// returns the history to seed and the edit log and turn to tag edits with.
func (c *tuiConvo) begin() ([]model.Content, *edit.History, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.turn++
	c.marks = append(c.marks, len(c.history))
	return c.history, c.editHist, c.turn
}

func (c *tuiConvo) commit(history []model.Content) {
	c.mu.Lock()
	c.history = history
	sess := c.sess
	c.mu.Unlock()
	// Persist the conversation so a later launch can resume it (TUI-15). The
	// history the model saw is already redacted (WS-6) and the file sits at 0600
	// in the session dir, the same protection as the event log.
	reportHistoryErr(saveHistory(sess, history))
}

// resume loads a saved conversation into this convo so the next prompt continues
// it (TUI-15), returning a note. It is a no-op when there is nothing to resume.
func (c *tuiConvo) resume() string {
	c.mu.Lock()
	root, id := c.resumeRoot, c.resumeID
	c.mu.Unlock()
	if id == "" {
		return "no previous session to resume in this directory"
	}
	data, ok := session.HistoryBytes(root, id)
	if !ok {
		return "the previous session has no saved conversation to resume"
	}
	var hist []model.Content
	if err := json.Unmarshal(data, &hist); err != nil || len(hist) == 0 {
		return "the previous session's conversation could not be read"
	}
	c.mu.Lock()
	c.history = hist
	c.resumeID = "" // resume once
	c.mu.Unlock()
	turns := countUserTurns(hist)
	if turns == 0 {
		turns = len(hist)
	}
	return fmt.Sprintf("resumed the previous session — %s of context restored; your next message continues it", formatTurnCount(turns))
}

// fork creates a forked copy of the active session (SESS-2, TUI-14 /fork).
func (c *tuiConvo) fork(name string) string {
	c.mu.Lock()
	sess := c.sess
	turn := c.turn
	c.mu.Unlock()
	if sess == nil {
		return "no active session to fork yet — send a prompt first"
	}
	dst := strings.TrimSpace(name)
	if dst == "" {
		dst = fmt.Sprintf("%s-fork-%d", sess.ID, time.Now().Unix())
	}
	root := session.DefaultRoot()
	if sess.Dir != "" {
		root = filepath.Dir(sess.Dir) // the session's own root, not the default one
	}
	forked, err := session.Fork(root, sess.ID, dst, turn)
	if err != nil {
		return "fork failed: " + err.Error()
	}
	_ = forked.Close()
	return fmt.Sprintf("forked session %s → %s (at turn %d)", sess.ID, dst, turn)
}

// rewind undoes the last prompt: it restores every file that prompt changed and
// truncates the conversation back to before it (EDIT-10, SESS-3).
func (c *tuiConvo) rewind() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.turn == 0 || len(c.marks) == 0 {
		return "nothing to rewind", nil
	}
	resolve := func(p string) (string, error) {
		if c.multiWS != nil {
			return c.multiWS.Resolve(p)
		}
		return c.ws.Resolve(p)
	}
	read := func(p string) ([]byte, error) {
		abs, err := resolve(p)
		if err != nil {
			return nil, err
		}
		return os.ReadFile(abs)
	}
	write := func(p string, b []byte) error {
		abs, err := resolve(p)
		if err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if fi, serr := os.Stat(abs); serr == nil {
			mode = fi.Mode().Perm()
		}
		return os.WriteFile(abs, b, mode)
	}
	remove := func(p string) error {
		abs, err := resolve(p)
		if err != nil {
			return err
		}
		return os.Remove(abs)
	}
	if err := c.editHist.Rewind(c.turn-1, read, write, remove); err != nil {
		return "", err
	}
	// Drop the rewound turn's snapshots so a later rewind cannot reapply them once
	// this turn number is reused (data-integrity fix).
	c.editHist.Truncate(c.turn - 1)
	at := c.marks[len(c.marks)-1]
	if at <= len(c.history) {
		c.history = c.history[:at]
	}
	c.marks = c.marks[:len(c.marks)-1]
	c.turn--
	c.lastPromptTokens = 0
	c.lastCachedTokens = 0
	if err := saveHistory(c.sess, c.history); err != nil {
		return "", fmt.Errorf("rewound the files, but %w", err)
	}
	return "rewound the last turn — files and conversation restored", nil
}

// destructiveCallReason reports whether a tool call contains a POL-4/POL-7
// destructive command (including inside `code_mode_exec` shell scripts or
// pipeline `run_command` steps) and returns the deterministic reason.
func destructiveCallReason(c model.FunctionCall) (bool, string) {
	switch c.Name {
	case "run_command":
		if cmd, _ := c.Args["command"].(string); cmd != "" {
			return policy.IsDestructiveCompound(cmd)
		}
	case codemode.ToolName:
		if script, _ := c.Args["script"].(string); script != "" {
			if d, why := policy.IsDestructiveCompound(script); d {
				return true, why
			}
		}
		if rawSteps, ok := c.Args["steps"]; ok {
			var stepMaps []map[string]any
			switch s := rawSteps.(type) {
			case []any:
				for _, item := range s {
					if m, ok := item.(map[string]any); ok {
						stepMaps = append(stepMaps, m)
					}
				}
			case []map[string]any:
				stepMaps = s
			}
			for _, sm := range stepMaps {
				toolName, _ := sm["tool"].(string)
				if toolName != "run_command" {
					continue
				}
				stepArgs, _ := sm["args"].(map[string]any)
				if cmd, _ := stepArgs["command"].(string); cmd != "" {
					if d, why := policy.IsDestructiveCompound(cmd); d {
						return true, why
					}
				}
			}
		}
	}
	return false, ""
}

// destructiveCall reports whether a tool call is a POL-4/POL-7 destructive
// command, so the TUI always asks for it and never auto-approves it (TUI-10).
func destructiveCall(c model.FunctionCall) bool {
	d, _ := destructiveCallReason(c)
	return d
}

// approvalPrompt renders a tool call for the approval dialog (TUI-10), sanitised:
// control characters and ANSI escapes are stripped so a crafted command or path
// cannot spoof the dialog, newlines are shown visibly, and the text is truncated.
func approvalPrompt(c model.FunctionCall) string {
	detail := ""
	switch c.Name {
	case "run_command":
		detail, _ = c.Args["command"].(string)
	case codemode.ToolName:
		detail = codeModeApprovalSubject(c)
	default:
		detail, _ = c.Args["path"].(string)
	}
	detail = sanitizeApproval(detail)
	if detail == "" {
		return c.Name
	}
	return c.Name + ": " + detail
}

// isBiDiFormatRune reports whether r is a Unicode bidirectional formatting
// character that can visually reorder characters in an approval dialog (TUI-10).
func isBiDiFormatRune(r rune) bool {
	return r == 0x061C ||
		r == 0x200E || r == 0x200F ||
		(r >= 0x202A && r <= 0x202E) ||
		(r >= 0x2066 && r <= 0x2069)
}

// sanitizeApproval strips control, ANSI and Unicode BiDi override characters
// from text shown in the approval dialog, makes newlines visible, and when
// truncating long commands preserves both the leading prefix and trailing
// segment with the total byte length so a malicious tail cannot hide behind an
// ellipsis (TUI-10).
func sanitizeApproval(s string) string {
	const (
		maxLen  = 200
		headCap = 100
		tailCap = 80
	)
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r == '\n' || r == '\r':
			b.WriteString("⏎ ")
		case r == '\t':
			b.WriteByte(' ')
		case r < 0x20 || (r >= 0x7f && r <= 0x9f) || isBiDiFormatRune(r):
			// drop C0/C1 control characters (including ESC) and BiDi overrides
		default:
			b.WriteRune(r)
		}
	}
	clean := strings.TrimSpace(b.String())
	if len(clean) <= maxLen {
		return clean
	}
	headEnd := headCap
	if headEnd > len(clean) {
		headEnd = len(clean)
	}
	for headEnd > 0 && !utf8.RuneStart(clean[headEnd]) {
		headEnd--
	}
	tailStart := len(clean) - tailCap
	if tailStart < headEnd {
		tailStart = headEnd
	}
	for tailStart < len(clean) && !utf8.RuneStart(clean[tailStart]) {
		tailStart++
	}
	return fmt.Sprintf("%s …[%d bytes total]… %s", strings.TrimRight(clean[:headEnd], " "), len(clean), strings.TrimLeft(clean[tailStart:], " "))
}

// runHeadless assembles the loop and runs one prompt, returning the CLI-5 exit
// code. It uses the api-key backend from GEMINI_API_KEY (the simplest real path);
// without a key it reports that auth is needed rather than failing opaquely.
// runHeadlessWithSchema assembles the loop and runs one prompt (with optional
// `--json-schema` enforcement), returning the CLI-5 exit code.
func runHeadlessWithSchema(promptText, format, permission, backend string, review bool, schemaSpec string) int {
	mode := runtime.PermissionMode(permission)
	if !runtime.ValidMode(mode) {
		fmt.Fprintf(os.Stderr, "gty: unknown --permission %q (use auto, accept-edits, ask or plan)\n", permission)
		return outcome.ExitUsage
	}
	f := runtime.OutputFormat(format)
	if !runtime.ValidFormat(f) {
		fmt.Fprintf(os.Stderr, "gty: unknown --output-format %q (use text, json or stream-json)\n", format)
		return outcome.ExitUsage
	}
	if backend != "" && backend != "subscription" && backend != "api-key" && backend != "gateway" {
		fmt.Fprintf(os.Stderr, "gty: unknown --backend %q (use subscription, api-key or gateway)\n", backend)
		return outcome.ExitUsage
	}
	var schema *runtime.JSONSchema
	if strings.TrimSpace(schemaSpec) != "" {
		s, err := runtime.LoadJSONSchema(schemaSpec)
		if err != nil {
			fmt.Fprintln(os.Stderr, "gty --json-schema:", err)
			return outcome.ExitUsage
		}
		schema = s
	}
	modelID := defaultModelID() // model.default (MODEL-11)
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return outcome.ExitError
	}

	// Default subscription path: drive the real agy binary (MODEL-9) for all
	// headless formats (text, json, stream-json) and --review when no --json-schema,
	// --zdr, or loop-only Wave 2 flag requires Gravity's direct loop.
	if schema == nil && canDriveAgy(backend) {
		store, _ := account.Load(accountsPath())
		active, hasActive := account.Account{}, false
		if store != nil {
			active, hasActive = store.Active()
		}
		if choice := resolveBackend(active, hasActive, backend); choice.Blocked == "" && choice.Mode == account.Subscription {
			return runDriveAgy(cwd, promptText, string(mode), f, review, os.Stdout)
		}
	}

	l, mcpEnv, code := prepareLoop(cwd, modelID, mode, backend)
	if code != 0 {
		return code
	}
	defer mcpEnv.Close()
	if sess, sid := startSession(cwd); sess != nil {
		l.Session = sess // persist the run (SESS-1), so gty sessions list|search read it
		l.SessionID = sid
		defer sess.Close()
	}
	if schema != nil {
		code = runtime.RunHeadlessStructured(context.Background(), l, promptText, schema, f, os.Stdout)
	} else {
		code = runtime.RunHeadless(context.Background(), l, promptText, f, os.Stdout)
	}
	if review && code == outcome.ExitDone {
		fmt.Fprintln(os.Stdout, runReview(l.Transport, cwd, modelID, promptText))
	}
	return code
}

// runStreamJSONStdin drives multi-turn NDJSON stdin sessions (`--input-format
// stream-json`, CLI-9) with optional `--json-schema` enforcement.
func runStreamJSONStdin(permission, backend, schemaSpec string) int {
	mode := runtime.PermissionMode(permission)
	if !runtime.ValidMode(mode) {
		fmt.Fprintf(os.Stderr, "gty: unknown --permission %q (use auto, accept-edits, ask or plan)\n", permission)
		return outcome.ExitUsage
	}
	var schema *runtime.JSONSchema
	if strings.TrimSpace(schemaSpec) != "" {
		s, err := runtime.LoadJSONSchema(schemaSpec)
		if err != nil {
			fmt.Fprintln(os.Stderr, "gty --json-schema:", err)
			return outcome.ExitUsage
		}
		schema = s
	}
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return outcome.ExitError
	}
	l, mcpEnv, code := prepareLoop(cwd, defaultModelID(), mode, backend)
	if code != 0 {
		return code
	}
	defer mcpEnv.Close()
	if sess, sid := startSession(cwd); sess != nil {
		l.Session = sess
		l.SessionID = sid
		defer sess.Close()
	}
	return runtime.RunStreamJSONInput(context.Background(), l, os.Stdin, os.Stdout, runtime.StreamInputOptions{
		Schema: schema,
	})
}

// runSplashDemo renders the launch sequence to stdout without the alt-screen:
// `gty splash` animates it once; `gty splash --frame N` prints a single frame.
func runSplashDemo(args []string) {
	caps := theme.Detect()
	a := splash.New(72, 16)

	for i := 0; i < len(args); i++ {
		if args[i] == "--frame" && i+1 < len(args) {
			n, err := strconv.Atoi(args[i+1])
			if err != nil || n < 0 || n >= a.Frames() {
				fmt.Fprintln(os.Stderr, "gty splash: --frame must be 0..", a.Frames()-1)
				os.Exit(1)
			}
			fmt.Println(a.RenderANSI(n, caps))
			return
		}
	}

	for f := 0; f < a.Frames(); f++ {
		if f > 0 {
			fmt.Printf("\x1b[%dA", 16)
		}
		fmt.Println(a.RenderANSI(f, caps))
		time.Sleep(time.Second / 30)
	}
}

// runScreenReader is the --screen-reader session (TUI-13): a linear, append-only
// transcript with no cursor movement, for a screen reader. Each prompt is read
// from stdin and run through a wired loop; the reply and each tool receipt are
// emitted as labelled plain-text lines. An empty line quits.
func runScreenReader(permission, backend string) int {
	mode := runtime.PermissionMode(permission)
	if !runtime.ValidMode(mode) {
		fmt.Fprintf(os.Stderr, "gty: unknown --permission %q\n", permission)
		return outcome.ExitUsage
	}
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return outcome.ExitError
	}
	modelID := defaultModelID()
	sr := tui.NewScreenReader(os.Stdout)
	sr.Line("gravity", "screen-reader mode. Type a request; an empty line quits.")
	sess, sid := startSession(cwd)
	if sess != nil {
		defer sess.Close()
	}
	// Check whether this screen-reader session should drive agy (MODEL-9).
	useDrive := false
	if canDriveAgy(backend) {
		store, _ := account.Load(accountsPath())
		active, hasActive := account.Account{}, false
		if store != nil {
			active, hasActive = store.Active()
		}
		if choice := resolveBackend(active, hasActive, backend); choice.Blocked == "" && choice.Mode == account.Subscription {
			useDrive = true
		}
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	var history []model.Content
	for {
		fmt.Fprint(os.Stdout, "you: ")
		if !scanner.Scan() {
			break
		}
		p := strings.TrimSpace(scanner.Text())
		if p == "" || p == "/quit" || p == "/exit" {
			break
		}
		if useDrive {
			var out strings.Builder
			code := runDriveAgy(cwd, p, string(mode), runtime.FormatText, false, &out)
			if code != outcome.ExitDone {
				sr.Line("error", "agy drive failed")
				continue
			}
			sr.Line("gravity", strings.TrimSpace(out.String()))
			continue
		}
		l, env, code := prepareLoop(cwd, modelID, mode, backend)
		if code != 0 {
			return code
		}
		if len(history) > 0 {
			l.History = append([]model.Content{}, history...)
		}
		if sess != nil {
			l.Session, l.SessionID = sess, sid
		}
		l.OnTool = func(name string, ok bool) {
			mark := "ok"
			if !ok {
				mark = "failed"
			}
			sr.Line("tool", name+" ("+mark+")")
		}
		res, runErr := l.Run(context.Background(), p)
		history = append([]model.Content{}, l.History...)
		if sess != nil {
			if data, err := json.Marshal(history); err == nil {
				_ = sess.SaveHistory(data)
			}
		}
		env.Close()
		if runErr != nil {
			sr.Line("error", runErr.Error())
			continue
		}
		if res.Text != "" {
			sr.Line("gravity", res.Text)
		}
		sr.Line("", "["+string(res.Outcome)+"]")
	}
	return outcome.ExitDone
}
