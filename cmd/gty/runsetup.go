package main

import (
	"fmt"
	"os"
	"strconv"

	"github.com/lprhodes/gravity/internal/account"
	"github.com/lprhodes/gravity/internal/config"
	"github.com/lprhodes/gravity/internal/model"
	"github.com/lprhodes/gravity/internal/outcome"
	"github.com/lprhodes/gravity/internal/policy"
	"github.com/lprhodes/gravity/internal/prompt"
	"github.com/lprhodes/gravity/internal/runtime"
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
func prepareLoop(cwd, modelID string, mode runtime.PermissionMode, backend string) (*runtime.Loop, *runtime.Environment, int) {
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

	mcpEnv := buildEnvironment(cwd)
	webSearch := webSearchEnabled() && mode.AllowsExternalTools()
	surface := runSurface(mcpEnv, modelID) // TOOL-6/7, PLAN-2

	var transport model.Transport
	if backend == "gateway" {
		// OpenAI-compatible gateway backend (MODEL-10): for running inside a bench
		// whose rows go through the gateway. Config from env: AI_GATEWAY_URL and
		// AI_GATEWAY_API_KEY.
		url, key := os.Getenv("AI_GATEWAY_URL"), os.Getenv("AI_GATEWAY_API_KEY")
		if url == "" || key == "" {
			fmt.Fprintln(os.Stderr, "gty: --backend gateway needs AI_GATEWAY_URL and AI_GATEWAY_API_KEY")
			mcpEnv.Close()
			return nil, nil, outcome.ExitError
		}
		transport = &model.GatewayTransport{BaseURL: url, APIKey: key, Retry: retryPolicy()}
	} else if choice.Mode == account.Subscription {
		if driveAgyEnabled() {
			fmt.Fprintln(os.Stderr, "gty: subscription.drive_agy is enabled (default), so Gravity will not silently fall back to the wire-reconstruction transport; set subscription.drive_agy=false to opt in explicitly, or use --backend=api-key")
			mcpEnv.Close()
			return nil, nil, outcome.ExitError
		}
		res := buildSubscriptionTransport(modelID, surface)
		if res.TOSViolation && hasActive && store.MarkTOSDisabled(active.ID) {
			_ = store.Save(accountsPath())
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
	budget := applyAccountCeiling(runBudget(), store)                                      // AUTH-14
	l, err := runtime.AssembleLoop(cwd, transport, prompt.Assemble(true), modelID, budget) // LOOP-4
	if err != nil {
		fmt.Fprintln(os.Stderr, "gty:", err)
		mcpEnv.Close()
		return nil, nil, outcome.ExitError
	}
	l.Mode = mode
	applyAgyIdentity(l)            // AUTH-2: present as agy on the subscription path
	l.Thinking = sessionThinking() // thinking.level (MODEL-5)
	applySandbox(l.Exec)           // sandbox.mode (SBX-5)
	configureRun(l, surface, modelID, true)
	l.Logger = diagLog                 // diagnostic log (LOG-1)
	l.Exec.Redactor = redactorFor(cwd) // WS-6/SEC-2: one redaction path for every tool output
	l.Exec.Rescan = secretRescan(cwd)
	l.Exec.GemAPIKey = resolveAPIKey() // GAPI-2: agent-callable Gemini API tools
	l.Exec.GemAPIBin = os.Getenv("GEMINI_API_BIN")
	l.Policy = loadPolicy(cwd)            // POL-1
	l.Exec.Network = networkFor(l.Policy) // SBX-4: host allowlist via the loopback proxy
	if revMode := autoReviewerMode(); revMode != "false" {
		l.Reviewer = runtime.ModelReviewer(transport, modelID) // POL-3
		l.ReviewAll = revMode == "all"
	}
	l.Limiter = concurrencyLimiter() // MODEL-13
	l.EnvSnapshot = envSnapshot(cwd) // LOOP-7
	l.Exec.LSP = lspServers()        // EDIT-8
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
func loadPolicy(cwd string) policy.Policy {
	user, _ := policy.LoadFile(filepath.Join(config.ConfigDir(), "policy.json"))
	repo, _ := policy.LoadFile(filepath.Join(config.RepoOverrideDir(cwd), "policy.json"))
	// A repo policy is untrusted (it ships with the code under work): it may only
	// add Deny/Ask restrictions, never an Allow that lifts an approval (POL-1).
	return policy.Merge(user, policy.OnlyRestrictions(repo))
}

// concurrencyLimiter builds the shared in-flight model-call cap (MODEL-13) from
// concurrency.max (default 4). One limiter is shared across the loop and all its
// subagents so a fan-out cannot burst past the cap.
func concurrencyLimiter() *model.Limiter {
	n := 4
	if v, err := configResolver().Get("concurrency.max"); err == nil {
		if k, e := strconv.Atoi(v); e == nil && k > 0 {
			n = k
		}
	}
	return model.NewLimiter(n)
}
