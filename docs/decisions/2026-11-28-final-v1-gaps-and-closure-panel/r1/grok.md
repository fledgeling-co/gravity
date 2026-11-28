I'll read the listed Gravity sources in full and judge the remediation package from those files only.

The cited ranges check out. I'll read the rest of the executor and the ACP turn path so a line citation isn't just the brief's.

VERDICT: A
CONFIDENCE: high

### Ranking
A. Closes every confirmed runtime, CLI, ACP, session, proxy, HTTP-MCP, provenance, and doc hole, and turns the unimplemented `StatePartial` path into a refusal, while leaving Vertex, multimodal attachments, and Linux Landlock syscalls on their existing post-1.0 deferrals.
D. Fixes the flag, ACP/screen-reader, and crash-log bugs, and still ships a partial sandbox that runs the original argv, a proxy that can cut CONNECT short, HTTP MCP false successes, unwired provenance, and the TUI cleanup leaks.
B. Real Landlock and seccomp cannot be run or verified on the macOS arm64 host this rc is cut on, and the listed files are silent on `internal/git`.
C. `OWN-7` and `MM-1` are already deferred post-1.0, Vertex explicitly to protect the 15 MiB `PERF-1` ceiling, and no local GCP project exists to accept it.

### Additional gaps or caveats noticed (file:line)
- The brief's `client.go:222-235` is stdio `notify`/`ListTools`. The HTTP bug is `httpClient.rpc` at `internal/mcp/client.go:279-303`: no status check, no `r.ID` match against the id allocated at 280-283, and the `io.ReadAll` error is discarded at 295.
- `Events` returns `(nil, err)` on the first bad line (`internal/session/session.go:234-235`), and `countEvents` ignores that error (`242-243`), so `Open` resets `seq` from zero (`150`) and later appends reuse sequence numbers. `Append` never calls `Sync` (`209-212`). Go's `os.File.Write` without `Sync` is not power-fail durable (standard-library behaviour, high confidence).
- `pending` is process-global (`cmd/gty/tuirunner.go:257`), keyed only by path and tool name (`301-302`), and `diff` returns before `LoadAndDelete` on `res.IsError` (`307-308`). `mcpEnv.Close` runs only on the api-key return (`cmd/gty/main.go:361`); the blocked returns (`310`, `325`, `355`) and the drive-agy return (`317-318`) skip it. `tuiSession` from `cmd/gty/tuirunner.go:36` is never closed in that file.
- `BuildReviewPrompt`'s `hiddenBytes` is truncation past 4096 (`internal/runtime/reviewer.go:37-39`), and `ModelReviewer` discards it (`101`). `HiddenByteCount` is a different counter (`internal/untrusted/injection.go:70-80`), called only by the corpus checker (`102`). `Decide` still sets `CommandsAllowed: true` for `StatePartial` (`internal/sandbox/sandbox.go:59-60`) while `Sandboxed()` is true (`27`), so a wrap-site refusal alone still records a sandbox that did not run.
- Resume compares `filepath.Abs` strings (`internal/session/resume.go:22`, `50`, `65`). `filepath.Abs` does not evaluate symlinks (Go standard library, high confidence). `SaveHistory` is `os.WriteFile` (`107`), which truncates in place (same, high confidence). These files are silent on whether any detector sets `Availability.Partial` on this Mac.

### Why
Space-separated `--permission`, `--backend`, `--model`, `--output-format`, and `--attempts` miss the `=`-only arms in `cmd/gty/main.go:97-131` and fall through at `139-140`, while `--config` accepts both forms at `112-116`; `runACPTurn` drops the session id (`cmd/gty/more_cmds.go:208`) and `runScreenReader` builds a fresh loop per line with no history (`cmd/gty/main.go:908-932`). `session/prompt` overwrites `cancels` and the goroutine deletes by session id (`internal/acp/server.go:161-170`), and `Serve` returns on EOF without cancelling turns (`47-62`) under `context.Background()` (`cmd/gty/more_cmds.go:198`). `StatePartial` returns the original argv with `inProcessLandlock` true (`internal/sandbox/exec.go:130-131`) and both wrap sites drop that bool (`internal/runtime/executor.go:194`, `675`); the proxy allocates a `Transport` per forward and closes both tunnel ends (`internal/sandbox/proxy.go:115`, `159-160`); `httpClient.rpc` returns `r.Result` with no status or id check (`internal/mcp/client.go:294-303`). `responsePart` wraps output and does not report hidden bytes (`internal/runtime/loop.go:758-766`). `OWN-7` and `MM-1` stay deferred (`docs/open-questions.md:252-254`), and `docs/wiring-status.md:16` plus `111-123` still claim zero TUI orphans and a subscription path blocked on a ToS ban, which the drive-agy default at `cmd/gty/main.go:315-318` no longer matches.

### What would change my mind
A Linux host where `Availability.Partial` is the only way model commands run, with Landlock and seccomp actually testable there, would pull the syscall work up beside fail-closed. An explicit owner cut that TUI cleanup, the proxy, HTTP status, and provenance are post-1.0 would drop this to D.

### Risk if this is wrong
The extra work is fail-closed handling and provenance wiring this Mac does not exercise, so the rc waits on tests that do not change the daily Seatbelt path. Stopping at D instead would label 0.1.0-rc1 complete while a partial sandbox still runs host argv, the allowlist proxy can truncate a CONNECT stream, and an HTTP MCP error can surface as an empty success.

### Better option (only if one exists)
none
