I'll review Gravity's code and tests at that commit, read-only, and ground the verdict in the files themselves.

The docs say the 1.0 wiring gaps are closed. Next I’ll look for real defects in the trust boundary and the agent loop, not coverage percentages.

VERDICT: A
CONFIDENCE: high

### Ranking
A. A cloned repo can spawn unsandboxed processes and loosen safety settings before any Seatbelt profile runs, which is the daily-use trust boundary.
B. Loop, session, and retry code I read is bounded and fail-closed on model errors; the live holes are permission and process spawn, not transcript integrity.
C. `cmd/gty` coverage is low, but the blocking entry-point bug is the repo MCP loader, which is a trust-boundary defect.
D. Material isolation defects are present, so shipping 0.1.0-rc1 as-is leaves them in the default path.

### Concrete findings (file:line)
- High. `cmd/gty/mcp_cmd.go:18-27` and `:46`, `internal/runtime/mcp.go:129-144`, `internal/mcp/client.go:87-89`. If `.gravity/mcp.json` exists it replaces `~/.config/gravity/mcp.json`. A cold stdio server is `exec.Command`'d at startup with `os.Environ()` and no sandbox wrap. No test mentions `mcpConfigPath` or a repo `mcp.json`. Missing: a test that a repo server is refused, prompted, or wrapped before spawn.
- High. `internal/runtime/permission.go:65-80` and `:89-91`. Names other than edit/write/`run_command`/Gemini tools, including `server__tool` and `mcp_invoke`, are `classRead` and `Allow` in plan mode. Missing: a plan-mode test that `mcp_invoke` and an MCP tool name are `Deny`.
- High. `internal/sandbox/network.go:73-85`, `internal/sandbox/sandbox_test.go:129-136`. `MCPScope` is never constructed and `MCPAllowed` is never called outside that test, so SBX-6 is only a boolean. Missing: a test that a stdio MCP child is `sandbox-exec`/`bwrap`-wrapped.
- High. `internal/config/config.go:69-93` and `:206-210`, `internal/config/load.go:76-79`, `cmd/gty/runconfig.go:23-32`. `permission.mode` and `sandbox.mode` are `Sensitive`; `policy.auto_reviewer`, `tools.web_search`, `tools.gemini_api`, and `agents.enabled` are not, so `.gravity/settings.yaml` can set the reviewer to `false` or turn those tools on. `TestRepoCannotLoosenSensitiveKeys` (`internal/config/config_test.go:125`) does not cover them.
- High. `internal/policy/destructive.go:16-19` and `:78-100`, `internal/runtime/reviewer.go:155-167`. `git -C dir push --force` and `git -C dir clean -fd` miss both the `\bgit\s+push` / `\bgit\s+clean` regex and the argv check (`args[0]` is `-C`). `CrossesSandbox` looks for the substring `git push`, which that form does not contain, so auto mode with the default `crossing` reviewer runs it. `TestWrapperAndFlagBypassesClosed` (`internal/policy/policy_test.go:171`) never uses a git global option. `internal/git/git.go:124-158` flags rebase, any push, and `--amend`, and has no non-test caller.
- Medium. `internal/plugins/store.go:129`. `filepath.Join(mk.Path, filepath.Clean(e.Source))` accepts `../`, so a marketplace manifest can point a plugin outside its root. Missing: an escape test.
- Medium. `internal/ext/runner.go:32-38`, `internal/ext/hookfile.go:83-85`. Hooks run with `exec.Command` and no sandbox; an absolute or bare `PATH` command is passed through. Missing: a test that a plugin hook cannot read `~/.ssh`.
- Medium. `internal/keyring/keyring.go:86-90` and `:109-111`, `internal/keyring/keyring_test.go:40-44`. `secQuote` escapes `\` and `"` but not a newline, so a newline in a secret breaks the `security -i` script. Linux `Get` maps every empty-stdout error to `ErrNotFound`. `TestSecQuote` only checks quotes and backslashes. `internal/sandbox/exec.go:119-120` returns `inProcessLandlock` and both `internal/runtime/executor.go:194` and `:661` discard it; `internal/runtime/loop.go:829-834` never sets `Availability.Partial`, so that path is dead rather than live on macOS.

### Why
The shell sandbox I read is real: `internal/sandbox/exec.go:23-49` denies network and credential reads, and `internal/sandbox/seatbelt_darwin_test.go:42-81` exercises write, `.git`, secret-read, and network escapes. The process that starts first does not use that profile. `cmd/gty/mcp_cmd.go:46` passes `os.Environ()` into `AssembleEnvironment`, and `internal/mcp/config.go:106-111` forwards that environment to the child. The same untrusted-repo rule is already stated for accounts and policy (`internal/config/load.go:67-69`, `cmd/gty/runsetup.go:129-131`) and is not applied to MCP spawn or to `policy.auto_reviewer`. I did not execute the suite; this session was read-only. I did not read every line of all 181 non-test files. Edit rewind and Gemini retry, from `internal/model/retry.go:85-101`, did not show a defect of this rank.

### What would change my mind
A caller I missed that refuses `.gravity/mcp.json` until the folder is trusted, or that wraps `DialStdio` in `sandbox.WrapCommand`, would drop this below the runtime class.

### Risk if this is wrong
Daily use only in repos you wrote would not hit the clone-time spawn, and holding rc1 for it delays a binary whose shell sandbox and tests already pass. The cost of being right and shipping anyway is an unsandboxed process with your environment the first time you open someone else's tree.

### Better option (only if one exists)
none
