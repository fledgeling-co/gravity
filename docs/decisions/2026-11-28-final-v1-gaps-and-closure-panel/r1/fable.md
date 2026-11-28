VERDICT: A
CONFIDENCE: high

### Ranking
- A — closes every confirmed defect, including the fail-open sandbox tier, with work that can be verified on this host.
- B — adds a Linux Landlock+seccomp boundary nobody can run here; the rc1 artifact is darwin-arm64 only (`docs/wiring-status.md:72`).
- C — reopens OWN-7 and MM-1, deferred 3–1 on 27 Nov (`docs/open-questions.md:253-254`), with no GCP project to accept-test against.
- D — ships `StatePartial` running commands unsandboxed (`internal/sandbox/exec.go:130-131`, `internal/runtime/executor.go:675-676`) and contradicts "resolve all open issues/gaps".

### Additional gaps or caveats noticed (file:line)
- **Version is a `const`** (`cmd/gty/main.go:40`, hardcoded again at `internal/mcp/client.go:121`). From my own knowledge (high confidence), `-ldflags -X` cannot set a constant, so an rc1 build would print `0.0.0-dev`; the files are silent on the build script. Separately, a bare `version` anywhere in argv exits early (`main.go:77`), even as a subcommand positional.
- **Torn-tail repair must happen on writable open, not only on read.** `countEvents` discards the `Events` error (`internal/session/session.go:243`, `234-236`), so `seq` restarts at 0. The `O_APPEND` writer (`session.go:181`, `209`) then glues the next event onto the fragment and corrupts a second line.
- **Empty sessions shadow the resumable one.** The TUI creates a session at startup (`main.go:361` → `cmd/gty/tuirunner.go:36`) and headless runs create one too (`main.go:824`). Candidates rank by log mtime without checking `history.json` (`internal/session/resume.go:71-80`), so the offer silently disappears (`main.go:247`). This assumes `startSession` records the workdir, which is not in the files listed.
- **`/rewind` after `/compact` uses stale marks** (`main.go:602`, `717-720`): files roll back while the conversation is cut at the wrong point or not at all. Rewind also rewrites files as 0644, dropping an executable bit (`main.go:702`).
- **ACP and MCP protocol gaps beyond the listed ones** (spec claims from my own knowledge: MCP high confidence, ACP medium):
  - Cancellation returns a JSON-RPC error rather than `stopReason: "cancelled"` (`cmd/gty/more_cmds.go:267-270`, `internal/acp/server.go:185-187`).
  - `loadSession: true` is advertised with nothing replayed (`server.go:76`, `109-113`).
  - `DialHTTP` never initializes and sends no `Accept: text/event-stream`, session or auth header (`client.go:275-289`), so status and ID checks alone will not make a Streamable HTTP server work.
  - Stdio `readLoop` delivers a server-initiated request (id plus method, such as ping) as the reply to the pending call with the same id (`client.go:147-163`).

### Why
`WrapCommand` returns argv unchanged for `StatePartial` (`exec.go:130-131`) and both callers drop the flag (`executor.go:194`, `675`), so that tier runs model commands with no boundary under a comment saying it never does (`executor.go:676`); A refuses instead, which matches the fail-closed half of the SEC-Q2 decision (`docs/open-questions.md:204`). B's syscall code cannot be exercised on macOS arm64, and the Linux path already has a second unverified defect: `--unshare-net` (`exec.go:109`) cuts the sandbox off from a proxy listening on host loopback (`internal/sandbox/proxy.go:46`, `169`), despite the comment promising a bound socket (`exec.go:71-73`). C's Vertex work was deferred partly to protect PERF-1, which has 1.06 MiB of headroom (13.94 of 15 MiB, `wiring-status.md:149`; `open-questions.md:253`). The other A items are confirmed in the code:
- Space-separated flags fall into `rest` (`main.go:97-141`), which is ignored once `-p` is set (`main.go:179-199`), so `--permission plan` silently becomes the configured default.
- ACP and screen-reader build a fresh loop per prompt (`more_cmds.go:261`, `main.go:918`).
- Concurrent prompts overwrite and then delete each other's cancel (`server.go:163`, `169`).

The files are silent on `HiddenByteCount` callers, `Loop.responsePart` and `BuildReviewPrompt`, so I take the zero-caller claim as given.

### What would change my mind
A Linux host or CI runner with a Landlock-capable kernel where escape tests can run, plus intent to ship a Linux artifact in rc1, would move me to B. Evidence that a GCP project now exists would not move me to C without a re-measured PERF-1.

### Risk if this is wrong
Linux hosts without bubblewrap lose model command execution unless they pass `--no-sandbox` or `--host-is-sandboxed` (`main.go:117-120`). That is a usability cost on a platform rc1 does not ship, and the partial tier would still have to be built later.

### Better option (only if one exists)
None as a separate direction; the five gaps above belong inside A's scope. Two rules for the flag fix: consume a following value only for flags the global parser owns, so `--model x` still reaches subcommands (`main.go:105-107`), and exit `ExitUsage` on an unrecognised `--flag` beside `-p` instead of dropping it.
