🫥 VERDICT: A
CONFIDENCE: high

### Ranking
A — Closes the confirmed defects without expanding product scope; fail-closed handling directly addresses the discarded sandbox-enforcement signal (`internal/runtime/executor.go:194`, `internal/runtime/executor.go:675`).
B — Includes the necessary fixes, but adds Linux enforcement implementation without the live Linux validation environment specified in the brief; the current partial path merely returns unchanged arguments and an enforcement flag (`internal/sandbox/exec.go:130`).
C — Includes the fixes but reopens explicitly deferred Vertex and multimodal scope (`docs/open-questions.md:253`, `docs/open-questions.md:254`).
D — Leaves a potential sandbox bypass and unchecked HTTP response correlation in place, incompatible with closing confirmed defects (`internal/runtime/executor.go:675`, `internal/mcp/client.go:294`–`303`).

### Additional gaps or caveats noticed (file:line)
- **Session ownership is not consistently enforced:** `Create` overwrites metadata before acquiring the lock; `Open` migrates and counts events before locking; `SaveHistory` and `RecordWorkDir` do not check writer ownership (`internal/session/session.go:106`–`110`, `internal/session/session.go:142`–`155`, `internal/session/resume.go:21`–`26`, `internal/session/resume.go:106`–`107`). Move mutations and recovery behind the writer lock, and close acquired resources on initialization failures.
- **LSP execution bypasses command refusal:** `diagnose` never checks `CommandRefusal`, although `run_command` does; it also discards the Landlock flag (`internal/runtime/executor.go:161`–`198`, `internal/runtime/executor.go:235`–`239`). Apply fail-closed policy to every subprocess launch, including diagnostics.
- **Bubblewrap has another guardrail gap:** the workspace is writable and absent protected paths are skipped by `--ro-bind-try`; the cited in-process edit guard cannot constrain arbitrary shell writes (`internal/sandbox/exec.go:86`–`97`, `internal/runtime/executor.go:547`, `internal/runtime/executor.go:690`). Restrict/refuse affected execution until OS enforcement is demonstrated; deferring Landlock must not imply this path is verified safe.
- **TUI cancellation can remain blocked:** approval waits and event sends do not select on cancellation (`cmd/gty/tuirunner.go:120`–`129`, `cmd/gty/tuirunner.go:144`–`163`). Also, compaction changes history without adjusting rewind marks, and rewind does not persist the resulting history (`cmd/gty/main.go:595`–`603`, `cmd/gty/main.go:617`, `cmd/gty/main.go:717`–`723`).
- **ACP advertises capabilities it does not implement here:** `loadSession` and embedded context are advertised, but loading an unknown ID merely creates a directory mapping, while prompt decoding retains only `type` and `text` (`internal/acp/server.go:76`–`77`, `internal/acp/server.go:96`–`114`, `internal/acp/server.go:130`–`155`). Implement truthful loading/context handling or explicitly reject unsupported operations and correct capability declarations.

### Why
A best matches the requested closure: argument parsing accepts only equals forms for several flags, ACP discards session identity, and history is overwritten directly (`cmd/gty/main.go:97`–`106`, `cmd/gty/more_cmds.go:208`, `internal/session/resume.go:106`–`107`). Implement A with the additional concrete defects above included, production implementations only, targeted regression and concurrency tests, and no benchmark/eval sweeps or trademark work, consistent with the recorded exclusions (`docs/open-questions.md:251`, `docs/open-questions.md:260`). Treat `HiddenByteCount` as provenance metadata—not demonstrated injection prevention—and label its units correctly: it counts qualifying runes rather than bytes (`internal/untrusted/injection.go:70`–`81`, `internal/untrusted/injection.go:99`–`102`). Require all seven performance budgets to remain satisfied; passing the shell gate alone does not establish that, because it permits 10% tolerance and measures only PERF-1/2/3/7 (`scripts/perf-check.sh:2`–`5`, `scripts/perf-check.sh:15`–`18`, `scripts/perf-check.sh:53`–`54`, `docs/wiring-status.md:149`). This is a source review, not execution evidence: I ran no tests, cannot establish repository-wide zero callers from the listed files alone, and would refresh documentation claims against actual acceptance results (`docs/wiring-status.md:13`–`20`, `docs/wiring-status.md:65`).

### What would change my mind
A required Linux deployment plus live kernel-level acceptance evidence could favor B. Explicit owner reprioritization of Vertex or inline attachments, with the necessary environment and preserved performance budgets, could favor C.

### Risk if this is wrong
A could defer a capability the owner actually needs and require another implementation cycle. The greater risk is treating targeted fixes as blanket acceptance while unsupported execution paths remain enabled.

### Better option (only if one exists)
none