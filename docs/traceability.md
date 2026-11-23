# Traceability (ENG-6)

Every PRD requirement id maps to its implementation evidence (file:symbol
and test). Generated from docs/goals/requirements.tsv by scripts/gen-traceability.sh.

| ID | Status | Evidence |
|---|---|---|
| AGENT-1 | todo | — |
| AGENT-2 | done | internal/agents Kind explore/review/worker + ToolSubset per kind; TestToolSubsets, TestCanWrite |
| AGENT-3 | done | internal/agents MaxDepth=1, MaxConcurrency=3, Limits token/wall; TestCaps |
| AGENT-4 | todo | — |
| AGENT-5 | todo | — |
| AUTH-1 | todo | — |
| AUTH-10 | done | internal/model NewEnvelope adapts the internal request to the Cloud Code Assist envelope (sessionId/cascadeId/trajectoryId/modelInfo/labels); endpoints AUTH-1; TestEnvelope |
| AUTH-11 | todo | — |
| AUTH-12 | done | internal/account Store Add/List/Switch/SetDefault (multiple accounts, keyring ref not secret); TestAddAndActive, TestSwitch |
| AUTH-13 | done | internal/account SetFailover + AdvanceFailover: explicit chain, metered step only if in chain, exhaustion→budget; TestFailover |
| AUTH-14 | done | internal/account Ceiling + CeilingReached: dollar cap (metered) or remaining-fraction floor (subscription); TestCeiling |
| AUTH-15 | done | internal/usage Quota RemainingFraction + AtLimit (failover) + LowestQuota (status line); TestQuotaAtLimit, TestLowestQuota |
| AUTH-16 | done | internal/usage Report honest: billing link + observable rate-limit state, never a fabricated dollar balance; TestReportHonest |
| AUTH-16a | done | internal/usage CanRunPaidTools: free-tier-no-billing cannot run Deep Research/media; TestReportHonest |
| AUTH-17 | todo | — |
| AUTH-2 | done | internal/agyauth Identity.UserAgent (built antigravity/cli UA, GOOS/GOARCH); TestUserAgent |
| AUTH-3 | done | internal/agyauth ScanChangelist + ReadVersion (devnull stdin/stderr, bounded) + ParseVersion; TestScanChangelist, TestParseVersion, TestReadVersionMissingBinary |
| AUTH-4 | done | internal/agyauth AuthMethod classification (business/paygo/standard-tier/free-tier) + default; TestAuthMethod |
| AUTH-5 | done | internal/agyauth NewPKCE/RandomState/AuthorizeURL/TokenExchangeForm/RefreshForm; TestPKCE, TestAuthorizeURL, TestTokenForms |
| AUTH-6 | done | internal/agyauth ScanCreds/ScanBinary (id×secret pairings, memoised per path+mtime+size); TestScanCreds, TestScanBinary |
| AUTH-7 | todo | — |
| AUTH-8 | todo | — |
| AUTH-9 | todo | — |
| CFG-1 | done | internal/config Resolver.Resolve precedence flag>env>repo>user>default; TestPrecedence, TestRepoBeatsUserBeatsDefault |
| CFG-2 | todo | — |
| CFG-3 | todo | — |
| CFG-4 | done | internal/config unknown-key error + List source tracking; TestUnknownKey, TestListCoversEverything |
| CFG-5 | done | internal/config Set LooksLikeSecret rejection with SECRET_IN_CONFIG; TestSecretRejected |
| CFG-6 | todo | — |
| CLI-1 | done | internal/cli Parse: GROUP COMMAND positionals, --flag=value, --no-flag bools; TestParse, TestParseShortFlagRejected |
| CLI-2 | done | internal/cli GlobalFlags (format/quiet/verbosity/project/location/config) + IsGlobalFlag; TestGlobalFlags |
| CLI-3 | done | internal/cli ParseFormat NAME[ATTR](PROJ) over json/yaml/table/value/csv/none; TestParseFormat |
| CLI-4 | todo | — |
| CLI-5 | done | internal/outcome Outcome.ExitCode (0 done,1 error,2 usage,3 unverified,4 blocked,5 approval,6 budget,7 stalled,130 interrupted); TestExitCodes, TestUsageAndInterruptCodes |
| CLI-6 | todo | — |
| CLI-7 | done | internal/cli HelpSections: NAME/SYNOPSIS/DESCRIPTION/FLAGS/GLOBAL FLAGS/EXAMPLES; TestHelpSections |
| CLI-8 | todo | — |
| COPY-1 | todo | — |
| COPY-2 | todo | — |
| COPY-3 | todo | — |
| COPY-4 | todo | — |
| CTX-1 | todo | — |
| CTX-2 | todo | — |
| CTX-3 | done | internal/ctx MaskBatch: mask oldest 10 past recent-10+20 threshold; reasoning/actions never masked; TestMaskBatch, TestMaskNeverTouchesReasoningOrActions |
| CTX-4 | done | internal/ctx ShouldCompact + DefaultViewBudgetTokens=128000; TestShouldCompact |
| CTX-5 | done | internal/ctx CompactionSplit keeps recent 30% verbatim + Snapshot struct (10 fields); TestCompactionSplit |
| CTX-6 | todo | — |
| CTX-7 | done | internal/ctx AssembleInstructions global→extension→project (project precedence) + scope tags; TestAssembleInstructions |
| CTX-8 | todo | — |
| CTX-9 | done | internal/ctx WrapPasted: pasted text in <pasted_content id> with random id; TestWrapPasted |
| EDIT-1 | done | internal/edit Engine.Apply refuses a file not read this session (EDIT_READ_BEFORE_WRITE); TestReadBeforeWrite |
| EDIT-10 | done | internal/edit History.Record/NoteWrite snapshots each applied edit for /rewind; TestRewindKeepsUntouched |
| EDIT-2 | done | internal/edit stale-read via content hash → EDIT_STALE_READ; TestStaleRead |
| EDIT-3 | done | internal/edit ApplyEdits exact unique match, AllowMultiple opt-in → EDIT_TARGET_NOT_UNIQUE with count; TestApplyEdits |
| EDIT-4 | done | internal/edit atomicWrite temp+fsync+rename, mode preserved; TestApplyAtomic |
| EDIT-5 | todo | — |
| EDIT-6 | todo | — |
| EDIT-7 | todo | — |
| EDIT-8 | todo | — |
| EDIT-9 | todo | — |
| ENG-1 | todo | — |
| ENG-2 | todo | — |
| ENG-3 | todo | — |
| ENG-4 | todo | — |
| ENG-5 | todo | — |
| ENG-6 | todo | — |
| ENG-7 | todo | — |
| ERR-1 | done | internal/errs/errs.go MarshalJSON (AIP-193 envelope); TestAIPEnvelope |
| ERR-2 | done | internal/errs ValidReason/ValidMetadataKey; TestReasonAndCodeShape, TestMetadataKeyValidation |
| ERR-3 | done | internal/errs/catalogue.go reason→code map; TestReasonCodeStable |
| ERR-4 | done | internal/errs Error.Render/RenderLine; TestRender |
| ERR-5 | done | docs/errors.md + TestErrorsDocMatchesCatalogue audit |
| EVAL-1 | done | internal/eval Run record (config+prompt hash, model, thinking, backend, outcome, verified, tokens-by-kind, dollars, wall, RSS, procs, trace) + Store; TestConfigHash, TestMemStore |
| EVAL-2 | done | internal/eval Paired: mean + 95% interval on the paired difference; TestPaired |
| EVAL-3 | todo | — |
| EVAL-4 | todo | — |
| EVAL-5 | todo | — |
| EVAL-6 | done | internal/eval ScanForLeak flags a trace containing the answer (git-history lookup); TestScanForLeak |
| EVAL-7 | done | internal/eval ReportHeader.Complete requires suite/version/prompt-hash/model/thinking/backend/count/date; TestReportHeaderComplete |
| EVAL-8 | done | internal/eval Split: deterministic once dev/held-out, published numbers held-out only; TestSplit |
| EXT-1 | done | internal/mcp Manager + Transport (stdio/http) MCP client; TestLazyAndIdle |
| EXT-2 | done | internal/mcp Manager lazy stdio start + IdleServers idle-stop; HTTP endpoint never forks; TestLazyAndIdle |
| EXT-3 | done | internal/mcp ShouldDefer(>20 tools) for tool_search deferral; TestShouldDefer |
| EXT-4 | done | internal/mcp Session fixed Declared() + AddMidSession→Deferred (declared list stable); TestFixedDeclarations |
| EXT-5 | done | internal/ext Decide: exit 0 allows (stdout adds context), non-zero blocks with stdout as reason; TestDecide |
| EXT-6 | done | internal/acp JSON-RPC message layer + ACP method set (initialize/session.*) + Supported; TestDecode, TestSupported, TestResponses |
| EXT-7 | done | internal/ext DiscoverSkills from .agents/skills + ~/.config/gravity/skills (SKILL.md), by name, no override; TestDiscoverSkills, TestSkillDirs |
| EXT-8 | done | internal/ext ParseCommand: slash command Markdown with YAML front matter → description + body; TestParseCommand |
| EXT-9 | done | internal/ext HookInput schema (event/session/turn/payload) + Encode + HookTimeout=10s + WrapUntrusted; TestHookInputEncode, TestWrapUntrusted |
| GAPI-1 | done | internal/gemapi Registered: native tools always, media tools only when CLI detected or --enable-media-tools; TestRegistered |
| GAPI-1a | todo | — |
| GAPI-2 | done | internal/gemapi BySlash slash↔tool map (policy-gated agent tools + TUI slash commands); TestBySlash |
| GAPI-3 | todo | — |
| GAPI-4 | todo | — |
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
| LOOP-2 | done | internal/loop TurnSteps + PartitionCalls (independent reads concurrent, writes in emission order, results returned together); TestTurnStepsAndPartition |
| LOOP-3 | done | internal/loop DeterministicNextSpeaker (tool-result/empty→model, question→user, else ambiguous) + MaxAutoContinuations=2; TestDeterministicNextSpeaker |
| LOOP-4 | done | internal/loop Budget.Exceeded (turns/tokens/dollars/wall), zero=unlimited; TestBudgetExceeded |
| LOOP-5 | done | internal/loop IdenticalCalls(5), RepeatedChunk(50,10), IdleLimit=3; TestIdenticalCalls, TestRepeatedChunk |
| LOOP-6 | done | internal/loop Gate: finish done only if verification ran since last edit; TestCompletionGate |
| LOOP-7 | done | internal/loop EnvSnapshotCommand (pwd/ls-20/git/versions/pkg-mgrs/mem) capped at EnvSnapshotTimeout=15s, fails silently; TestEnvSnapshot |
| LOOP-8 | done | internal/loop DefaultPhaseThinking: plan/verify high, act medium; TestPhaseThinking |
| LOOP-9 | done | internal/loop TimeSignal elapsed/budget, off by default; TestTimeSignal |
| MODEL-1 | done | internal/model BackendKind (subscription/api-key/vertex/gateway/acp) + v1internal endpoints + content/part canonical history behind one interface; TestEndpointURLs, TestEnvelope |
| MODEL-10 | todo | — |
| MODEL-11 | done | internal/model Registry: model ids as data (Gemini 4 family), Default + Register override; TestRegistry |
| MODEL-12 | todo | — |
| MODEL-13 | done | internal/model Limiter: concurrency cap across loop/subagents/helpers; Acquire waits; TestLimiter |
| MODEL-2 | done | internal/model Request.Contents is full history resent each turn; Envelope.Contents carries it byte-identical (ThoughtSignature preserved); TestEnvelope |
| MODEL-3 | done | internal/model ValidateSignatures (first call carries signature) + ValidateNoInterleave (all calls then all results); TestValidateSignatures, TestValidateNoInterleave |
| MODEL-4 | done | internal/model Request.Validate (no trailing model turn; GenerationConfig has no temperature/top_p/top_k fields); TestRequestValidate |
| MODEL-5 | done | internal/model ThinkingLevel low/medium/high + subscription-only xhigh→'100'; TestThinkingLevel |
| MODEL-6 | done | internal/model HTTPTimeout≥15min + NeedsBackgroundDecode(>65536) for long decode; DefaultMaxOutputTokens 32768; TestModel6 |
| MODEL-7 | done | internal/model Usage+Price+Cost+CachedFraction; models registry ships §8.2 prices as data, overridable; TestCost |
| MODEL-8 | done | internal/model Retryable (429/500/503/504) + Backoff (exponential, full jitter, capped); TestRetryable, TestBackoff |
| MODEL-9 | todo | — |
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
| SBX-1 | todo | — |
| SBX-2 | done | internal/sandbox WriteDenied: .git/hooks, .git/config, .gravity/, policy.yaml always denied for write; TestWriteDenied |
| SBX-3 | done | internal/sandbox ReadDenied: ~/.ssh, ~/.aws, ~/.config/gcloud, keychains, shell history always denied for read; TestReadDenied |
| SBX-4 | todo | — |
| SBX-5 | done | internal/sandbox Decide fail-closed (bwrap/partial/host-declared/none); no commands + SANDBOX_UNAVAILABLE when no boundary, no downgrade on detection; TestDecide |
| SBX-6 | todo | — |
| SEC-1 | todo | — |
| SEC-2 | done | internal/redact Redactor (default secret patterns + policy literals); TestDefaultPatternsRedact, TestLiteralRedaction |
| SEC-3 | todo | — |
| SEC-4 | todo | — |
| SEC-5 | todo | — |
| SESS-1 | done | internal/session Session: dir with events.jsonl + meta.json; TestCreateAppendAndRead, TestResumeContinuesSeq |
| SESS-2 | done | internal/session Fork copies the log to a turn as an independent writer; Open resumes from the log; TestFork |
| SESS-3 | done | internal/edit History.Rewind restores files to their pre-turn state, refuses when a file changed outside Gravity (FILE_CHANGED_OUTSIDE); TestRewindRestores, TestRewindRemovesNewFile, TestRewindRefusesExternalChange |
| SESS-4 | done | internal/session Search over the JSONL log (SQLite FTS is a rebuildable accelerator); TestSearch |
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
| TOOL-3 | done | internal/tools BuiltinTools: google_search+url_context always, code_execution off by default (CodeExecutionDefault=false); TestBuiltinTools |
| TOOL-4 | done | internal/tools CapOutput 32KB cap → head+tail+size+artifact note; TestCapOutput |
| TOOL-5 | done | internal/errs actionable errors: what happened + Fix() (e.g. EDIT_TARGET_NOT_UNIQUE carries count + 'add surrounding lines or set AllowMultiple'); TestRender, TestAIPEnvelope |
| TOOL-6 | done | internal/tools ToolChoice (auto/any/none/validated) + PreferredChoice=validated when supported; TestToolChoice |
| TOOL-7 | done | internal/tools BashOnlySurface (run_command+view_file) configuration; TestBashOnlySurface |
| TUI-1 | todo | — |
| TUI-10 | done | internal/tui RenderApproval: inline command + reviewer fields + rule + three yes scopes; TestRenderApproval |
| TUI-11 | done | internal/tui DefaultKeys (esc interrupt, esc-esc clear, ? help) + KeyFor + EscClearTimeout; keybindings.yaml overridable; TestKeys |
| TUI-12 | done | internal/tui Glyphs small fixed set (✓✗●○◐▸⋯) with ASCII fallbacks + labels; TestGlyphs |
| TUI-13 | todo | — |
| TUI-14 | done | internal/tui SlashCommands 22 built-ins + MatchSlash filter; TestSlashCommands |
| TUI-15 | todo | — |
| TUI-16 | todo | — |
| TUI-17 | done | internal/theme ContrastRatio (WCAG) + palette meets AA (body≥4.5, glyphs≥3) in dark; TestPaletteContrast, TestContrastRatioKnown |
| TUI-18 | done | internal/tui Label word-forms + Status labelled fields → meaning never colour-alone; TestGlyphs, TestStatusRender |
| TUI-19 | done | internal/tui/splash cell-accurate launch sequence + docs/design/tui gravity-intro mocks (PRD TUI-19) |
| TUI-2 | done | internal/theme working Gemini palette (Surface #1A1D24, Accent #8AB4F8, Google status tokens) per §16.2; docs/design/tui mock |
| TUI-3 | done | internal/theme DetectDepth (none/16/256/truecolor via NO_COLOR/COLORTERM/TERM) + ResolveMode light/dark; TestDetectDepth, TestResolveMode |
| TUI-4 | todo | — |
| TUI-5 | done | internal/tui Bubble Tea app, one render loop on bubbletea+lipgloss; cmd/gty entry; internal/tui/app.go |
| TUI-6 | done | internal/tui inline layout: firstrun (no side panel) + Status/RenderReceipt renderers; 80×24 floor in docs/design/tui main-ideal-80 |
| TUI-7 | done | internal/tui Status.Render: account/model/thinking/mode/sandbox/ctx%/quota%/cache%/tokens/dollars; TestStatusRender |
| TUI-8 | done | internal/tui RenderReceipt (⏺/⎿ one-line, expand hint) + ClassifyDiffLine + RenderTopicHeading; TestReceiptAndDiff |
| TUI-9 | todo | — |
| VER-1 | done | internal/loop Gate (LOOP-6 completion gate) + internal/verify Checklist (LOOP-10); TestCompletionGate, TestChecklist |
| VER-2 | done | internal/verify ReviewDefault=off + internal/agents Review kind (diff-only review subagent); TestChecklist, TestToolSubsets |
| VER-3 | done | internal/verify Attempts (≤5) + Select (tests then reviewer) + Pass1 reported separately from selected; TestAttempts, TestSelect, TestPass1 |
| WS-1 | done | internal/workspace Ignorer parses .gitignore/.gravityignore (anchored, dir-only, negation, globs) + Match; TestIgnorer |
| WS-2 | done | internal/workspace IsBinary null-byte sniff; View returns type/size note for binaries; TestIsBinary, TestViewBinaryAndSize |
| WS-3 | done | internal/workspace View bounded head(16K)/tail(16K) reads, never whole for over-ceiling files; StatRegular refuses non-regular; TestViewBinaryAndSize |
| WS-4 | done | internal/workspace DetectEncoding (BOM/UTF-8/Latin-1) + DetectLineEnding (LF/CRLF) + HasTrailingNewline + ApplyLineEnding preserve on write; TestEncodingAndLineEndings |
| WS-5 | done | internal/workspace Resolve symlink-resolved containment → PATH_OUTSIDE_WORKSPACE on escape; TestResolveWithin, TestResolveSymlinkEscape, TestTempDirAllowed |
| WS-6 | done | internal/workspace IsSecretFile + RedactSecretFileContent: fail-closed value redaction keeping keys/structure, benign primitives kept; TestSecretFile |
