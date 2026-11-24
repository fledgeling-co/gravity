// Command gty is Gravity: a coding agent for Gemini models. It runs headless
// (`gty -p "<prompt>"`) or as the terminal UI; the agent loop is the same, only
// the rendering differs (PRD §5.3). Subcommands dispatch to their packages.
package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/lprhodes/gravity/internal/account"
	"github.com/lprhodes/gravity/internal/cli"
	"github.com/lprhodes/gravity/internal/edit"
	"github.com/lprhodes/gravity/internal/keyring"
	"github.com/lprhodes/gravity/internal/loop"
	"github.com/lprhodes/gravity/internal/model"
	"github.com/lprhodes/gravity/internal/outcome"
	"github.com/lprhodes/gravity/internal/perf"
	"github.com/lprhodes/gravity/internal/policy"
	"github.com/lprhodes/gravity/internal/prompt"
	"github.com/lprhodes/gravity/internal/runtime"
	"github.com/lprhodes/gravity/internal/theme"
	"github.com/lprhodes/gravity/internal/tui"
	"github.com/lprhodes/gravity/internal/tui/splash"
	"github.com/lprhodes/gravity/internal/workspace"
)

const version = "0.0.0-dev"

// defaultModel is the model id used when none is configured (MODEL-11). The
// backend's own default applies server-side; this names one for the api-key URL.
const defaultModel = "gemini-flash-latest"

func main() {
	// bound GC headroom, the one memory cost inherent to Go (PERF-8)
	perf.ApplyMemLimit(perf.DefaultGoMemLimitBytes)
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	promptText := ""
	format := "text"
	permission := "ask"   // the safe default (config permission.mode, §12.2)
	backend := ""         // --backend override: "", "subscription" or "api-key"
	screenReader := false // --screen-reader: linear accessible session (TUI-13)
	review := false       // --review: post-run diff review subagent (VER-2)
	verbosity := "info"   // --verbosity: diagnostic log level (CLI-2, LOG-1)
	logFile := ""         // --log-file: diagnostic log destination (LOG-1)
	noSplash := false     // --no-splash: skip the launch animation (TUI-19)
	var rest []string

	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--no-splash":
			noSplash = true
		case a == "--version" || a == "version":
			fmt.Println("gty", version)
			return 0
		case a == "-h" || a == "--help" || a == "help":
			usage()
			return 0
		case a == "-p" || a == "--prompt":
			if i+1 < len(args) {
				promptText = args[i+1]
				i++
			}
		case strings.HasPrefix(a, "-p="):
			promptText = a[len("-p="):]
		case strings.HasPrefix(a, "--prompt="):
			promptText = a[len("--prompt="):]
		case strings.HasPrefix(a, "--output-format="):
			format = a[len("--output-format="):]
		case strings.HasPrefix(a, "--permission="):
			permission = a[len("--permission="):]
		case strings.HasPrefix(a, "--backend="):
			backend = a[len("--backend="):]
		case strings.HasPrefix(a, "--verbosity="):
			verbosity = a[len("--verbosity="):]
		case strings.HasPrefix(a, "--log-file="):
			logFile = a[len("--log-file="):]
		case a == "--screen-reader":
			screenReader = true
		case a == "--review":
			review = true
		default:
			rest = append(rest, a)
		}
	}

	if len(rest) > 0 && rest[0] == "splash" {
		runSplashDemo(rest[1:])
		return 0
	}

	// Open the diagnostic log (LOG-1) before any run; a bad --verbosity is a usage
	// error, everything else degrades to a discarding logger.
	closeLog, logErr := initLogging(verbosity, logFile)
	if logErr != nil {
		fmt.Fprintln(os.Stderr, "gty:", logErr)
		return outcome.ExitUsage
	}
	defer closeLog()

	// Headless run (CLI-4): -p drives a task with no TUI.
	if promptText != "" {
		return runHeadless(promptText, format, permission, backend, review)
	}
	if screenReader {
		return runScreenReader(permission, backend)
	}

	// Subcommand dispatch (CLI-4): a known group routes to its package.
	if handled, code := dispatchSubcommand(rest, os.Stdout); handled {
		return code
	}

	// Inline renderer (no alt-screen) so the conversation stays in the normal
	// terminal buffer and can be selected and copied natively. The animated splash
	// is alt-screen-only, so the inline TUI starts on the first-run screen.
	p := tea.NewProgram(tui.New(noSplash, tuiOptions()...))
	if _, err := p.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return 1
	}
	return 0
}

// tuiOptions wires the interactive TUI to a live loop. With a credential it wires
// the runner directly; with none it wires first-run api-key capture, so the first
// prompt on the first-run screen stores a key and brings the runner to life
// without leaving the TUI. The /plugins panel works regardless.
func tuiOptions() []tui.Option {
	cwd, _ := os.Getwd()
	modelID := defaultModel
	if m := os.Getenv("GRAVITY_MODEL_DEFAULT"); m != "" {
		modelID = m
	}
	mcpEnv := buildEnvironment(cwd)
	// Session settings the user changes from the TUI; the runner reads each at the
	// start of a turn, so a change applies to the next prompt.
	var curMode, curModel, curThink atomic.Value
	curMode.Store("ask")    // /mode and shift+tab (TUI-11)
	curModel.Store(modelID) // /model
	curThink.Store("")      // /think; "" = the model's default (MODEL-5)
	modeOf := func() string { return curMode.Load().(string) }
	modelOf := func() string { return curModel.Load().(string) }
	thinkOf := func() string { return curThink.Load().(string) }
	settings := tuiSettings{mode: modeOf, model: modelOf, think: thinkOf}
	// The conversation and edit history threaded across prompts (memory + /rewind).
	convo := newTuiConvo(cwd)
	// The key sink stores a Gemini key in the keychain and returns a wired runner;
	// it backs both first-run capture and the /login command, so it is always wired.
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
		return tuiRunner(cwd, factory, mcpEnv, nil, settings, convo), nil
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
	opts := []tui.Option{
		tui.WithContext(modelID, "ask", cwd),
		tui.WithExtensions(newExtManager(cwd)),                                  // /plugins panel
		tui.WithKeyEntry(keySink),                                               // /login and first-run key capture
		tui.WithCommandInfo(commandInfo(cwd, modelOf)),                          // /usage, /account, /mcp, /policy
		tui.WithModeControl("ask", func(s string) { curMode.Store(s) }),         // /mode and shift+tab (TUI-11)
		tui.WithModelControl(choices, func(s string) { curModel.Store(s) }),     // /model picker
		tui.WithThinkControl(thinkLevels, func(s string) { curThink.Store(s) }), // /think picker (MODEL-5)
		tui.WithRewind(convo.rewind),                                            // /rewind (EDIT-10, SESS-3)
	}

	// Select the backend by the active account's mode (decision 2026-11-24). A
	// subscription account latched for a ToS violation is blocked; an account with
	// no credential falls through to the key capture wired above.
	store, _ := account.Load(accountsPath())
	active, hasActive := account.Account{}, false
	if store != nil {
		active, hasActive = store.Active()
	}
	choice := resolveBackend(active, hasActive, "")
	if choice.Blocked != "" {
		return opts
	}

	var newTransport func(id string, allowExternal bool) (model.Transport, error)
	var failover func(error) (model.Transport, string)
	if choice.Mode == account.Subscription {
		res := buildSubscriptionTransport(modelID)
		if res.TOSViolation && hasActive && store.MarkTOSDisabled(active.ID) {
			_ = store.Save(accountsPath())
		}
		if res.Blocked != "" {
			return opts
		}
		// Building a subscription transport runs the bootstrap call, so one is kept
		// per model and reused across turns.
		var subMu sync.Mutex
		subs := map[string]model.Transport{modelID: res.Transport}
		newTransport = func(id string, _ bool) (model.Transport, error) {
			subMu.Lock()
			defer subMu.Unlock()
			if t, ok := subs[id]; ok {
				return t, nil
			}
			r := buildSubscriptionTransport(id)
			if r.Blocked != "" {
				return nil, fmt.Errorf("%s", r.Blocked)
			}
			subs[id] = r.Transport
			return r.Transport, nil
		}
		if hasActive {
			failover = func(err error) (model.Transport, string) {
				fix, latched := latchTOSViolation(store, active.ID, err)
				if latched {
					_ = store.Save(accountsPath())
				}
				return nil, fix
			}
		}
	} else {
		apiKey := resolveAPIKey()
		if apiKey == "" {
			return opts // no credential yet; first-run key capture (keySink) is wired
		}
		newTransport = func(id string, allowExternal bool) (model.Transport, error) {
			return apiKeyTransport(mcpEnv, id, apiKey, allowExternal && webSearchEnabled())
		}
	}
	return append(opts, tui.WithRunner(tuiRunner(cwd, newTransport, mcpEnv, failover, settings, convo)))
}

// apiKeyTransport builds the api-key transport for the TUI, with the MCP tool
// declarations and (when enabled) the delegate tool, pointed at apiHost().
func apiKeyTransport(mcpEnv *runtime.Environment, modelID, apiKey string, webSearch bool) (model.Transport, error) {
	extra := allModelDecls(mcpEnv)
	if delegationEnabled() {
		extra = append(extra, delegateDeclaration())
	}
	return runtime.BuildAPIKeyTransport(nil, apiHost(), modelID, apiKey, webSearch, extra...)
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
func commandInfo(cwd string, modelOf func() string) func(name, arg string) (string, bool) {
	return func(name, arg string) (string, bool) {
		var b strings.Builder
		switch name {
		case "/usage", "/cost":
			cmdUsage(cli.Invocation{}, &b)
		case "/account":
			cmdAuth(cli.Invocation{Command: "status"}, &b)
		case "/mcp":
			cmdMCPManage(cli.Invocation{Command: "list"}, &b)
		case "/model":
			fmt.Fprintf(&b, "model: %s", modelOf())
		case "/policy":
			if arg == "" {
				fmt.Fprint(&b, "check an action with /policy <command> — e.g. /policy rm -rf /")
			} else {
				cmdPolicyCheck(cli.Invocation{Command: "check", Positionals: []string{arg}}, &b)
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
	ws       *workspace.Workspace
	history  []model.Content
	editHist *edit.History
	turn     int
	marks    []int // len(history) at the start of each prompt
}

func newTuiConvo(cwd string) *tuiConvo {
	ws, _ := workspace.New(cwd)
	return &tuiConvo{ws: ws, editHist: edit.NewHistory()}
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
	c.mu.Unlock()
}

// rewind undoes the last prompt: it restores every file that prompt changed and
// truncates the conversation back to before it (EDIT-10, SESS-3).
func (c *tuiConvo) rewind() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.turn == 0 || len(c.marks) == 0 {
		return "nothing to rewind", nil
	}
	resolve := func(p string) (string, error) { return c.ws.Resolve(p) }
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
		return os.WriteFile(abs, b, 0o644)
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
	return "rewound the last turn — files and conversation restored", nil
}

// tuiSettings are the per-turn session settings the TUI controls.
type tuiSettings struct {
	mode, model, think func() string
}

func tuiRunner(cwd string, newTransport func(id string, allowExternal bool) (model.Transport, error), mcpEnv *runtime.Environment, failover func(error) (model.Transport, string), set tuiSettings, convo *tuiConvo) tui.Runner {
	tuiSession, tuiSessionID := startSession(cwd)
	tuiEnv := envSnapshot(cwd)
	return func(ctx context.Context, promptText string) <-chan tui.SessionEvent {
		ch := make(chan tui.SessionEvent, 16)
		mode := runtime.PermissionMode(set.mode())
		modelID := set.model()
		// Rebuild the transport for the current model and mode, so /model applies and
		// a switch to plan drops the server-side web tools (TOOL-3, §12.2): they run
		// outside the sandbox and the permission gate, and plan mode makes no such call.
		transport, terr := newTransport(modelID, mode.AllowsExternalTools())
		if terr != nil {
			go func() { ch <- tui.EvErr{Err: terr}; close(ch) }()
			return ch
		}
		l, err := runtime.AssembleLoop(cwd, transport, prompt.Assemble(false), modelID, loop.Budget{MaxTurns: 50})
		if err != nil {
			go func() { ch <- tui.EvErr{Err: err}; close(ch) }()
			return ch
		}
		l.Mode = mode                                 // the mode the user chose (TUI-11)
		l.Thinking = model.ThinkingLevel(set.think()) // the thinking level the user chose (MODEL-5)
		l.Logger = diagLog                            // diagnostic log (LOG-1)
		hist, editHist, turn := convo.begin()
		l.History = hist            // continue the conversation (SESS-1)
		l.Exec.Edit.Hist = editHist // record edits so /rewind can undo them (EDIT-10)
		l.Exec.Edit.Turn = turn     // tag this turn's edits
		// Approval bridges to the UI: the loop blocks on Reply until the user decides,
		// so an edit or command is actually asked, not silently refused (TUI-10). A
		// destructive command is flagged so the UI never auto-approves it (POL-4).
		l.Approve = func(call model.FunctionCall) bool {
			reply := make(chan bool, 1)
			ch <- tui.EvApproval{Prompt: approvalPrompt(call), Destructive: destructiveCall(call), Reply: reply}
			return <-reply
		}
		l.Session, l.SessionID = tuiSession, tuiSessionID
		l.EnvSnapshot = tuiEnv    // turn-0 environment context (LOOP-7)
		l.Exec.LSP = lspServers() // EDIT-8
		mcpEnv.ApplyTo(l)
		if delegationEnabled() {
			l.Delegate = makeDelegate(transport, cwd, modelID, l.Mode, l.Hooks, l.Limiter) // AGENT-1/2/4
		}
		if failover != nil {
			l.Failover = failover
		}
		l.OnText = func(s string) { ch <- tui.EvText{Text: s} }
		l.OnTool = func(name string, ok bool) { ch <- tui.EvTool{Name: name, OK: ok} }
		go func() {
			defer close(ch)
			res, runErr := l.Run(ctx, promptText)
			convo.commit(l.History) // retain the exchange for the next prompt and /rewind
			if runErr != nil {
				ch <- tui.EvErr{Err: runErr}
				return
			}
			ch <- tui.EvDone{Outcome: string(res.Outcome), Text: res.Text, Tokens: res.Usage.Total()}
		}()
		return ch
	}
}

// destructiveCall reports whether a tool call is a POL-4 destructive command, so
// the TUI always asks for it and never auto-approves it (TUI-10).
func destructiveCall(c model.FunctionCall) bool {
	if c.Name == "run_command" {
		if cmd, _ := c.Args["command"].(string); cmd != "" {
			d, _ := policy.IsDestructive(cmd)
			return d
		}
	}
	return false
}

// approvalPrompt renders a tool call for the approval dialog (TUI-10), sanitised:
// control characters and ANSI escapes are stripped so a crafted command or path
// cannot spoof the dialog, newlines are shown visibly, and the text is truncated.
func approvalPrompt(c model.FunctionCall) string {
	detail := ""
	if c.Name == "run_command" {
		detail, _ = c.Args["command"].(string)
	} else {
		detail, _ = c.Args["path"].(string)
	}
	detail = sanitizeApproval(detail)
	if detail == "" {
		return c.Name
	}
	return c.Name + ": " + detail
}

// sanitizeApproval strips control and ANSI characters from text shown in the
// approval dialog, makes newlines visible, and caps the length.
func sanitizeApproval(s string) string {
	const cap = 200
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '\n' || r == '\r':
			b.WriteString("⏎ ")
		case r == '\t':
			b.WriteByte(' ')
		case r < 0x20 || (r >= 0x7f && r <= 0x9f):
			// drop C0/C1 control characters, including ESC
		default:
			b.WriteRune(r)
		}
		if b.Len() >= cap {
			b.WriteString("…")
			break
		}
	}
	return strings.TrimSpace(b.String())
}

// runHeadless assembles the loop and runs one prompt, returning the CLI-5 exit
// code. It uses the api-key backend from GEMINI_API_KEY (the simplest real path);
// without a key it reports that auth is needed rather than failing opaquely.
func runHeadless(promptText, format, permission, backend string, review bool) int {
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
	modelID := defaultModel
	if m := os.Getenv("GRAVITY_MODEL_DEFAULT"); m != "" {
		modelID = m
	}
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return outcome.ExitError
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
	code = runtime.RunHeadless(context.Background(), l, promptText, f, os.Stdout)
	if review && code == outcome.ExitDone {
		fmt.Fprintln(os.Stdout, runReview(l.Transport, cwd, modelID, promptText))
	}
	return code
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

func usage() {
	fmt.Print(`gty — a coding agent for Gemini models

usage:
  gty                         start the terminal UI
  gty -p "<prompt>"           run one task headless
      --output-format=text|json|stream-json
      --permission=ask|accept-edits|auto|plan   (default ask: edits and
                                  commands stop the run for approval)
  gty --no-splash             start without the launch animation
  gty splash [--frame N]      play or print the launch animation (demo)
  gty version                 print the version
`)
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
	modelID := defaultModel
	if m := os.Getenv("GRAVITY_MODEL_DEFAULT"); m != "" {
		modelID = m
	}
	sr := tui.NewScreenReader(os.Stdout)
	sr.Line("gravity", "screen-reader mode. Type a request; an empty line quits.")
	sess, sid := startSession(cwd)
	if sess != nil {
		defer sess.Close()
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for {
		fmt.Fprint(os.Stdout, "you: ")
		if !scanner.Scan() {
			break
		}
		p := strings.TrimSpace(scanner.Text())
		if p == "" {
			break
		}
		l, env, code := prepareLoop(cwd, modelID, mode, backend)
		if code != 0 {
			return code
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
