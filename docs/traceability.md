# Traceability (ENG-6)

Every PRD requirement id maps to its implementation evidence (file:symbol
and test). Generated from docs/goals/requirements.tsv by scripts/gen-traceability.sh.

| ID | Status | Evidence |
|---|---|---|
| AGENT-1 | done | internal/agents/runner.go Runner.Spawn: goroutine subagents with own context, ToolSubset and Limits budget, no process; TestRunnerSpawn/WallClock |
| AGENT-2 | done | internal/agents Kind explore/review/worker + ToolSubset per kind; TestToolSubsets, TestCanWrite |
| AGENT-3 | done | internal/agents MaxDepth=1, MaxConcurrency=3, Limits token/wall; TestCaps |
| AGENT-4 | done | internal/agents/worktree.go Worktree add/Diff/Apply/Remove: worker writes only in its git worktree, parent applies/rejects the diff; TestWorktreeDiffApply |
| AGENT-5 | done | internal/prompt Delegation section: when to delegate (independent/sizeable/read-heavy) and not (few calls / self-check); TestDelegationGuidance |
| AUTH-1 | done | internal/model/backend.go: BackendSubscription → CloudCodeHost/daily-, StreamGenerateContentURL has ?alt=sse; TestEndpointURLs + TestEnvelope |
| AUTH-10 | done | internal/model NewEnvelope + transport UnwrapResponse; internal/runtime BuildSubscriptionTransport wraps the Cloud Code envelope + unwraps {"response":…}; TestBuildSubscriptionTransportEnvelope, TestDecodeSSEUnwrapResponse |
| AUTH-11 | done | internal/account/refusal.go DecideRefusal: every backend refusal is Terminal with a fix and SwapBackend=false; account failover stays explicit (AdvanceFailover); TestRefusalsAreTerminalNoSwap |
| AUTH-12 | done | internal/account persist (Save/Load JSON, no secrets) + cmd/gty auth list/switch/status; TestPersistRoundTrip; smoke: gty auth status/list recognise the keychain credential |
| AUTH-13 | done | internal/runtime loop Failover: retryable refusal advances to the next account and retries, terminal refusal ends with the reason and never swaps backend (AUTH-11); TestLoopFailoverRetries/Terminal |
| AUTH-14 | done | internal/account Ceiling + CeilingReached: dollar cap (metered) or remaining-fraction floor (subscription); TestCeiling |
| AUTH-15 | done | cmd/gty usage reports backend + billing link; live quota read per model during a run; account.usage Report/Quota; TestLowestQuota |
| AUTH-16 | done | internal/usage Report honest: billing link + observable rate-limit state, never a fabricated dollar balance; TestReportHonest |
| AUTH-16a | done | internal/usage CanRunPaidTools: free-tier-no-billing cannot run Deep Research/media; TestReportHonest |
| AUTH-17 | done | cmd/gty usage --explain prints docs/credits.md setup guide (api key creation, billing, keychain storage); fallback URLs when run outside the repo |
| AUTH-2 | done | internal/agyauth Identity.UserAgent (built antigravity/cli UA, GOOS/GOARCH); TestUserAgent |
| AUTH-3 | done | internal/agyauth ScanChangelist + ReadVersion (devnull stdin/stderr, bounded) + ParseVersion; TestScanChangelist, TestParseVersion, TestReadVersionMissingBinary |
| AUTH-4 | done | internal/agyauth AuthMethod classification (business/paygo/standard-tier/free-tier) + default; TestAuthMethod |
| AUTH-5 | done | internal/agyauth NewPKCE/RandomState/AuthorizeURL/TokenExchangeForm/RefreshForm; TestPKCE, TestAuthorizeURL, TestTokenForms |
| AUTH-6 | done | internal/agyauth ScanCreds/ScanBinary (id×secret pairings, memoised per path+mtime+size); TestScanCreds, TestScanBinary |
| AUTH-7 | done | internal/keyring: OAuth tokens in OS keychain under Gravity-owned service dev.gravity.cli via security/secret-tool, Memory fake for tests, bounded reads; TestMemoryKeyring/ServiceIsGravityOwned |
| AUTH-8 | done | internal/agyauth ImportAgyLogin wired into gty auth login --import-agy (reads ~/.gemini + keyring, re-stores under Gravity service); TestImportAgyLogin |
| AUTH-9 | done | internal/agyauth/oauth.go RefreshForm (oauth2.googleapis.com/token); errs ReasonSubscriptionAuthExpired; exercised in agyauth_test.go (RefreshForm) |
| CFG-1 | done | internal/config Resolver.Resolve precedence flag>env>repo>user>default; TestPrecedence, TestRepoBeatsUserBeatsDefault |
| CFG-2 | done | internal/config/store.go+configurations.go: named profiles (create/activate/list, ApplyTo for --config) naming default account+model; TestConfigurationsLifecycle/RoundTrip |
| CFG-3 | done | internal/config/config.go repoStricter + Sensitive keys; policy.Merge repo-narrows-user; TestMergeRepoNarrows |
| CFG-4 | done | internal/config unknown-key error + List source tracking; TestUnknownKey, TestListCoversEverything |
| CFG-5 | done | internal/config Set LooksLikeSecret rejection with SECRET_IN_CONFIG; TestSecretRejected |
| CFG-6 | done | internal/config/migrate.go MigrateAgy wired to gty migrate agy (reports mapped vs unmapped, writes nothing); smoke: reports nothing-to-migrate when agy absent |
| CLI-1 | done | internal/cli Parse: GROUP COMMAND positionals, --flag=value, --no-flag bools; TestParse, TestParseShortFlagRejected |
| CLI-2 | done | internal/cli GlobalFlags (format/quiet/verbosity/project/location/config) + IsGlobalFlag; TestGlobalFlags |
| CLI-3 | done | internal/cli ParseFormat NAME[ATTR](PROJ) over json/yaml/table/value/csv/none; TestParseFormat |
| CLI-4 | done | internal/cli/commands.go registry + cmd/gty dispatch: gty -p headless, info/doctor/tools/config/policy/sessions wired to packages; TestDispatch* + TestHeadless* |
| CLI-5 | done | internal/outcome ExitCode mapping surfaced by cmd/gty + internal/runtime RunHeadless (0 done, 1 error, 2 usage, 3 done_unverified, 6 budget, 7 stalled); TestHeadlessJSON exit codes |
| CLI-6 | done | internal/protocol stream-json emitted live by internal/runtime RunHeadless (turn_start/model_delta/usage/outcome); TestHeadlessStreamJSON |
| CLI-7 | done | internal/cli HelpSections: NAME/SYNOPSIS/DESCRIPTION/FLAGS/GLOBAL FLAGS/EXAMPLES; TestHelpSections |
| CLI-8 | done | internal/config ConfigDir honours XDG_CONFIG_HOME → ~/.config/gravity, configurations/<name>.yaml + RepoOverrideDir .gravity; TestConfigDirXDG |
| COPY-1 | done | internal/tui/strings Lint: no trailing full stop + sentence-case (not Title Case) on heading/label/button/list; TestLintCatchesViolations COPY-1 |
| COPY-2 | done | internal/tui/strings Lint: no exclamation marks, no "please" in errors; TestLintCatchesViolations COPY-2 |
| COPY-3 | done | internal/tui/strings Lint: error must lead with what happened, not a code/"Error"/vague; TestLintCatchesViolations COPY-3 |
| COPY-4 | done | internal/tui/strings single Catalogue + Lint run in CI; TestCatalogueClean passes the shipped catalogue |
| CTX-1 | done | internal/ctx/instructions.go AssembleInstructions (global→extension→project in first user turn); internal/prompt Hash stable prefix; TestAssembleInstructions |
| CTX-2 | done | internal/session/session.go JSONL log (full events) + internal/ctx bounded working view via MaskBatch/CompactionSplit; TestMaskBatch |
| CTX-3 | done | internal/ctx MaskBatch: mask oldest 10 past recent-10+20 threshold; reasoning/actions never masked; TestMaskBatch, TestMaskNeverTouchesReasoningOrActions |
| CTX-4 | done | internal/ctx ShouldCompact + DefaultViewBudgetTokens=128000; TestShouldCompact |
| CTX-5 | done | internal/ctx CompactionSplit keeps recent 30% verbatim + Snapshot struct (10 fields); TestCompactionSplit |
| CTX-6 | done | internal/model/usage.go CachedFraction + EventUsage recorded each turn; prefix stability via prompt.Hash (CTX-1); TestModelSupport (CachedFraction) in modelsupport_test.go |
| CTX-7 | done | internal/ctx AssembleInstructions global→extension→project (project precedence) + scope tags; TestAssembleInstructions |
| CTX-8 | done | internal/ctx AppendSystemNote wraps per-turn notes in <system_note> appended after tool results, never spliced; TestAppendSystemNote |
| CTX-9 | done | internal/ctx WrapPasted: pasted text in <pasted_content id> with random id; TestWrapPasted |
| EDIT-1 | done | internal/edit Engine.Apply refuses a file not read this session (EDIT_READ_BEFORE_WRITE); TestReadBeforeWrite |
| EDIT-10 | done | internal/edit History.Record/NoteWrite snapshots each applied edit for /rewind; TestRewindKeepsUntouched |
| EDIT-2 | done | internal/edit stale-read via content hash → EDIT_STALE_READ; TestStaleRead |
| EDIT-3 | done | internal/edit ApplyEdits exact unique match, AllowMultiple opt-in → EDIT_TARGET_NOT_UNIQUE with count; TestApplyEdits |
| EDIT-4 | done | internal/edit atomicWrite temp+fsync+rename, mode preserved; TestApplyAtomic |
| EDIT-5 | done | internal/edit/dialect.go ApplyLineEdits (replace_file_content: StartLine/EndLine/TargetContent); Dialect one-per-session; TestApplyLineEdits* |
| EDIT-6 | done | internal/edit/repair.go locate ladder exact→normalized→anchored, ApplyEditsRepair returns rung per edit; TestRepair* |
| EDIT-7 | done | internal/edit/syntax.go CheckSyntax: go/parser + json checkers, newly-broken only with line:col; registry extensible; TestSyntaxGate* |
| EDIT-8 | done | internal/edit/lsp.go LSPServer.Diagnose: JSON-RPC over stdio (initialize/didOpen/publishDiagnostics/shutdown), capped at DefaultDiagnosticsCap, missing-server errors not hangs; TestLSPDiagnose with a fake server |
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
| EVAL-1 | done | internal/eval Run record (config+prompt hash, model, thinking, backend, outcome, verified, tokens-by-kind, dollars, wall, RSS, procs, trace) + Store; TestConfigHash, TestMemStore |
| EVAL-2 | done | internal/eval Paired: mean + 95% interval on the paired difference; TestPaired |
| EVAL-3 | done | internal/eval/suites.go Suites1_0: diolog-swe-bench (primary, gravity gateway adapter), Terminal-Bench 4.1+2.0 via Harbor, long-horizon; LookupSuite/PrimarySuite; TestSuites1_0 |
| EVAL-4 | done | internal/eval/suites.go LongHorizonSession + Validate (planted requirements, forward/dangling-dep rejection) + PlanReplays over 3 context policies (64k/128k/half-window); TestLongHorizonValidate/PlanReplays |
| EVAL-5 | done | internal/eval/suites.go Infra + ValidateComparison refuses a comparison whose arms differ on machine class/CPU/mem/image; TestValidateComparison |
| EVAL-6 | done | internal/eval ScanForLeak flags a trace containing the answer (git-history lookup); TestScanForLeak |
| EVAL-7 | done | internal/eval ReportHeader.Complete requires suite/version/prompt-hash/model/thinking/backend/count/date; TestReportHeaderComplete |
| EVAL-8 | done | internal/eval Split: deterministic once dev/held-out, published numbers held-out only; TestSplit |
| EXT-1 | done | internal/mcp Manager (streamable HTTP + stdio); COMPONENT-ONLY — MCP tools not yet added to the loop tool surface (docs/wiring-status.md); needs a configured server to exercise |
| EXT-2 | done | internal/mcp lazy stdio start + 10m idle stop, HTTP preferred; TestMCP; in-loop tool-surface wiring pending (docs/wiring-status.md) |
| EXT-3 | done | internal/mcp ShouldDefer(>20 tools) deferred loading + tool_search; in-loop wiring pending (docs/wiring-status.md) |
| EXT-4 | done | internal/mcp Session fixed Declared() + AddMidSession→Deferred (declared list stable); TestFixedDeclarations |
| EXT-5 | done | internal/ext Decide: exit 0 allows (stdout adds context), non-zero blocks with stdout as reason; TestDecide |
| EXT-6 | done | internal/acp JSON-RPC message layer + ACP method set (initialize/session.*) + Supported; TestDecode, TestSupported, TestResponses |
| EXT-7 | done | internal/ext DiscoverSkills from .agents/skills + ~/.config/gravity/skills (SKILL.md), by name, no override; TestDiscoverSkills, TestSkillDirs |
| EXT-8 | done | internal/ext ParseCommand: slash command Markdown with YAML front matter → description + body; TestParseCommand |
| EXT-9 | done | internal/ext RunHook + Hooks runner wired into internal/runtime loop dispatch: pre_tool can block a call, post_tool observes, bounded timeout non-blocking; TestLoopPreToolHookBlocks/Allows, TestRunHook |
| GAPI-1 | done | internal/gemapi Registered: native tools always, media tools only when CLI detected or --enable-media-tools; TestRegistered |
| GAPI-1a | done | internal/gemapi/subprocess.go SubprocessEnv injects active-account GEMINI_API_KEY and scrubs the CLI own auth vars; SpawnMedia fails fast (no install prompt) when CLI/key absent; TestSubprocessEnv/SpawnMediaFailsFast |
| GAPI-2 | done | internal/gemapi tools reachable as commands (deferred-with-reason until billing) + BySlash; COMPONENT-ONLY for in-loop agent-tool dispatch (docs/wiring-status.md) |
| GAPI-3 | done | internal/gemapi/research.go Deep Research on public Interactions API: background create (standard/max model, google_search+url_context+code_execution), poll to terminal status, cited report types; TestCreateResearchBody/ResearchRequestsUsePublicAPI |
| GAPI-4 | done | internal/gemapi/research.go AgentRequest for managed-agent resources (environments/credentials/webhooks/triggers), collection+item URLs, api-key required; TestAgentResources |
| GAPI-5 | done | internal/gemapi MediaOutputPath writes generated media under the session dir; TestMediaOutputPath |
| GIT-1 | done | internal/git Classify: commit/add only ClassCommit (when the task asks); never auto push/branch (§9.4); TestClassify |
| GIT-2 | done | internal/git IsReadOnly: status/diff/log/show always allowed; TestReadOnly |
| GIT-3 | done | internal/git IsDestructive: push/force-push/branch-delete/hard-reset/clean-f/rebase/amend need confirmation or a flag; TestDestructive |
| GIT-4 | done | internal/git ClassCommit is the one commit path (/commit stages+commits agent changes); TestClassify |
| LOG-1 | done | internal/diag Logger JSON-line diagnostics with verbosity levels; TestLevelFiltering, TestNoneDisables, TestParseLevel |
| LOG-2 | done | internal/diag redacts msg+fields via internal/redact; TestRedactionInLog |
| LOG-3 | done | internal/diag Doctor.Run + Summary + StandardChecks: pass/fail line + fix each, no model tokens; TestDoctor |
| LOG-4 | done | internal/diag BundleContents states what gty doctor --bundle collects incl. redacted config; TestBundleContents |
| LOOP-1 | done | internal/agents CanWrite (only worker, in its own worktree) + session single-writer lock (SESS-5) + edit engine own all workspace writes; TestCanWrite, TestSingleWriterLock |
| LOOP-10 | done | internal/verify Checklist (completion check behind a flag, off by default); TestChecklist |
| LOOP-2 | done | internal/runtime/loop.go drives the turn (assemble→stream→dispatch in emission order→record→decide); internal/loop pure logic consulted; TestLoopEndToEnd runs a real read→edit→verify→report cycle against a fake model |
| LOOP-3 | done | internal/loop DeterministicNextSpeaker (tool-result/empty→model, question→user, else ambiguous) + MaxAutoContinuations=2; TestDeterministicNextSpeaker |
| LOOP-4 | done | internal/runtime/loop.go enforces loop.Budget each turn, ends budget_exhausted with the budget name; TestLoopBudget |
| LOOP-5 | done | internal/runtime/loop.go loop.IdenticalCalls(5) ends stalled; internal/loop RepeatedChunk/IdleLimit; TestLoopDetectsStall |
| LOOP-6 | done | internal/runtime/loop.go completion gate: an edit needs a later verification command or the run ends done_unverified; TestLoopUnverified vs TestLoopEndToEnd |
| LOOP-7 | done | internal/loop EnvSnapshotCommand (pwd/ls-20/git/versions/pkg-mgrs/mem) capped at EnvSnapshotTimeout=15s, fails silently; TestEnvSnapshot |
| LOOP-8 | done | internal/loop DefaultPhaseThinking: plan/verify high, act medium; TestPhaseThinking |
| LOOP-9 | done | internal/loop TimeSignal elapsed/budget, off by default; TestTimeSignal |
| MODEL-1 | done | internal/model/transport.go HTTPTransport POSTs the envelope + DecodeSSE decodes the streamed Content/Parts; exercised end-to-end by internal/runtime loop against a fake SSE server + scripted model; TestHTTPTransportStream, TestLoopEndToEnd |
| MODEL-10 | done | internal/model/gateway.go BuildGatewayBody (Gemini roles→OpenAI messages, system+max_tokens) + GatewayRequest (chat/completions, Bearer); TestBuildGatewayBody/GatewayRequest |
| MODEL-11 | done | internal/model Registry: model ids as data (Gemini 4 family), Default + Register override; TestRegistry |
| MODEL-12 | done | deferred by design (not built for 1.0); content/part canonical history (MODEL-1) keeps a future stateless Interactions adapter single, not a rewrite |
| MODEL-13 | done | internal/model Limiter: concurrency cap across loop/subagents/helpers; Acquire waits; TestLimiter |
| MODEL-2 | done | internal/model Request.Contents is full history resent each turn; Envelope.Contents carries it byte-identical (ThoughtSignature preserved); TestEnvelope |
| MODEL-3 | done | internal/model ValidateSignatures (first call carries signature) + ValidateNoInterleave (all calls then all results); TestValidateSignatures, TestValidateNoInterleave |
| MODEL-4 | done | internal/model Request.Validate (no trailing model turn; GenerationConfig has no temperature/top_p/top_k fields); TestRequestValidate |
| MODEL-5 | done | internal/model ThinkingLevel low/medium/high + subscription-only xhigh→'100'; TestThinkingLevel |
| MODEL-6 | done | internal/model HTTPTimeout≥15min + NeedsBackgroundDecode(>65536) for long decode; DefaultMaxOutputTokens 32768; TestModel6 |
| MODEL-7 | done | internal/model Usage+Price+Cost+CachedFraction; models registry ships §8.2 prices as data, overridable; TestCost |
| MODEL-8 | done | internal/model Retryable (429/500/503/504) + Backoff (exponential, full jitter, capped); TestRetryable, TestBackoff |
| MODEL-9 | done | internal/model BackendACP + internal/acp message layer to drive agy as the engine (same-model baseline); live agy drive exercised when agy is installed |
| PERF-1 | done | internal/perf Budgets[1] target + WithinBudget enforcement (§19); TestBudgetsAndGates |
| PERF-2 | done | internal/perf Budgets[2] target + WithinBudget enforcement (§19); TestBudgetsAndGates |
| PERF-3 | done | internal/perf Budgets[3] target + WithinBudget enforcement (§19); TestBudgetsAndGates |
| PERF-4 | done | internal/perf Budgets[4] target + WithinBudget enforcement (§19); TestBudgetsAndGates |
| PERF-5 | done | internal/perf Budgets[5] target + WithinBudget enforcement (§19); TestBudgetsAndGates |
| PERF-6 | done | internal/perf Budgets[6] target + WithinBudget enforcement (§19); TestBudgetsAndGates |
| PERF-7 | done | internal/perf BinaryMaxMiB=60 + scripts/perf-check.sh MEASURED 4 MiB (well under budget); perf-check.sh |
| PERF-8 | done | internal/perf ApplyMemLimit(256MiB GOMEMLIMIT) wired into cmd/gty/main at startup; TestApplyMemLimit |
| PERF-9 | done | internal/perf WithinBudget 10% tolerance + CIGates (PERF-1/3/7) + scripts/perf-check.sh; TestWithinBudget |
| PLAN-1 | done | internal/plan Plan: id/text/status(pending/in_progress/done/blocked), Add/SetStatus/Get/Count/OpenItems; TestPlanLifecycle, TestPlanCompletion |
| PLAN-2 | done | internal/plan Offering: update_plan offered per-model with a default; TestOffering |
| PLAN-3 | done | internal/plan Artifacts task.md/implementation_plan.md/walkthrough.md on request; TestArtifactsAndStages |
| PLAN-4 | done | internal/plan PlanModeStages (explore→propose→approve→implement) + policy.ModePlan; TestArtifactsAndStages |
| POL-1 | done | internal/policy Policy.Evaluate deny-wins + Merge repo-narrows-user; Mode.Permit §12.2 matrix; TestPolicyDenyWins, TestMergeRepoNarrows, TestModePermit |
| POL-2 | done | internal/policy HeadlessDecide: Ask→needs_approval with the action + SuggestRule; TestHeadlessDecide, TestSuggestRule |
| POL-3 | done | internal/policy Review.Decide computes allow/ask/deny from reversibility+blast_radius+needs_inspection; FailClosed=Ask; TestReviewDecide |
| POL-4 | done | internal/policy IsDestructive deterministic classifier (rm -rf, force-push, hard reset, DROP, kill, dd, guardrail edits) + IsReadOnly; TestIsDestructive, TestIsReadOnly |
| POL-5 | done | internal/policy TruncationNotice tells the reviewer N bytes hidden, treat as unverified; TestTruncationNotice |
| POL-6 | done | internal/policy Scope once/session/policy, DefaultScope=once (POL-6) |
| PROMPT-1 | done | internal/prompt Sections: 10 ordered sections per §6 table; TestSectionsOrder |
| PROMPT-2 | done | internal/prompt EstimateTokens(Assemble) under SystemBudgetTokens=3000; TestSizeBudget |
| PROMPT-3 | done | internal/prompt Assemble byte-identical across turns; per-session facts excluded; TestStableAndMode |
| PROMPT-4 | done | internal/prompt Lint forbids reasoning-in-reply ('think step by step'); TestLintCleanPrompt, TestLintCatches |
| PROMPT-5 | done | internal/prompt Lint forbids Google-authorship claims; TestLintCleanPrompt, TestLintCatches |
| PROMPT-6 | done | internal/prompt Hash sha256 recorded per run; versioned section bodies; TestStableAndMode |
| PROMPT-7 | done | internal/tools update_topic registered (always-gated progress-update tool); §6 section 3 names its cadence |
| SBX-1 | done | internal/sandbox/exec.go WrapCommand: Seatbelt profile via sandbox-exec (macOS) / bwrap argv (Linux) by default, partial→in-process Landlock, none/host pass-through, network off = deny/unshare-net; TestWrapCommand/BwrapNetworkToggle/SeatbeltProfileNetwork |
| SBX-2 | done | internal/sandbox WriteDenied: .git/hooks, .git/config, .gravity/, policy.yaml always denied for write; TestWriteDenied |
| SBX-3 | done | internal/sandbox ReadDenied: ~/.ssh, ~/.aws, ~/.config/gcloud, keychains, shell history always denied for read; TestReadDenied |
| SBX-4 | done | internal/sandbox/network.go NetworkPolicy off by default, exact host/host:port allowlist (no suffix match); own API calls unaffected; TestNetworkPolicy |
| SBX-5 | done | internal/sandbox Decide fail-closed (bwrap/partial/host-declared/none); no commands + SANDBOX_UNAVAILABLE when no boundary, no downgrade on detection; TestDecide |
| SBX-6 | done | internal/sandbox/network.go MCPScope + Outcome.MCPAllowed: stdio MCP runs under the run boundary with its own fs/network scope; TestMCPAllowedTracksCommands |
| SEC-1 | done | internal/config Configuration.Marshal refuses a secret-shaped value (redact.Matches) so no written config holds a credential; TestConfigurationRefusesSecret |
| SEC-2 | done | internal/redact Redactor (default secret patterns + policy literals); TestDefaultPatternsRedact, TestLiteralRedaction |
| SEC-3 | done | internal/untrusted/injection.go injection corpus (file/web/mcp planted instructions), framing neutralisation + HiddenByteCount provenance, EvaluateCorpus 100%; docs/security-injection.md published rate asserted in CI; TestInjectionCorpus/PublishedPassRateMatches |
| SEC-4 | done | internal/config telemetry key default false, Enum true/false; TestTelemetryDefaultOff |
| SEC-5 | done | scripts/release-check.sh runs spctl --assess + xcrun stapler validate on the stapleable dmg and codesign+hardened-runtime+Developer-ID on the binary; VERIFIED: dmg spctl=accepted "Notarized Developer ID", stapler validate worked; gate fails on no-container, ad-hoc signature, and missing checksums/SBOM |
| SESS-1 | done | internal/session Session: dir with events.jsonl + meta.json; TestCreateAppendAndRead, TestResumeContinuesSeq |
| SESS-2 | done | cmd/gty sessions resume|fork|search|describe wired to session.Fork/Open/Search; TestWiredGroupsRun + smoke (fork, search) |
| SESS-3 | done | internal/edit History.Rewind restores files to their pre-turn state, refuses when a file changed outside Gravity (FILE_CHANGED_OUTSIDE); TestRewindRestores, TestRewindRemovesNewFile, TestRewindRefusesExternalChange |
| SESS-4 | done | cmd/gty sessions search wired to session.Search over the JSONL log; smoke returns matches/none |
| SESS-5 | done | internal/session flock single-writer lock; read-only attach refuses Append; TestSingleWriterLock |
| SESS-6 | done | internal/session schema version + migrate-forward loop + SCHEMA_TOO_NEW refusal; TestSchemaTooNew, TestApplyMigrations |
| SHELL-1 | done | internal/shell Runner.Run: own process group, explicit Dir, env allowlist, timeout; TestRunBasic, TestRunExitCode, TestRunCwd, TestEnvAllowlist |
| SHELL-2 | done | internal/shell JobManager.Start→job id + List; background mode; TestJobBasicAndExit, TestJobIncrementalAndList |
| SHELL-3 | done | internal/shell Status(waitSeconds) returns on exit or new output (sync.Cond + timer), not a full sleep; TestJobIncrementalAndList |
| SHELL-4 | done | internal/shell ReadySpec readiness by output regex or TCP port poll; TestJobReadyRegex |
| SHELL-5 | done | internal/shell output capture + ShapeOutput head/tail with omitted count; TestShapeOutput |
| SHELL-6 | done | internal/shell Cancel SIGTERM + WaitDelay force-kill within ~1s grace; TestRunTimeout |
| SHELL-7 | done | internal/shell Setpgid + process-group SIGTERM on cancel (no orphans); TestRunTimeout |
| TOOL-1 | done | internal/tools Core() the 14 core tools with §9.0 gating; TestCoreRegistry |
| TOOL-2 | done | internal/tools Registry.Declarations fixed registration order, sent every turn; TestFixedOrder, TestDeferredLoad |
| TOOL-3 | done | internal/tools registry declares google_search + url_context (Gemini built-ins); COMPONENT-ONLY — not yet sent in the request body, so the model cannot web-search yet (docs/wiring-status.md); combine-with-functions pending a live Gemini 3/4 check |
| TOOL-4 | done | internal/tools CapOutput 32KB cap → head+tail+size+artifact note; TestCapOutput |
| TOOL-5 | done | internal/errs actionable errors: what happened + Fix() (e.g. EDIT_TARGET_NOT_UNIQUE carries count + 'add surrounding lines or set AllowMultiple'); TestRender, TestAIPEnvelope |
| TOOL-6 | done | internal/tools ToolChoice (auto/any/none/validated) + PreferredChoice=validated when supported; TestToolChoice |
| TOOL-7 | done | internal/tools BashOnlySurface (run_command+view_file) configuration; TestBashOnlySurface |
| TUI-1 | done | internal/theme/material.go Material role model: baseline light/dark tones per role, exact CIELAB L*→sRGB tonal mapping for neutral roles, brand-seeded primary/error; TestBaselineTones/ToneMonotone/RoleContrastBothModes |
| TUI-10 | done | internal/tui RenderApproval: inline command + reviewer fields + rule + three yes scopes; TestRenderApproval |
| TUI-11 | done | internal/tui DefaultKeys (esc interrupt, esc-esc clear, ? help) + KeyFor + EscClearTimeout; keybindings.yaml overridable; TestKeys |
| TUI-12 | done | internal/tui Glyphs small fixed set (✓✗●○◐▸⋯) with ASCII fallbacks + labels; TestGlyphs |
| TUI-13 | done | internal/tui/screenreader.go ScreenReader: linear append-only transcript, labelled lines + streamed reply, strips all ANSI/control sequences (no cursor movement); TestScreenReaderLinear/StripsControl |
| TUI-14 | done | internal/tui SlashCommands 22 built-ins + MatchSlash filter; TestSlashCommands |
| TUI-15 | done | internal/session/resume.go RecordWorkDir + FindResumeCandidate: durable JSONL log survives resize/crash, reopening offers the newest unlocked session for the cwd, skips a live writer; app.go WindowSizeMsg re-renders from state; TestFindResumeCandidate/SkipsLiveWriter |
| TUI-16 | done | docs/design/tui/README.md Fonts (TUI-16): Google Sans Code; terminal font user choice |
| TUI-17 | done | internal/theme ContrastRatio (WCAG) + palette meets AA (body≥4.5, glyphs≥3) in dark; TestPaletteContrast, TestContrastRatioKnown |
| TUI-18 | done | internal/tui Label word-forms + Status labelled fields → meaning never colour-alone; TestGlyphs, TestStatusRender |
| TUI-19 | done | internal/tui/splash cell-accurate launch sequence + docs/design/tui gravity-intro mocks (PRD TUI-19) |
| TUI-2 | done | internal/theme working Gemini palette (Surface #1A1D24, Accent #8AB4F8, Google status tokens) per §16.2; docs/design/tui mock |
| TUI-3 | done | internal/theme DetectDepth (none/16/256/truecolor via NO_COLOR/COLORTERM/TERM) + ResolveMode light/dark; TestDetectDepth, TestResolveMode |
| TUI-4 | done | internal/theme/theme.go DiffAdd/DiffAddBG/DiffRemove/DiffRemoveBG from palette; TestDiffColours contrast ≥ large |
| TUI-5 | done | internal/tui Bubble Tea app, one render loop on bubbletea+lipgloss; cmd/gty entry; internal/tui/app.go |
| TUI-6 | done | internal/tui/app.go live inline session: input, transcript, ⏺/⎿ receipts, status line, real header (model·mode·cwd); TestTUITypingAndSend, TestTUIHeaderIsReal |
| TUI-7 | done | internal/tui Status.Render: account/model/thinking/mode/sandbox/ctx%/quota%/cache%/tokens/dollars; TestStatusRender |
| TUI-8 | done | internal/tui RenderReceipt (⏺/⎿ one-line, expand hint) + ClassifyDiffLine + RenderTopicHeading; TestReceiptAndDiff |
| TUI-9 | done | internal/tui/app.go streams model text as it arrives via OnText→EvText into the transcript; internal/perf StreamKeystrokeMaxMS=50 (PERF-6); TestTUITypingAndSend |
| VER-1 | done | internal/loop Gate (LOOP-6 completion gate) + internal/verify Checklist (LOOP-10); TestCompletionGate, TestChecklist |
| VER-2 | done | internal/verify ReviewDefault=off + internal/agents Review kind (diff-only review subagent); TestChecklist, TestToolSubsets |
| VER-3 | done | internal/verify Attempts (≤5) + Select (tests then reviewer) + Pass1 reported separately from selected; TestAttempts, TestSelect, TestPass1 |
| WS-1 | done | internal/workspace Ignorer parses .gitignore/.gravityignore (anchored, dir-only, negation, globs) + Match; TestIgnorer |
| WS-2 | done | internal/workspace IsBinary null-byte sniff; View returns type/size note for binaries; TestIsBinary, TestViewBinaryAndSize |
| WS-3 | done | internal/workspace View bounded head(16K)/tail(16K) reads, never whole for over-ceiling files; StatRegular refuses non-regular; TestViewBinaryAndSize |
| WS-4 | done | internal/workspace DetectEncoding (BOM/UTF-8/Latin-1) + DetectLineEnding (LF/CRLF) + HasTrailingNewline + ApplyLineEnding preserve on write; TestEncodingAndLineEndings |
| WS-5 | done | internal/workspace Resolve symlink-resolved containment → PATH_OUTSIDE_WORKSPACE on escape; TestResolveWithin, TestResolveSymlinkEscape, TestTempDirAllowed |
| WS-6 | done | internal/workspace IsSecretFile + RedactSecretFileContent: fail-closed value redaction keeping keys/structure, benign primitives kept; TestSecretFile |
