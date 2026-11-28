🫥 VERDICT: A
CONFIDENCE: high

### Ranking

A — Concrete paths bypass workspace, sandbox and permission boundaries (`internal/runtime/executor.go:433`, `internal/mcp/client.go:88`, `internal/runtime/permission.go:79`).
B — Cancellation can corrupt MCP transport state, and unsuccessful verification can still satisfy completion (`internal/mcp/client.go:131`, `internal/runtime/loop.go:662`).
C — CLI/config integration needs hardening, particularly budget conversion, but the boundary failures warrant priority (`cmd/gty/runconfig.go:89`).
D — Shipping unchanged leaves the concrete failures below unresolved (`internal/runtime/executor.go:810`).

### Concrete findings (file:line)

All paths are relative to `/Users/lukerhodes/Dev/gravity`.

- **high — Search escapes the workspace through file symlinks.** `internal/runtime/executor.go:413` resolves only the search root; `:433` subsequently reads every non-directory entry without resolving its target or checking credential-path restrictions. A benignly named symlink can expose private text outside the workspace. Missing regression: search a workspace containing an external-file symlink and assert its contents never reach the model; the existing redaction integration test uses an ordinary `.env` (`internal/runtime/safety_e2e_test.go:32`).

- **high — Stdio MCP servers run outside the sandbox.** `internal/mcp/config.go:111` forwards the configured executable directly to `exec.Command` (`internal/mcp/client.go:88`), without sandbox wrapping or a commands-allowed check. Cold discovery starts it before tool execution (`internal/runtime/mcp.go:132`). Missing regression: a real MCP child attempting forbidden reads/writes/network access, including when no sandbox is available; the purported boundary test only checks a boolean helper (`internal/sandbox/sandbox_test.go:130`).

- **high — MCP calls bypass mode restrictions and deferred target denies.** Dynamic MCP names default to read-class and therefore Allow in ask/plan modes (`internal/runtime/permission.go:74`, `:89`). Policy checks the outer name (`:124`), while `mcp_invoke` dispatches its nested target without re-gating (`internal/runtime/executor.go:797`, `:810`), bypassing a deny naming that target. Missing regression: mutating direct/deferred tools across modes and explicit target denies; existing invocation coverage tests an unknown target (`internal/runtime/deferral_test.go:56`).

- **high — Explicit command denies do not survive nested shells.** `internal/policy/rules.go:86` matches normalized outer arguments without recursively evaluating `sh -c` payloads, although the extraction helper exists (`internal/policy/shell.go:141`). Thus `sh -c 'git push origin main'` evades a `git push` deny. Missing regression: nested-shell deny enforcement; existing deny tests omit this case (`internal/policy/policy_test.go:151`), while wrapper tests exercise only destructive classification (`:171`).

- **high — Shell sandbox protection differs from in-process write protection.** `.mcp.json` and `policy.yaml` are denied by `internal/sandbox/sandbox.go:74`, `:96`, but Seatbelt’s workspace write exceptions protect only `.git`/`.gravity` (`internal/sandbox/exec.go:35`). Linux additionally skips those protected mounts when absent (`:85`), permitting their creation through shell commands. Missing regressions: protected-file shell writes and initially absent guardrail directories; live tests cover pre-created `.git`/`.gravity` (`internal/sandbox/seatbelt_darwin_test.go:27`, `:67`).

- **medium — Repository configuration can remove trusted spending limits.** Negative budgets count as stricter (`internal/config/config.go:223`, `:231`), then CLI conversion changes them to zero/unlimited (`cmd/gty/runconfig.go:79`, `:89`). A repository value of `-1` can therefore defeat a positive trusted limit. Missing regression: resolve hostile numeric values through the actual budget consumer; current narrowing tests cover positive values and zero (`internal/config/config_test.go:157`).

- **medium — MCP cancellation leaves a competing reader.** Cancellation returns and unlocks the client while its `ReadBytes` goroutine remains active (`internal/mcp/client.go:116`, `:131`, `:137`). Reusing the client starts another reader on the same buffer, risking races and stolen responses. Missing regression: cancel a pending call, issue another, then deliver delayed responses under the race detector; existing tests cover ordinary replies and notifications (`internal/mcp/client_test.go:12`, `:36`).

- **medium — Completion accepts failed or fictitious verification.** `internal/runtime/loop.go:662` records verification without checking the tool result; `:169` accepts any command containing “test” or “build”. The existing success test explicitly uses `echo running tests` (`internal/runtime/e2e_test.go:300`). Missing regressions: unsuccessful verification and harmless keyword-containing commands must leave an edited run unverified.

### Why

My prioritization judgment, with high confidence, is that unintended access and approval bypasses outweigh coverage percentages. These paths cross boundaries directly, including deferred MCP dispatch without target authorization (`internal/runtime/executor.go:810`). This was static source/test review; I ran no tests or write-producing commands. Remediation must preserve PERF-1..7, including the nominal 15 ms/15 MiB version and 60 MiB binary limits (`scripts/perf-check.sh:24`, `:13`), without expanding into the excluded work.

### What would change my mind

Executable regression evidence demonstrating compensating enforcement on these exact paths would change the ranking. Once these boundary failures are closed, B becomes my first priority.

### Risk if this is wrong

Prioritizing A unnecessarily delays daily use and diverts effort from runtime reliability. Prioritizing it too narrowly could leave cancellation and false-completion defects affecting ordinary sessions.

### Better option (only if one exists)

none