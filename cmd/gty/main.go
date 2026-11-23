// Command gty is Gravity: a coding agent for Gemini models. It runs headless
// (`gty -p "<prompt>"`) or as the terminal UI; the agent loop is the same, only
// the rendering differs (PRD §5.3). Subcommands dispatch to their packages.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/lprhodes/gravity/internal/account"
	"github.com/lprhodes/gravity/internal/errs"
	"github.com/lprhodes/gravity/internal/loop"
	"github.com/lprhodes/gravity/internal/model"
	"github.com/lprhodes/gravity/internal/outcome"
	"github.com/lprhodes/gravity/internal/perf"
	"github.com/lprhodes/gravity/internal/prompt"
	"github.com/lprhodes/gravity/internal/runtime"
	"github.com/lprhodes/gravity/internal/theme"
	"github.com/lprhodes/gravity/internal/tui"
	"github.com/lprhodes/gravity/internal/tui/splash"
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
	noSplash := false
	promptText := ""
	format := "text"
	permission := "ask" // the safe default (config permission.mode, §12.2)
	backend := ""       // --backend override: "", "subscription" or "api-key"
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
		default:
			rest = append(rest, a)
		}
	}

	if len(rest) > 0 && rest[0] == "splash" {
		runSplashDemo(rest[1:])
		return 0
	}

	// Headless run (CLI-4): -p drives a task with no TUI.
	if promptText != "" {
		return runHeadless(promptText, format, permission, backend)
	}

	// Subcommand dispatch (CLI-4): a known group routes to its package.
	if handled, code := dispatchSubcommand(rest, os.Stdout); handled {
		return code
	}

	p := tea.NewProgram(tui.New(noSplash, tuiOptions()...), tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return 1
	}
	return 0
}

// tuiOptions wires the interactive TUI to a live loop when an api-key account is
// available. Without a key the TUI still runs (first-run screen); a send then
// reports that auth is needed, rather than failing opaquely.
func tuiOptions() []tui.Option {
	cwd, _ := os.Getwd()
	modelID := defaultModel
	if m := os.Getenv("GRAVITY_MODEL_DEFAULT"); m != "" {
		modelID = m
	}
	opts := []tui.Option{
		tui.WithContext(modelID, "ask", cwd),
		tui.WithExtensions(newExtManager(cwd)), // /plugins panel, independent of the loop
	}

	// Select the backend by the active account's mode, as headless does (decision
	// 2026-11-24, option N). A subscription account latched for a ToS violation, or
	// a missing credential, leaves the TUI on its first-run screen rather than
	// failing opaquely; a send then reports what auth is needed.
	store, _ := account.Load(accountsPath())
	active, hasActive := account.Account{}, false
	if store != nil {
		active, hasActive = store.Active()
	}
	choice := resolveBackend(active, hasActive, "")
	if choice.Blocked != "" {
		return opts
	}
	mcpEnv := buildEnvironment(cwd)
	webSearch := webSearchEnabled() && runtime.ModeAsk.AllowsExternalTools()

	var transport model.Transport
	if choice.Mode == account.Subscription {
		res := buildSubscriptionTransport(modelID)
		if res.TOSViolation && hasActive && store.MarkTOSDisabled(active.ID) {
			_ = store.Save(accountsPath())
		}
		if res.Blocked != "" {
			return opts
		}
		transport = res.Transport
	} else {
		apiKey := resolveAPIKey()
		if apiKey == "" {
			return opts // no runner; the TUI shows the first-run screen (and /plugins still works)
		}
		extra := allModelDecls(mcpEnv)
		if delegationEnabled() {
			extra = append(extra, delegateDeclaration())
		}
		apiTransport, err := runtime.BuildAPIKeyTransport(nil, model.GeminiAPIHost, modelID, apiKey, webSearch, extra...)
		if err != nil {
			return opts
		}
		transport = apiTransport
	}
	// One session for the whole interactive conversation (SESS-1); each turn's loop
	// appends to it, so gty sessions list|search read it. Released on process exit.
	tuiSession, tuiSessionID := startSession(cwd)
	tuiEnv := envSnapshot(cwd)
	runner := func(ctx context.Context, promptText string) <-chan tui.SessionEvent {
		ch := make(chan tui.SessionEvent, 16)
		l, err := runtime.AssembleLoop(cwd, transport, prompt.Assemble(false), modelID, loop.Budget{MaxTurns: 50})
		if err != nil {
			go func() { ch <- tui.EvErr{Err: err}; close(ch) }()
			return ch
		}
		l.Session, l.SessionID = tuiSession, tuiSessionID
		l.EnvSnapshot = tuiEnv // turn-0 environment context (LOOP-7)
		mcpEnv.ApplyTo(l)
		if delegationEnabled() {
			l.Delegate = makeDelegate(transport, cwd, modelID, l.Mode, l.Hooks) // AGENT-1/2/4
		}
		if choice.Mode == account.Subscription && hasActive {
			l.Failover = func(err error) (model.Transport, string) {
				fix, latched := latchTOSViolation(store, active.ID, err)
				if latched {
					_ = store.Save(accountsPath())
				}
				return nil, fix
			}
		}
		l.OnText = func(s string) { ch <- tui.EvText{Text: s} }
		l.OnTool = func(name string, ok bool) { ch <- tui.EvTool{Name: name, OK: ok} }
		go func() {
			defer close(ch)
			res, runErr := l.Run(ctx, promptText)
			if runErr != nil {
				ch <- tui.EvErr{Err: runErr}
				return
			}
			ch <- tui.EvDone{Outcome: string(res.Outcome), Text: res.Text}
		}()
		return ch
	}
	return append(opts, tui.WithRunner(runner))
}

// runHeadless assembles the loop and runs one prompt, returning the CLI-5 exit
// code. It uses the api-key backend from GEMINI_API_KEY (the simplest real path);
// without a key it reports that auth is needed rather than failing opaquely.
func runHeadless(promptText, format, permission, backend string) int {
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
	if backend != "" && backend != "subscription" && backend != "api-key" {
		fmt.Fprintf(os.Stderr, "gty: unknown --backend %q (use subscription or api-key)\n", backend)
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

	// Select the backend by the active account's mode (decision 2026-11-24,
	// option N); --backend overrides. A subscription account disabled for a ToS
	// violation is blocked here, before any network call (AUTH-13a).
	store, _ := account.Load(accountsPath())
	active, hasActive := account.Account{}, false
	if store != nil {
		active, hasActive = store.Active()
	}
	choice := resolveBackend(active, hasActive, backend)
	if choice.Blocked != "" {
		fmt.Fprintln(os.Stderr, "gty:", choice.Blocked)
		return outcome.ExitError
	}

	mcpEnv := buildEnvironment(cwd)
	defer mcpEnv.Close()
	webSearch := webSearchEnabled() && mode.AllowsExternalTools()

	var transport model.Transport
	if choice.Mode == account.Subscription {
		res := buildSubscriptionTransport(modelID)
		if res.TOSViolation && hasActive {
			if store.MarkTOSDisabled(active.ID) {
				_ = store.Save(accountsPath()) // latch so later runs stop before any network call
			}
		}
		if res.Blocked != "" {
			fmt.Fprintln(os.Stderr, "gty:", res.Blocked)
			return outcome.ExitError
		}
		transport = res.Transport
	} else {
		apiKey := resolveAPIKey()
		if apiKey == "" {
			fmt.Fprintln(os.Stderr, "gty: headless runs need an api-key account; run gty auth login and select one, or set GEMINI_API_KEY")
			return outcome.ExitError
		}
		extra := allModelDecls(mcpEnv)
		if delegationEnabled() {
			extra = append(extra, delegateDeclaration())
		}
		apiTransport, err := runtime.BuildAPIKeyTransport(nil, model.GeminiAPIHost, modelID, apiKey, webSearch, extra...)
		if err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			return outcome.ExitError
		}
		transport = apiTransport
	}

	l, err := runtime.AssembleLoop(cwd, transport, prompt.Assemble(true), modelID, loop.Budget{MaxTurns: 50})
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		return outcome.ExitError
	}
	l.Mode = mode                    // gate every tool call (§12.2); headless has no approver
	l.EnvSnapshot = envSnapshot(cwd) // turn-0 environment context (LOOP-7)
	mcpEnv.ApplyTo(l)
	if delegationEnabled() {
		l.Delegate = makeDelegate(transport, cwd, modelID, l.Mode, l.Hooks) // AGENT-1/2/4
	}
	if sess, sid := startSession(cwd); sess != nil {
		l.Session = sess // persist the run (SESS-1), so gty sessions list|search read it
		l.SessionID = sid
		defer sess.Close()
	}
	// A generation-time TOS_VIOLATION (the banned account's bootstrap passes; only
	// generation 403s) latches the account so later runs stop before any network
	// call (AUTH-13a). It is terminal and never swaps backend.
	if choice.Mode == account.Subscription && hasActive {
		l.Failover = func(err error) (model.Transport, string) {
			var ae *errs.Error
			if errors.As(err, &ae) && ae.Reason == errs.ReasonTOSViolation {
				if store.MarkTOSDisabled(active.ID) {
					_ = store.Save(accountsPath())
				}
				return nil, account.DecideRefusal(account.RefusalTOSViolation).Fix
			}
			return nil, ""
		}
	}
	return runtime.RunHeadless(context.Background(), l, promptText, f, os.Stdout)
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
