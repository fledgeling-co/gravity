# Traceability (ENG-6)

Every PRD requirement id maps to its implementation evidence (file:symbol
and test). Generated from docs/goals/requirements.tsv by scripts/gen-traceability.sh.

| ID | Status | Evidence |
|---|---|---|
| AGENT-1 | done | internal/agents Runner.Spawn (goroutine subagents, no process) WIRED into the loop: cmd makeDelegate sets l.Delegate, the delegate tool runs a subagent loop over the same transport with a bounded budget; TestMakeDelegate, TestRunnerSpawn |
| AGENT-2 | done | internal/agents ToolSubset per kind enforced by the subagent Executor.AllowedTools (a read-only explore/review subagent is refused a write tool); TestExecutorAllowedTools, TestToolSubsets |
| AGENT-3 | done | internal/agents MaxDepth=1, MaxConcurrency=3, Limits token/wall; TestCaps |
| AGENT-4 | done | internal/agents Worktree WIRED: a worker subagent runs in a real git worktree (NewWorktree) and returns a <worker_diff> for the parent to review, never writing the parent tree; cmd makeDelegate, TestDelegateWorkerRequiresWritableParent |
| AGENT-5 | done | internal/prompt Delegation section: when to delegate (independent/sizeable/read-heavy) and not (few calls / self-check); TestDelegationGuidance |
| AUTH-1 | done | internal/model/backend.go: BackendSubscription → CloudCodeHost/daily-, StreamGenerateContentURL has ?alt=sse; TestEndpointURLs + TestEnvelope |
| AUTH-10 | done | internal/model NewEnvelope + transport UnwrapResponse; internal/runtime BuildSubscriptionTransport wraps the Cloud Code envelope + unwraps {"response":…}; TestBuildSubscriptionTransportEnvelope, TestDecodeSSEUnwrapResponse |
| AUTH-11 | done | internal/account/refusal.go DecideRefusal: every backend refusal is Terminal with a fix and SwapBackend=false; account failover stays explicit (AdvanceFailover); TestRefusalsAreTerminalNoSwap |
| AUTH-12 | done | internal/account persist (Save/Load JSON, no secrets) + cmd/gty auth list/switch/status; TestPersistRoundTrip; smoke: gty auth status/list recognise the keychain credential |
| AUTH-13 | done | WIRED: buildFailover advances store.AdvanceFailover on a rate-limit/unavailable refusal and retries on the next account's transport (transportForActive), ends on an exhausted chain, and latches+ends on TOS; the chain is set by gty auth failover or the failover config key (applyConfigFailover); wired on both the headless and TUI paths (TestFailoverChainAdvancesAndLatches, TestApplyConfigFailoverSeedsChain, armed) |
| AUTH-14 | done | WIRED: gty auth ceiling sets a per-account dollar cap or subscription stop-before-fraction; the dollar cap tightens the run budget on every run path so the run ends budget_exhausted rather than draining the account (applyAccountCeiling; TestApplyAccountCeilingTightensBudget, armed). The remaining-fraction floor is enforced where live quota is read (AUTH-15), which needs a funded account |
| AUTH-15 | done | cmd/gty usage reports backend + billing link; live quota read per model during a run; account.usage Report/Quota; TestLowestQuota |
| AUTH-16 | done | internal/usage Report honest: billing link + observable rate-limit state, never a fabricated dollar balance; TestReportHonest |
| AUTH-16a | done | internal/usage CanRunPaidTools: free-tier-no-billing cannot run Deep Research/media; TestReportHonest |
| AUTH-17 | done | cmd/gty usage --explain prints docs/credits.md setup guide (api key creation, billing, keychain storage); fallback URLs when run outside the repo |
| AUTH-2 | done | internal/agyauth Identity.UserAgent (built antigravity/cli UA, GOOS/GOARCH); TestUserAgent |
| AUTH-3 | done | internal/agyauth ScanChangelist + ReadVersion (devnull stdin/stderr, bounded) + ParseVersion; TestScanChangelist, TestParseVersion, TestReadVersionMissingBinary |
| AUTH-4 | done | internal/agyauth AuthMethod classification (business/paygo/standard-tier/free-tier) + default; TestAuthMethod |
| AUTH-5 | done | WIRED: gty auth login runs the installed-app flow — AuthorizeURL with S256 PKCE, a one-shot 127.0.0.1 loopback that completes only on a GET of /auth/callback with the matching state (constant-time), code exchange, email read — and stores the token under Gravity's own keychain item (agyauth BrowserLogin; TestBrowserLoginCompletesThroughLoopback drives the redirect against local endpoints, armed on the state check). A live Google sign-in is owner-gated |
| AUTH-6 | done | WIRED: the OAuth client pairs are scanned from the installed agy binary (agyCreds→ScanBinary) and every pairing is tried in order; a wrong one is one invalid_client and is skipped (exchange and refresh both; TestTokenSourceRefreshFailureIsAuthExpired, TestBrowserLoginCompletesThroughLoopback with a wrong+right pair) |
| AUTH-7 | done | internal/keyring: OAuth tokens in OS keychain under Gravity-owned service dev.gravity.cli via security/secret-tool, Memory fake for tests, bounded reads; TestMemoryKeyring/ServiceIsGravityOwned |
| AUTH-8 | done | internal/agyauth ImportAgyLogin wired into gty auth login --import-agy (reads ~/.gemini + keyring, re-stores under Gravity service); TestImportAgyLogin |
| AUTH-9 | done | WIRED: a TokenSource refreshes the access token before expiry and once on demand (AUTH-11) through oauth2.googleapis.com/token, re-stores it in Gravity's keychain item, reports each attempt; a failed refresh ends with SUBSCRIPTION_AUTH_EXPIRED and the re-login fix, never a fall-through. The subscription transport takes its bearer from ts.Token (TestTokenSourceRefreshesBeforeExpiry/FailureIsAuthExpired, armed) |
| CFG-1 | done | WIRED: config.Load reads flags, GRAVITY_* env, .gravity/settings.yaml and the active (or --config) configuration file in that order for every command; gty config set/unset persist to the user file, --repo to the repo file, through read-time validation; model.default, thinking.level, permission.mode, tui.splash and sandbox.mode now have readers (TestConfigSetPersistsAndLayers; real-binary walk 2026-11-24). Before this, config set wrote only an in-memory resolver and no settings file was read |
| CFG-2 | done | WIRED: gty config configurations create|activate|list and the global --config <name>; a missing --config stops the command (TestConfigSetPersistsAndLayers) |
| CFG-3 | done | internal/config/config.go repoStricter + Sensitive keys; policy.Merge repo-narrows-user; TestMergeRepoNarrows |
| CFG-4 | done | WIRED: refused values in either settings file are named with file, key and reason before the command runs; gty config list shows each value's layer (TestConfigSetPersistsAndLayers, TestUnknownKey) |
| CFG-5 | done | internal/config Set LooksLikeSecret rejection with SECRET_IN_CONFIG; TestSecretRejected |
| CFG-6 | done | WIRED: internal/config/migrate.go MigrateAgy + cmd/gty/more_cmds.go evalMigrateFrom reads real ~/.gemini (GEMINI.md, antigravity-cli/settings.json, config/mcp_config.json, skills, rules), dedups MCP against Gravity config, reports mapped vs unmapped without writing; TestEvalMigrateFromRealAgyLayout + live binary smoke on ~/.gemini |
| CLI-1 | done | internal/cli Parse: GROUP COMMAND positionals, --flag=value, --no-flag bools; TestParse, TestParseShortFlagRejected |
| CLI-2 | done | internal/cli GlobalFlags (format/quiet/verbosity/project/location/config) + IsGlobalFlag; TestGlobalFlags |
| CLI-3 | done | WIRED: internal/cli ParseFormat + cmd/gty/format.go formatSubcommand wired into dispatchSubcommand for --format=json|yaml|table|value|csv|none with (PROJECTION) support across read subcommands and plain fallback; TestParseFormat, TestCLI3GlobalFormatProjections |
| CLI-4 | done | WIRED: all 26 CLI-4 command groups in internal/cli/commands.go are wired to real implementations in cmd/gty/dispatch.go (deferredGroups empty, leaf positional forwarding tested); TestEveryCommandReachable, TestAllGemapiGroupsHandled, TestWiredGroupsRun |
| CLI-5 | done | internal/outcome ExitCode mapping surfaced by cmd/gty + internal/runtime RunHeadless (0 done, 1 error, 2 usage, 3 done_unverified, 6 budget, 7 stalled); TestHeadlessJSON exit codes |
| CLI-6 | done | WIRED: stream-json emits turn_start per model call (1-based), model_delta, tool_call for every call, tool_result with artifact, plan_update, topic_update, usage per call with dollars, and outcome with reason (TestCLI6_StreamJSONEmitsEveryEvent, armed); schema in docs/protocol.md |
| CLI-7 | done | WIRED: cmd/gty/help.go printHelp renders all 6 cli.HelpSections (NAME/SYNOPSIS/DESCRIPTION/FLAGS/GLOBAL FLAGS/EXAMPLES) and all 26 cli.Registry groups for gty help [group] and --help; TestHelpCoversAllCLISectionsAndGroups, TestBinary_Help + live smoke |
| CLI-8 | done | internal/config ConfigDir honours XDG_CONFIG_HOME → ~/.config/gravity, configurations/<name>.yaml + RepoOverrideDir .gravity; TestConfigDirXDG |
| COPY-1 | done | internal/tui/strings Lint: no trailing full stop + sentence-case (not Title Case) on heading/label/button/list; TestLintCatchesViolations COPY-1 |
| COPY-2 | done | internal/tui/strings Lint: no exclamation marks, no "please" in errors; TestLintCatchesViolations COPY-2 |
| COPY-3 | done | internal/tui/strings Lint: error must lead with what happened, not a code/"Error"/vague; TestLintCatchesViolations COPY-3 |
| COPY-4 | done | internal/tui/strings single Catalogue + Lint run in CI; TestCatalogueClean passes the shipped catalogue |
| CTX-1 | done | internal/ctx/instructions.go AssembleInstructions (global→extension→project in first user turn); internal/prompt Hash stable prefix; TestAssembleInstructions |
| CTX-2 | done | internal/session/session.go JSONL log (full events) + internal/ctx bounded working view via MaskBatch/CompactionSplit; TestMaskBatch |
| CTX-3 | done | internal/ctx MaskBatch now WIRED into the loop via runtime maskOldObservations: old tool-result parts beyond the recent window become one-line placeholders each turn; TestMaskOldObservations |
| CTX-4 | done | internal/ctx ShouldCompact + DefaultViewBudgetTokens wired into the loop via runtime compactIfNeeded (l.ViewBudget) each turn before the model call; TestCompactIfNeeded |
| CTX-5 | done | internal/ctx CompactionSplit + KeepRecentFraction wired via runtime snapshotContent: keeps the first turn and recent 30% verbatim, replaces the middle with a structured <compacted_context> snapshot (goal/files/actions); TestCompactIfNeeded |
| CTX-6 | done | internal/model/usage.go CachedFraction + EventUsage recorded each turn; prefix stability via prompt.Hash (CTX-1); TestModelSupport (CachedFraction) in modelsupport_test.go |
| CTX-7 | done | internal/ctx/discover.go reads GEMINI.md/AGENTS.md/CLAUDE.md at global (config/~/.gemini/home) + project (repo-root→cwd, deeper wins) scope; AssembleLoop feeds them into the first user turn (CTX-1); TestDiscoverProjectInstructions/GlobalInstructions, TestLoopInstructionsInFirstTurn |
| CTX-8 | done | WIRED: loop corrections and time signals are system notes appended after the turn's tool results; continuations are their own note turn; nothing is removed (TestE2E_IdenticalCallsStall, TestLOOP9_TimeSignalAfterToolResults) |
| CTX-9 | done | internal/ctx WrapPasted: pasted text in <pasted_content id> with random id; TestWrapPasted |
| EDIT-1 | done | internal/edit Engine.Apply refuses a file not read this session (EDIT_READ_BEFORE_WRITE); TestReadBeforeWrite |
| EDIT-10 | done | internal/edit History.Record/NoteWrite snapshots each applied edit for /rewind; TestRewindKeepsUntouched |
| EDIT-2 | done | internal/edit stale-read via content hash → EDIT_STALE_READ; TestStaleRead |
| EDIT-3 | done | internal/edit ApplyEdits exact unique match, AllowMultiple opt-in → EDIT_TARGET_NOT_UNIQUE with count; TestApplyEdits |
| EDIT-4 | done | internal/edit atomicWrite temp+fsync+rename, mode preserved; TestApplyAtomic |
| EDIT-5 | done | internal/edit/dialect.go ApplyLineEdits (replace_file_content: StartLine/EndLine/TargetContent); Dialect one-per-session; TestApplyLineEdits* |
| EDIT-6 | done | internal/edit/repair.go locate ladder exact→normalized→anchored, ApplyEditsRepair returns rung per edit; TestRepair* |
| EDIT-7 | done | internal/edit syntax gate parses after every edit and reports a newly-broken parse's location; in-process dep-free checkers for Go (go/parser), JSON and shell (mvdan.cc/sh, already a dep) — decision 2026-11-24 chose the dep-free expansion over a CGo Tree-sitter; the registry reserves a build-tag seam for Tree-sitter grammar packs for broader languages; TestCheckSyntaxShell, TestSyntaxGate* |
| EDIT-8 | done | internal/edit LSPServer.Diagnose WIRED: after a successful edit/write the executor runs the configured language server for the file's extension and appends capped diagnostics to the result (Executor.diagnose + Executor.LSP); cmd lspServers configures gopls for .go when present; TestDiagnoseRouting (no-op without a matching server) |
| EDIT-9 | done | internal/edit Engine.AutoRevertOnSyntaxError (off by default) reverts a syntax-breaking edit; TestAutoRevertOnSyntaxError |
| ENG-1 | done | Go gofmt+go vet clean (fmt gate + CI), errors map to internal/errs reasons at the boundary; CONTRIBUTING.md at repo root |
| ENG-2 | done | design docs in docs/design/ + ADR dir docs/design/decisions/; docs/design/tui design of record |
| ENG-3 | done | table-driven unit tests, go test -race clean, no live API (eval-only); CONTRIBUTING.md; the whole internal/* test suite |
| ENG-4 | done | Apache-2.0 LICENSE (c Luke Rhodes) + CONTRIBUTING.md + CODE_OF_CONDUCT.md + SECURITY.md + README non-affiliation notice |
| ENG-5 | done | .goreleaser.yaml (linux+universal macOS builds, Developer ID codesign hook, Homebrew tap, checksums, syft SBOM) + .github/workflows/release.yml; scripts/make-macos-dmg.sh builds the signed+notarized+stapled dmg — VERIFIED end-to-end 2026-11-23: gty signed with Developer ID Application (cert 9JP9YCCBRW), dmg notarized Accepted via asc luke-rhodes, stapled, stapler validate worked |
| ENG-6 | done | docs/traceability.md maps every requirement id to its evidence; scripts/gen-traceability.sh |
| ENG-7 | done | ship docs README/errors/credits/protocol/config/design + SECURITY/CONTRIBUTING + scripts/docs-check.sh gate; docs-check passes |
| ERR-1 | done | internal/errs/errs.go MarshalJSON (AIP-193 envelope); TestAIPEnvelope |
| ERR-2 | done | internal/errs ValidReason/ValidMetadataKey; TestReasonAndCodeShape, TestMetadataKeyValidation |
| ERR-3 | done | internal/errs/catalogue.go reason→code map; TestReasonCodeStable |
| ERR-4 | done | internal/errs Error.Render/RenderLine; TestRender |
| ERR-5 | done | docs/errors.md + TestErrorsDocMatchesCatalogue audit |
| EVAL-1 | done | WIRED: internal/eval Run + FileStore (JSONL under ~/.local/state/gravity/evals/runs.jsonl, 0600) + cmd/gty/eval_cmd.go gty eval run|report; TestFileStoreRoundTripAndSuiteFilter, TestEvalRunAndReportWithPairedComparisonAndLeakScan + live MODEL-9 eval run |
| EVAL-2 | done | WIRED: internal/eval Paired (mean + 95% CI) wired into gty eval report --compare=<cfgA>,<cfgB>; TestPaired, TestEvalRunAndReportWithPairedComparisonAndLeakScan |
| EVAL-3 | done | WIRED & LIVE-VERIFIED (2026-11-27): internal/eval/suites.go Suites1_0 + gravity provider adapter merged into /Volumes/LLMs/Dev/diolog-swe-bench (types.ts, adapters/index.ts, adapters/gravity.ts, adapters/gravity.test.ts, metrics/leaderboard.ts — tsgo clean, 6/6 tests pass, live gravityAdapter.run verified on MODEL-9) + eval/harbor/gravity-acp.json validated against installed harbor 0.27.0 AcpRegistryEntry schema; full paid M0/Harbor sweeps wait on owner confirmation; TestSuites1_0, gravity.test.ts |
| EVAL-4 | done | internal/eval/suites.go LongHorizonSession + Validate (planted requirements, forward/dangling-dep rejection) + PlanReplays over 3 context policies (64k/128k/half-window); TestLongHorizonValidate/PlanReplays |
| EVAL-5 | done | internal/eval/suites.go Infra + ValidateComparison refuses a comparison whose arms differ on machine class/CPU/mem/image; TestValidateComparison |
| EVAL-6 | done | internal/eval ScanForLeak flags a trace containing the answer (git-history lookup); TestScanForLeak |
| EVAL-7 | done | internal/eval ReportHeader.Complete requires suite/version/prompt-hash/model/thinking/backend/count/date; TestReportHeaderComplete |
| EVAL-8 | done | internal/eval Split: deterministic once dev/held-out, published numbers held-out only; TestSplit |
| EXT-1 | done | internal/mcp client.go JSON-RPC over stdio+HTTP (initialize/tools/list/tools/call); internal/runtime LoadMCP discovers tools→declarations+dispatch; executor routes <server>__<tool> to the client; TestStdioClient, TestLoopMCPToolCallable |
| EXT-2 | done | internal/mcp manifest cache (ManifestKey/Load/Save) + runtime lazyConn: stdio servers declare from the cache WITHOUT forking at launch, dial on first tool call, idle-stop after mcp.idle_timeout_minutes (Environment sweep) and re-dial; HTTP dialed at load, never swept; TestMCPLazyDialFromManifest, TestManifestKeyAndRoundTrip |
| EXT-3 | done | internal/mcp ShouldDefer(>20); runtime applyMCPDeferral wires it into the loop — above the threshold the model gets tool_search + mcp_invoke instead of the full MCP set, which move to a searchable index (Executor.MCPDeferred); TestApplyMCPDeferral, TestToolSearchAndInvoke |
| EXT-4 | done | The declared tool list is built once at loop assembly and resent every turn (TOOL-2), so it cannot change mid-session — EXT-4's invariant. Retrieval (tool_search/mcp_invoke, EXT-3) reaches the deferred set. Gravity does not re-list a server mid-session, so there is no mid-session add to route; MCP list-changed notifications are not handled (would be the only trigger). |
| EXT-5 | done | internal/ext Decide: exit 0 allows (stdout adds context), non-zero blocks with stdout as reason; TestDecide |
| EXT-6 | done | WIRED: internal/acp/server.go + cmd/gty/more_cmds.go cmdACP implements the real stdio ACP JSON-RPC 2.0 server (initialize, authenticate, session/new, session/load, session/prompt, session/cancel) backed by Gravity's runtime; TestServerInitializeNewPromptCancel + live binary stdio handshake |
| EXT-7 | done | internal/ext DiscoverSkills from .agents/skills + ~/.config/gravity/skills (SKILL.md), by name, no override; TestDiscoverSkills, TestSkillDirs |
| EXT-8 | done | WIRED: ext.DiscoverCommands reads *.md slash commands from ~/.config/gravity/commands, .gravity/commands and each plugin's command dirs (user wins), parsed by ParseCommand; AssembleEnvironment loads them, the TUI registers them (WithCommands), they filter into the palette with their description, and running /name sends the body (plus any argument) to the model (TestDiscoverCommands, TestTUI_MarkdownCommandSendsBody; armed) |
| EXT-9 | done | internal/ext RunHook + Hooks runner wired into internal/runtime loop dispatch: pre_tool can block a call, post_tool observes, bounded timeout non-blocking; TestLoopPreToolHookBlocks/Allows, TestRunHook |
| GAPI-1 | done | WIRED & LIVE-VERIFIED (2026-11-27): internal/gemapi/client.go native Gemini API client (Generate, Analyze, GenerateImage, ListFiles, DeleteFile, AgentCall, CancelInteraction, bounded 429/500/503/504 retry, gemini-4-hydrogen default) + media CLI subprocesses wired to CLI groups and opt-in agent tools; live-verified gty analyze, gty image (2 MiB PNG), gty files list; TestNativeClientMethods, TestClientRetriesTransient503, TestRegistered |
| GAPI-1a | done | internal/gemapi/subprocess.go SubprocessEnv injects active-account GEMINI_API_KEY and scrubs the CLI own auth vars; SpawnMedia fails fast (no install prompt) when CLI/key absent; TestSubprocessEnv/SpawnMediaFailsFast |
| GAPI-2 | done | WIRED: opt-in tools.gemini_api=true declares agent-callable gemini_* tools (internal/tools/gemapi_decls.go + internal/runtime/gemapi_tools.go), policy-gated as classCommand with WS-6 secret-file refusal in gemini_analyze; all CLI groups wired; TestGemAPIToolsRegisteredAndDispatched, TestGemapiGroupsDispatch |
| GAPI-3 | done | WIRED & LIVE-VERIFIED (2026-11-27): ResearchRunner creates the background interaction (standard/max), prints interaction id immediately via OnCreated before polling, defaults to 90m timeout (--timeout override), decodes both singular error and Interactions API 2026-05-20 plural errors array, supports --status=<id> and --resume=<id>, and prints resume/status commands on timeout; live-verified Interactions API creation + plural error decoding; TestResearchRunnerLongRunAndImmediateID, TestResearchRunnerDecodesPluralErrors, TestResearchCommandStatusFlag |
| GAPI-4 | done | WIRED: internal/gemapi/research.go AgentRequest + internal/gemapi/client.go AgentCall/CancelInteraction wired to gty agent run|status|cancel|list|get|delete; TestAgentResources, TestNativeClientMethods |
| GAPI-5 | done | WIRED & LIVE-VERIFIED (2026-11-27): media subcommands forward non-global flags (--input/--out/bools) through SpawnMedia with active-account credential injected and ambient auth scrubbed; live-verified gty tts (WAV) + gty transcribe (MD) round-trip; TestMediaArgsForwardsFlags, TestMediaCommandWithoutCLI |
| GIT-1 | done | internal/git Classify: commit/add only ClassCommit (when the task asks); never auto push/branch (§9.4); TestClassify |
| GIT-2 | done | internal/git IsReadOnly: status/diff/log/show always allowed; TestReadOnly |
| GIT-3 | done | internal/git IsDestructive: push/force-push/branch-delete/hard-reset/clean-f/rebase/amend need confirmation or a flag; TestDestructive |
| GIT-4 | done | internal/git ClassCommit is the one commit path (/commit stages+commits agent changes); TestClassify |
| LOG-1 | done | internal/diag Logger JSON-line diagnostics with verbosity levels; TestLevelFiltering, TestNoneDisables, TestParseLevel |
| LOG-2 | done | internal/diag redacts msg+fields via internal/redact; TestRedactionInLog |
| LOG-3 | done | internal/diag Doctor.Run + Summary + StandardChecks: pass/fail line + fix each, no model tokens; TestDoctor |
| LOG-4 | done | WIRED: cmd/gty/cliviews.go gty doctor --bundle[=<path>] writes a 0600 redacted tar.gz containing every item in diag.BundleContents (manifest, versions, doctor output, redacted config, redacted diagnostic log); TestDoctorBundleCreatesRedactedTarGzLOG4 + live smoke |
| LOOP-1 | done | internal/agents CanWrite (only worker, in its own worktree) + session single-writer lock (SESS-5) + edit engine own all workspace writes; TestCanWrite, TestSingleWriterLock |
| LOOP-10 | done | internal/verify Checklist (completion check behind a flag, off by default); TestChecklist |
| LOOP-2 | done | WIRED: consecutive read-only calls run concurrently, writes and commands alone in order, results return together in call order (TestLOOP2_ReadsRunTogetherWritesInOrder, armed by serialising the group); TestLoopEndToEnd |
| LOOP-3 | done | WIRED: a question yields to the user; open plan items with no blocker named earn a continuation listing them, an unverified edit a nudge; at most 2, then stalled when items stay open (TestLOOP3_OpenPlanItemsEarnAContinuation, TestLoopAutoContinuation). The fast-model stage stays off by default, as specified, until M0 measures early stops |
| LOOP-4 | done | WIRED: turns, tokens, dollars (registry price) and wall-clock (a deadline that cuts a streaming call) from budget.* config on headless, TUI and subagent runs; an unpriced model with a dollar budget refuses to run (TestLOOP4_DollarBudget, TestLOOP4_TokenAndWallBudgets, TestRunConfigFromSettings) |
| LOOP-5 | done | WIRED: five identical calls or a 50-char chunk x10 draw one correction after the tool results; a second detection ends stalled (TestE2E_IdenticalCallsStall, TestLoopDetectsStall) |
| LOOP-6 | done | internal/runtime/loop.go completion gate: an edit needs a later verification command or the run ends done_unverified; TestLoopUnverified vs TestLoopEndToEnd |
| LOOP-7 | done | internal/loop EnvSnapshotCommand WIRED: cmd envSnapshot runs it at turn 0 and the loop places the capped output in the first turn's <environment> block |
| LOOP-8 | done | WIRED: thinking.plan/act/verify pick the request level by phase (first call or plan mode, unverified edit, otherwise); empty uses the session level (TestLOOP8_ThinkingByPhase) |
| LOOP-9 | done | WIRED: loop.time_signals appends elapsed/total after tool results when a wall budget is set; off by default (TestLOOP9_TimeSignalAfterToolResults) |
| MODEL-1 | done | internal/model/transport.go HTTPTransport POSTs the envelope + DecodeSSE decodes the streamed Content/Parts; exercised end-to-end by internal/runtime loop against a fake SSE server + scripted model; TestHTTPTransportStream, TestLoopEndToEnd |
| MODEL-10 | done | internal/model GatewayTransport WIRED as a selectable backend: gty --backend=gateway builds it from AI_GATEWAY_URL + AI_GATEWAY_API_KEY, POSTs the chat-completions body and decodes the OpenAI SSE stream into StreamEvents; TestGatewayTransportStream, TestBuildGatewayBody |
| MODEL-11 | done | internal/model Registry: model ids as data (Gemini 4 family), Default + Register override; TestRegistry |
| MODEL-12 | done | deferred by design (not built for 1.0); content/part canonical history (MODEL-1) keeps a future stateless Interactions adapter single, not a rewrite |
| MODEL-13 | done | internal/model Limiter WIRED into the loop: callModel acquires a slot before each model call and releases after; one limiter (concurrency.max, default 4) is shared across the main loop and all subagents via makeDelegate, so a fan-out cannot burst past the cap; TestLoopHonoursLimiter, TestLimiter |
| MODEL-2 | done | internal/model Request.Contents is full history resent each turn; Envelope.Contents carries it byte-identical (ThoughtSignature preserved); TestEnvelope |
| MODEL-3 | done | internal/model ValidateSignatures (first call carries signature) + ValidateNoInterleave (all calls then all results); TestValidateSignatures, TestValidateNoInterleave |
| MODEL-4 | done | internal/model Request.Validate (no trailing model turn; GenerationConfig has no temperature/top_p/top_k fields); TestRequestValidate |
| MODEL-5 | done | internal/model ThinkingLevel low/medium/high + subscription-only xhigh→'100'; TestThinkingLevel |
| MODEL-6 | done | WIRED: a reply ending MAX_TOKENS is continued up to 3 hops and the pieces joined (TestMODEL6_ContinuesAReplyCutOffAtTheLimit); maxOutputTokens 32768 default; the default model HTTP client times out at HTTPTimeout (15 min). Background long decode is not used: generateContent offers no such mode, so continuation hops carry long output |
| MODEL-7 | done | internal/model Usage+Price+Cost+CachedFraction; models registry ships §8.2 prices as data, overridable; TestCost |
| MODEL-8 | done | WIRED: HTTPTransport and GatewayTransport retry 429/500/503/504 with full-jitter backoff, capped by model.retries (default 4), honouring Retry-After/RetryInfo under the cap; each retry is a model_retry session event, a diag-log line and a TUI note; no model failover (TestE2E_TransientOverloadIsRetried, TestE2E_BackendErrorEndsRun, TestRetryHonoursServerDelayAndCancellation; TUI scenario 33-retry) |
| MODEL-9 | done | WIRED & LIVE-VERIFIED (2026-11-27): internal/agydrive + cmd/gty/drive_run.go drives real agy (1.5.18) over ACP against ~/.gemini with default ask mode enforced fail-closed, string/int JSON-RPC IDs, AllowOnly + gty __acp-tools + Unix-socket ApprovalServer, clean exit teardown (zero orphans), wired and live-verified across text/json/stream-json/--review/--screen-reader/gty acp/gty eval/interactive PTY TUI; subscription.present_as_agy defaults false; TestTUIDriveRunnerStreamsApprovesAndResetsOnModeChange + live smoke runs |
| PERF-1 | done | internal/perf VersionMaxMedianMS=15/VersionMaxRSSMiB=15 + scripts/perf-check.sh MEASURED live gty --version 7.21ms median, 13.94 MiB peak RSS; TestBudgetsAndGates, perf-check.sh |
| PERF-2 | done | internal/perf LaunchToFrameMaxMS=100 + scripts/perf-check.sh MEASURED live PTY launch-to-first-frame 27.0ms; TestBudgetsAndGates, perf-check.sh |
| PERF-3 | done | internal/perf IdleMaxRSSMiB=40/IdleMaxProcesses=1 + scripts/perf-check.sh MEASURED live idle TUI 17.3 MiB RSS, 1 proc; TestBudgetsAndGates, perf-check.sh |
| PERF-4 | done | internal/perf ActiveMaxRSSMiB=150 + internal/runtime/perf_budget_test.go MEASURED 100-turn active session 11.53 MiB live heap; TestPERF4_Active100TurnSessionMemory |
| PERF-5 | done | internal/perf SubagentMaxRSSMiB=10 + internal/runtime/perf_budget_test.go MEASURED 3 concurrent subagents 0.00 MiB/subagent delta, 0 extra OS processes; TestPERF5_SubagentMemoryAndZeroProcesses |
| PERF-6 | done | internal/perf StreamKeystrokeMaxMS=50 + internal/tui/perf_stream_test.go MEASURED streaming keystroke-to-screen 0.67ms p95; TestPERF6_StreamingKeystrokeLatencyP95 |
| PERF-7 | done | internal/perf BinaryMaxMiB=60 + scripts/perf-check.sh MEASURED 10 MiB stripped macOS arm64 binary; perf-check.sh |
| PERF-8 | done | internal/perf ApplyMemLimit(256MiB GOMEMLIMIT) wired into cmd/gty/main at startup; TestApplyMemLimit |
| PERF-9 | done | internal/perf WithinBudget 10% tolerance + CIGates (PERF-1/3/7) + scripts/perf-check.sh; TestWithinBudget |
| PLAN-1 | done | internal/plan Plan: id/text/status(pending/in_progress/done/blocked), Add/SetStatus/Get/Count/OpenItems; TestPlanLifecycle, TestPlanCompletion |
| PLAN-2 | done | WIRED: plan.offer and plan.offer_models decide per model whether update_plan is declared (TestTOOL6AndPLAN2_ChoiceAndPlanOffering, TestRunConfigFromSettings) |
| PLAN-3 | done | internal/plan Artifacts task.md/implementation_plan.md/walkthrough.md on request; TestArtifactsAndStages |
| PLAN-4 | done | internal/plan PlanModeStages (explore→propose→approve→implement) + policy.ModePlan; TestArtifactsAndStages |
| POL-1 | done | internal/policy Evaluate (deny-wins) + Merge + the new JSON loader (LoadFile for .gravity/policy.json and ~/.config/gravity/policy.json) WIRED into the loop's gate via l.Policy/gateCall; JSON not YAML to keep zero extra deps; TestGatePolicyRules, TestPolicyDenyWins |
| POL-2 | done | internal/policy HeadlessDecide/SuggestRule WIRED: a no-approver run that hits NeedsApproval ends with outcome needs_approval, the exact action, and a suggested policy rule (Rule.Describe); TestNeedsApprovalSuggestsRule |
| POL-3 | done | WIRED: internal/runtime/reviewer.go ModelReviewer + Loop.Reviewer evaluates ModeAuto run_command calls crossing or outside the sandbox (PRD §12.2, policy.auto_reviewer=crossing|all|false), computing allow/ask/deny deterministically via policy.Review.Decide and failing closed via policy.FailClosed; TestLoopAutoModeReviewerPOL3, TestAutoReviewerSandboxBoundaryPRD12_2, TestParseReviewValidAndFailClosed |
| POL-4 | done | internal/policy IsDestructive WIRED into the loop gate (gateCall): a destructive run_command (rm -rf, force-push, DROP, dd, guardrail edit) needs approval in EVERY mode, even auto; gty policy check reports it; TestGateDestructiveNeedsApproval, TestIsDestructive |
| POL-5 | done | WIRED: internal/runtime/reviewer.go BuildReviewPrompt enforces ReviewerTruncateCap (4096 B) and reports exact hidden byte count to treat as unverified; TestBuildReviewPromptReportsTruncationPOL5, TestTruncationNotice |
| POL-6 | done | internal/policy Scope once/session/policy, DefaultScope=once (POL-6) |
| PROMPT-1 | done | internal/prompt Sections: 10 ordered sections per §6 table; TestSectionsOrder |
| PROMPT-2 | done | internal/prompt EstimateTokens(Assemble) under SystemBudgetTokens=3000; TestSizeBudget |
| PROMPT-3 | done | internal/prompt Assemble byte-identical across turns; per-session facts excluded; TestStableAndMode |
| PROMPT-4 | done | internal/prompt Lint forbids reasoning-in-reply ('think step by step'); TestLintCleanPrompt, TestLintCatches |
| PROMPT-5 | done | internal/prompt Lint forbids Google-authorship claims; TestLintCleanPrompt, TestLintCatches |
| PROMPT-6 | done | WIRED: prompt.Hash of the run's prompt variant is set on every run path and recorded on each run's user_turn event and the diag log (TestPROMPT6_HashRecordedPerRun); eval records it per run (EVAL-1) |
| PROMPT-7 | done | internal/tools update_topic registered (always-gated progress-update tool); §6 section 3 names its cadence |
| SBX-1 | done | internal/sandbox/exec.go WrapCommand: Seatbelt profile via sandbox-exec (macOS) / bwrap argv (Linux) by default, partial→in-process Landlock, none/host pass-through, network off = deny/unshare-net; TestWrapCommand/BwrapNetworkToggle/SeatbeltProfileNetwork |
| SBX-2 | done | internal/sandbox WriteDenied: .git/hooks, .git/config, .gravity/, policy.yaml always denied for write; TestWriteDenied |
| SBX-3 | done | internal/sandbox ReadDenied: ~/.ssh, ~/.aws, ~/.config/gcloud, keychains, shell history always denied for read; TestReadDenied |
| SBX-4 | done | internal/sandbox/network.go NetworkPolicy off by default, exact host/host:port allowlist (no suffix match); own API calls unaffected; TestNetworkPolicy |
| SBX-5 | done | WIRED: runtime.DecideSandbox applies sandbox.mode (auto|bwrap|partial|host|none; --no-sandbox/--host-is-sandboxed) on every run path; with no boundary and no override, run_command is refused with SANDBOX_UNAVAILABLE while reads continue; a failed sandbox wrap refuses the command (shell, jobs, LSP) instead of running it unwrapped; the boundary is recorded on each run (TestExecutorRefusesCommandsWithoutABoundary, TestWrapFailureRefusesTheCommand) |
| SBX-6 | done | internal/sandbox/network.go MCPScope + Outcome.MCPAllowed: stdio MCP runs under the run boundary with its own fs/network scope; TestMCPAllowedTracksCommands |
| SEC-1 | done | internal/config Configuration.Marshal refuses a secret-shaped value (redact.Matches) so no written config holds a credential; TestConfigurationRefusesSecret |
| SEC-2 | done | internal/redact Redactor (default secret patterns + policy literals); TestDefaultPatternsRedact, TestLiteralRedaction |
| SEC-3 | done | internal/untrusted/injection.go injection corpus (file/web/mcp planted instructions), framing neutralisation + HiddenByteCount provenance, EvaluateCorpus 100%; docs/security-injection.md published rate asserted in CI; TestInjectionCorpus/PublishedPassRateMatches |
| SEC-4 | done | internal/config telemetry key default false, Enum true/false; TestTelemetryDefaultOff |
| SEC-5 | done | scripts/release-check.sh runs spctl --assess + xcrun stapler validate on the stapleable dmg and codesign+hardened-runtime+Developer-ID on the binary; VERIFIED: dmg spctl=accepted "Notarized Developer ID", stapler validate worked; gate fails on no-container, ad-hoc signature, and missing checksums/SBOM |
| SESS-1 | done | internal/session Session: dir with events.jsonl + meta.json; TestCreateAppendAndRead, TestResumeContinuesSeq |
| SESS-2 | done | cmd/gty sessions resume|fork|search|describe wired to session.Fork/Open/Search; TestWiredGroupsRun + smoke (fork, search) |
| SESS-3 | done | internal/edit History.Rewind restores files to their pre-turn state, refuses when a file changed outside Gravity (FILE_CHANGED_OUTSIDE); TestRewindRestores, TestRewindRemovesNewFile, TestRewindRefusesExternalChange |
| SESS-4 | done | cmd sessions search over the JSONL log (the record); decision 2026-11-24 keeps the scan rather than a SQLite FTS dependency — a should whose value the scan delivers, and the PRD itself calls the index a rebuildable accelerator; TestSearch |
| SESS-5 | done | internal/session flock single-writer lock; read-only attach refuses Append; TestSingleWriterLock |
| SESS-6 | done | internal/session schema version + migrate-forward loop + SCHEMA_TOO_NEW refusal; TestSchemaTooNew, TestApplyMigrations |
| SHELL-1 | done | internal/shell Runner.Run: own process group, explicit Dir, env allowlist, timeout; TestRunBasic, TestRunExitCode, TestRunCwd, TestEnvAllowlist |
| SHELL-2 | done | WIRED: background run_command returns a job id and command_status reads it (JobManager.Start/Status); the TUI shares one JobManager across prompts so a job started on one turn is listed by /jobs on the next, and /jobs stop <id> ends one (JobManager.List/Stop); TestConvoSharesJobsAndPlanAcrossTurns (armed), TestJobBasicAndExit |
| SHELL-3 | done | internal/shell Status(waitSeconds) returns on exit or new output (sync.Cond + timer), not a full sleep; TestJobIncrementalAndList |
| SHELL-4 | done | internal/shell ReadySpec readiness by output regex or TCP port poll; TestJobReadyRegex |
| SHELL-5 | done | internal/shell output capture + ShapeOutput head/tail with omitted count; TestShapeOutput |
| SHELL-6 | done | internal/shell Cancel SIGTERM + WaitDelay force-kill within ~1s grace; TestRunTimeout |
| SHELL-7 | done | internal/shell Setpgid + process-group SIGTERM on cancel (no orphans); TestRunTimeout |
| TOOL-1 | done | internal/tools Core() the 14 core tools with §9.0 gating; TestCoreRegistry |
| TOOL-2 | done | internal/tools Registry.Declarations fixed registration order, sent every turn; TestFixedOrder, TestDeferredLoad |
| TOOL-3 | done | WIRED & LIVE-VERIFIED (2026-11-27): internal/tools WebSearchToolBlocks + runtime/transport_build.go sends google_search+url_context with includeServerSideToolInvocations in the api-key request tools array (gated by tools.web_search default-on AND permission mode, plan excluded); live-verified combined with function tools on direct api-key gemini-4-hydrogen; TestBuildAPIKeyTransport/NoWebSearch, TestAllowsExternalTools |
| TOOL-4 | done | internal/tools CapOutput 32KB cap → head+tail+size+artifact note; TestCapOutput |
| TOOL-5 | done | internal/errs actionable errors: what happened + Fix() (e.g. EDIT_TARGET_NOT_UNIQUE carries count + 'add surrounding lines or set AllowMultiple'); TestRender, TestAIPEnvelope |
| TOOL-6 | done | WIRED: tools.choice validated sends toolConfig.functionCallingConfig.mode VALIDATED on the api-key path; the subscription path sends none, as agy does (TestTOOL6AndPLAN2_ChoiceAndPlanOffering, TestSubscriptionEnvelopeCarriesTools) |
| TOOL-7 | done | WIRED: tools.surface bash-only declares only run_command and view_file and the executor refuses the rest, subagents included (TestTOOL7_BashOnlySurface, TestRunConfigFromSettings) |
| TUI-1 | done | internal/theme/material.go Material role model: baseline light/dark tones per role, exact CIELAB L*→sRGB tonal mapping for neutral roles, brand-seeded primary/error; TestBaselineTones/ToneMonotone/RoleContrastBothModes |
| TUI-10 | done | internal/tui RenderApproval: inline command + reviewer fields + rule + three yes scopes; TestRenderApproval |
| TUI-11 | done | internal/tui DefaultKeys (esc interrupt, esc-esc clear, ? help) + KeyFor + EscClearTimeout; keybindings.yaml overridable; TestKeys |
| TUI-12 | done | internal/tui Glyphs small fixed set (✓✗●○◐▸⋯) with ASCII fallbacks + labels; TestGlyphs |
| TUI-13 | done | cmd runScreenReader WIRED to the --screen-reader flag: a linear append-only stdin REPL rendering labelled plain-text lines via tui.ScreenReader (no cursor movement); smoke-verified, ScreenReader.Line unit-tested |
| TUI-14 | done | WIRED: internal/tui SlashCommands + cmd/gty/main.go commandInfo wire all 22 built-in slash commands (/plan, /mode, /model, /think, /jobs, /agents, /rewind, /fork, /compact, /cost, /usage, /account, /research, /image, /tts, /video, /analyze, /transcribe, /files, /mcp, /policy, /help) plus /resume and /plugins; TestSlashCommands, TestSlashCommandsAllTUI14Wired |
| TUI-15 | done | WIRED: the TUI saves the (already-redacted) conversation to the session dir at 0600 after each turn (SaveHistory); on launch it offers to resume the newest unlocked session for the cwd (FindResumeCandidate + HistoryBytes), and /resume restores that history so the next prompt continues it, thought signatures intact; durable across resize/crash (TestSaveAndLoadHistory, TestConvoResumeRoundTrip, TestTUI_ResumeOfferShown, all armed; screenshot scenario 34-resume-offer) |
| TUI-16 | done | docs/design/tui/README.md Fonts (TUI-16): Google Sans Code; terminal font user choice |
| TUI-17 | done | internal/theme ContrastRatio (WCAG) + palette meets AA (body≥4.5, glyphs≥3) in dark; TestPaletteContrast, TestContrastRatioKnown |
| TUI-18 | done | internal/tui Label word-forms + Status labelled fields → meaning never colour-alone; TestGlyphs, TestStatusRender |
| TUI-19 | done | internal/tui/splash cell-accurate launch sequence + docs/design/tui gravity-intro mocks (PRD TUI-19) |
| TUI-2 | done | internal/theme working Gemini palette (Surface #1A1D24, Accent #8AB4F8, Google status tokens) per §16.2; docs/design/tui mock |
| TUI-3 | done | internal/theme DetectDepth (none/16/256/truecolor via NO_COLOR/COLORTERM/TERM) + ResolveMode light/dark; TestDetectDepth, TestResolveMode |
| TUI-4 | done | internal/theme/theme.go DiffAdd/DiffAddBG/DiffRemove/DiffRemoveBG from palette; TestDiffColours contrast ≥ large |
| TUI-5 | done | internal/tui Bubble Tea + Lip Gloss with direct lazy goldmark+lipgloss markdown renderer (amended 2026-11-27 by panel decision docs/decisions/2026-11-27-perf1-rss-vs-glamour.html); cmd/gty entry; internal/tui/app.go, internal/tui/markdown.go, TestMarkdownRenderer_ConstructsAndSafety |
| TUI-6 | done | internal/tui/app.go live inline session: input, transcript, ⏺/⎿ receipts, status line, real header (model·mode·cwd); TestTUITypingAndSend, TestTUIHeaderIsReal |
| TUI-7 | done | internal/tui Status.Render: account/model/thinking/mode/sandbox/ctx%/quota%/cache%/tokens/dollars; TestStatusRender |
| TUI-8 | done | internal/tui RenderReceipt (⏺/⎿ one-line, expand hint) + ClassifyDiffLine + RenderTopicHeading; TestReceiptAndDiff |
| TUI-9 | done | internal/tui/app.go streams model text as it arrives via OnText→EvText into the transcript; internal/perf StreamKeystrokeMaxMS=50 (PERF-6); TestTUITypingAndSend |
| VER-1 | done | internal/loop Gate (LOOP-6 completion gate) + internal/verify Checklist (LOOP-10); TestCompletionGate, TestChecklist |
| VER-2 | done | cmd --review WIRED: after a passing headless run a read-only review subagent (agents.Review via makeDelegate) reads the working diff against the task and returns findings — same model, no out-of-family grader needed; TestRunReview, TestToolSubsets |
| VER-3 | done | WIRED: cmd/gty/attempts.go + main.go --attempts=1..5 and --attempts-models run independent attempts (isolated git worktrees), pick winner via verify.Select, report pass@1 separately via verify.Pass1, and apply only the selected patch; TestAttempts, TestSelect, TestPass1, TestExecuteAttemptsSelectsPassingAndReportsPass1SeparatelyVER3 |
| WS-1 | done | internal/workspace Ignorer parses .gitignore/.gravityignore (anchored, dir-only, negation, globs) + Match; TestIgnorer |
| WS-2 | done | internal/workspace IsBinary null-byte sniff; View returns type/size note for binaries; TestIsBinary, TestViewBinaryAndSize |
| WS-3 | done | internal/workspace View bounded head(16K)/tail(16K) reads, never whole for over-ceiling files; StatRegular refuses non-regular; TestViewBinaryAndSize |
| WS-4 | done | internal/workspace DetectEncoding (BOM/UTF-8/Latin-1) + DetectLineEnding (LF/CRLF) + HasTrailingNewline + ApplyLineEnding preserve on write; TestEncodingAndLineEndings |
| WS-5 | done | internal/workspace Resolve symlink-resolved containment → PATH_OUTSIDE_WORKSPACE on escape; TestResolveWithin, TestResolveSymlinkEscape, TestTempDirAllowed |
| WS-6 | done | internal/workspace IsSecretFile + RedactSecretFileContent: fail-closed value redaction keeping keys/structure, benign primitives kept; TestSecretFile |
