package main

import (
	"fmt"
	"io"
	"os"
	"strconv"

	"github.com/fledgeling-co/gravity/internal/account"
	"github.com/fledgeling-co/gravity/internal/config"
	"github.com/fledgeling-co/gravity/internal/model"
	"github.com/fledgeling-co/gravity/internal/outcome"
	"github.com/fledgeling-co/gravity/internal/policy"
	"github.com/fledgeling-co/gravity/internal/prompt"
	"github.com/fledgeling-co/gravity/internal/runtime"
	"path/filepath"
)

// prepareLoop builds a fully-wired loop for a non-TUI run (headless or
// screen-reader): it selects the backend by the active account's mode (decision
// 2026-11-24, honouring --backend and the ToS latch), builds the transport,
// assembles the loop, and wires the permission mode, the turn-0 environment
// snapshot, the MCP/skills/hooks environment, delegation, and the generation-time
// ToS latch. It returns the loop, the environment to Close, and an exit code; a
// non-zero code means an error was already reported and the caller should return
// it. The caller attaches the session (so a REPL can share one across turns).
type loopOverrides struct {
	fast         *bool
	zdr          *bool
	extraDirs    []string
	hasExtraDirs bool
}

func prepareLoop(cwd, modelID string, mode runtime.PermissionMode, backend string) (*runtime.Loop, *runtime.Environment, int) {
	return prepareLoopWithOverrides(cwd, modelID, mode, backend, loopOverrides{})
}

func prepareLoopWithOverrides(cwd, modelID string, mode runtime.PermissionMode, backend string, ov loopOverrides) (*runtime.Loop, *runtime.Environment, int) {
	store, _ := account.Load(accountsPath())
	active, hasActive := account.Account{}, false
	if store != nil {
		active, hasActive = store.Active()
	}
	choice := resolveBackend(active, hasActive, backend)
	if choice.Blocked != "" {
		fmt.Fprintln(os.Stderr, "gty:", choice.Blocked)
		return nil, nil, outcome.ExitError
	}
	// POL-1 fails closed: a policy file that exists but cannot be read or parsed
	// stops the run before any server, transport or tool is started, rather than
	// silently dropping every Deny/Ask rule.
	pol, perr := loadPolicy(cwd)
	if perr != nil {
		fmt.Fprintln(os.Stderr, "gty:", perr)
		return nil, nil, outcome.ExitError
	}

	modelID = resolveModelIDWithNotice(modelID, os.Stderr)
	think := sessionThinking()
	fastOn := fastRoutingEnabledIn(cwd)
	if ov.fast != nil {
		fastOn = *ov.fast
	}
	modelID, think = resolveFastRouting(modelID, think, fastOn)

	mcpEnv := buildEnvironment(cwd)
	webSearch := webSearchEnabled() && mode.AllowsExternalTools()
	surface := runSurface(mcpEnv, modelID) // TOOL-6/7, PLAN-2, EDIT-12, MEM-1, CLI-9

	zdrOn := zdrOnlyEnabledIn(cwd)
	if ov.zdr != nil {
		zdrOn = *ov.zdr
	}
	gwURL, gwKey, gwOpenAI := "", "", false
	if backend == "gateway" {
		gwURL, gwKey, gwOpenAI = resolveGatewayEndpoint()
	}
	if err := checkZDRForBackend(zdrOn, backend, choice.Mode, gwURL, gwOpenAI); err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		mcpEnv.Close()
		return nil, nil, outcome.ExitError
	}

	var transport model.Transport
	if backend == "gateway" {
		// Gateway backend (MODEL-10, MODEL-14): OpenAI-compatible / OpenRouter
		// endpoints use OpenAICompatTransport (supporting ZDR enforcement);
		// legacy bench gateways continue to use GatewayTransport.
		if gwURL == "" || gwKey == "" {
			fmt.Fprintln(os.Stderr, "gty: --backend gateway needs AI_GATEWAY_URL and AI_GATEWAY_API_KEY (or OPENROUTER_API_KEY)")
			mcpEnv.Close()
			return nil, nil, outcome.ExitError
		}
		if gwOpenAI {
			transport = &model.OpenAICompatTransport{
				BaseURL: gwURL,
				APIKey:  gwKey,
				Tools:   surface.Declarations(),
				ZDR:     zdrOn,
				Retry:   retryPolicy(),
			}
		} else {
			transport = &model.GatewayTransport{BaseURL: gwURL, APIKey: gwKey, Retry: retryPolicy()}
		}
	} else if choice.Mode == account.Subscription {
		if driveAgyEnabledIn(cwd) {
			fmt.Fprintln(os.Stderr, "gty: subscription.drive_agy is enabled (default), so Gravity will not silently fall back to the wire-reconstruction transport; set subscription.drive_agy=false to opt in explicitly, or use --backend=api-key")
			mcpEnv.Close()
			return nil, nil, outcome.ExitError
		}
		res := buildSubscriptionTransport(active.ID, modelID, surface)
		if res.TOSViolation && hasActive && store.MarkTOSDisabled(active.ID) {
			persistAccounts(store, os.Stderr)
		}
		if res.Blocked != "" {
			fmt.Fprintln(os.Stderr, "gty:", res.Blocked)
			mcpEnv.Close()
			return nil, nil, outcome.ExitError
		}
		transport = res.Transport
	} else {
		apiKey := resolveAPIKey()
		if apiKey == "" {
			fmt.Fprintln(os.Stderr, "gty: this run needs an api-key account; run gty auth login and select one, or set GEMINI_API_KEY")
			mcpEnv.Close()
			return nil, nil, outcome.ExitError
		}
		t, err := runtime.BuildAPIKeyTransport(nil, apiHost(), modelID, apiKey, webSearch, surface)
		if err != nil {
			fmt.Fprintln(os.Stderr, "gty:", err)
			mcpEnv.Close()
			return nil, nil, outcome.ExitError
		}
		t.Retry = retryPolicy() // MODEL-8
		transport = t
	}

	applyConfigFailover(store)                                                             // AUTH-13: seed the chain from config if unset
	budget := applyAccountCeiling(runBudgetIn(cwd), store)                                 // AUTH-14
	l, err := runtime.AssembleLoop(cwd, transport, prompt.Assemble(true), modelID, budget) // LOOP-4
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		mcpEnv.Close()
		return nil, nil, outcome.ExitError
	}
	l.Mode = mode
	l.Thinking = think          // thinking.level (MODEL-5) / /fast (MODEL-14)
	applySandboxIn(l.Exec, cwd) // sandbox.mode (SBX-5), from the target workspace (CFG-3)
	configureRun(l, surface, modelID, true)
	l.Logger = diagLog                 // diagnostic log (LOG-1)
	l.Exec.Redactor = redactorFor(cwd) // WS-6/SEC-2: one redaction path for every tool output
	l.Exec.Rescan = secretRescan(cwd)
	l.Exec.GemAPIKey = resolveAPIKey() // GAPI-2: agent-callable Gemini API tools
	l.Exec.GemAPIBin = os.Getenv("GEMINI_API_BIN")
	l.Policy = pol                        // POL-1
	l.Exec.Network = networkFor(l.Policy) // SBX-4: host allowlist via the loopback proxy
	if revMode := autoReviewerModeIn(cwd); revMode != "false" {
		l.Reviewer = runtime.ModelReviewer(transport, modelID) // POL-3
		l.ReviewAll = revMode == "all"
	}
	l.Limiter = concurrencyLimiterIn(cwd) // MODEL-13
	l.EnvSnapshot = envSnapshot(cwd)      // LOOP-7
	l.Exec.LSP = lspServers()             // EDIT-8/11
	extraDirs := runAddDirs
	if ov.hasExtraDirs {
		extraDirs = ov.extraDirs
	}
	wave2Close, werr := wireWave2Loop(l, cwd, extraDirs, nil)
	if werr != nil {
		fmt.Fprintln(os.Stderr, "gty:", werr)
		mcpEnv.Close()
		return nil, nil, outcome.ExitUsage
	}
	mcpEnv.AddCloser(wave2Close)
	mcpEnv.ApplyTo(l)
	if delegationEnabled() {
		l.Delegate = makeDelegate(transport, cwd, modelID, l.Mode, l.Hooks, l.Limiter) // AGENT-1/2/4
	}
	if hasActive && backend != "gateway" {
		// Failover chain + TOS latch (AUTH-11/13): a limit refusal advances the chain
		// and retries; a TOS refusal latches and ends.
		l.Failover = buildFailover(store, active.ID, transportForActive(mcpEnv, modelID, webSearch))
	}
	return l, mcpEnv, 0
}

// loadPolicy merges the user and repo policy files (POL-1), repo narrowing user.
// A missing file is an empty layer; a file that exists but cannot be read or
// parsed is an error every caller must treat as fatal (fail closed), because an
// empty policy would silently strip every Deny and Ask rule.
func loadPolicy(cwd string) (policy.Policy, error) {
	userPath := filepath.Join(config.ConfigDir(), "policy.json")
	user, err := policy.LoadFile(userPath)
	if err != nil {
		return policy.Policy{}, fmt.Errorf("policy %s could not be loaded (fix or remove it; refusing to run without its rules): %w", userPath, err)
	}
	repoPath := filepath.Join(config.RepoOverrideDir(cwd), "policy.json")
	repo, err := policy.LoadFile(repoPath)
	if err != nil {
		return policy.Policy{}, fmt.Errorf("policy %s could not be loaded (fix or remove it; refusing to run without its rules): %w", repoPath, err)
	}
	// A repo policy is untrusted (it ships with the code under work): it may only
	// add Deny/Ask restrictions, never an Allow that lifts an approval (POL-1).
	return policy.Merge(user, policy.OnlyRestrictions(repo)), nil
}

// persistAccounts saves store to accountsPath and reports a failure on w and
// the diagnostic log instead of discarding it: a lost save can drop the
// AUTH-13a ToS latch or a failover advance.
func persistAccounts(store *account.Store, w io.Writer) {
	if store == nil {
		return
	}
	if err := store.Save(accountsPath()); err != nil {
		if w != nil {
			fmt.Fprintln(w, "gty: could not save the account store:", err)
		}
		if diagLog != nil {
			diagLog.Warn("account store save failed", map[string]string{"error": err.Error()})
		}
	}
}

// concurrencyLimiterIn builds the shared in-flight model-call cap (MODEL-13)
// from concurrency.max (default 4) resolved against workspace dir. One limiter
// is shared across the loop and all its subagents so a fan-out cannot burst
// past the cap.
func concurrencyLimiterIn(dir string) *model.Limiter {
	n := 4
	if v, err := configResolverFor(dir).Get("concurrency.max"); err == nil {
		if k, e := strconv.Atoi(v); e == nil && k > 0 {
			n = k
		}
	}
	return model.NewLimiter(n)
}
