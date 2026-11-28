🫥 Security-boundary read is finished with four confirmed defects (repo-supplied MCP servers spawn unsandboxed, MCP tools bypass the permission gate, repo settings can switch off the auto-mode reviewer, `git -C … push --force` evades the destructive check); I'm waiting on the two forks covering runtime/protocol and CLI/TUI before ranking the options.

🫥 The runtime fork's top three findings check out against source (declined approvals leave unanswered function calls in saved history, compaction can orphan function responses, and a cancelled MCP call leaves a second reader on the same pipe); waiting on the CLI/TUI fork before writing the verdict.

🫥
VERDICT: A
CONFIDENCE: medium

### Ranking
- A — four of the five confirmed trust-boundary defects reach the default subscription path and can cause code execution or unapproved side effects, which cannot be undone.
- B — two confirmed history-pairing bugs break direct-API sessions in ordinary use, but the damage is a lost session, not an escaped boundary.
- C — the CLI/TUI defects I found fail safe (ignored flags fall back to `ask`); the serious `internal/plugins` ones are trust-boundary bugs that belong with A.
- D — ruled out by the findings below.

### Concrete findings (file:line)
- **high** — `cmd/gty/mcp_cmd.go:20-27,46`, `internal/runtime/mcp.go:129-143`, `internal/mcp/client.go:88`: a repo's `.gravity/mcp.json` replaces the user's MCP config, and its stdio commands are spawned at startup, unsandboxed, with full `os.Environ()` and no prompt. Repo policy is treated as untrusted two files away (`cmd/gty/runsetup.go:128-131`). Missing: any test of repo-layer MCP trust; no `*_test.go` references `mcpConfigPath`.
- **high** — `internal/runtime/permission.go:76-81`: every MCP tool, `mcp_invoke` and `delegate` classifies as read, so it is allowed in `ask` and `plan` modes. `mcp_invoke` also hides the real tool name from policy deny rules (`permission.go:124`, `internal/runtime/executor.go:802-810`). Missing: a `Gate` test using a `server__tool` name.
- **high** — `internal/agydrive/host.go:70-77`, `cmd/gty/acp_tools.go:74`: the auto-mode reviewer that the loop applies (`internal/runtime/loop.go:562`) does not exist on the default drive-agy path, although `docs/wiring-status.md:20` says it is wired. Missing: a `host_test.go` case for a boundary-crossing command in auto mode.
- **high** — `internal/config/config.go:79-93,206-210`: `policy.auto_reviewer`, `redact.env`, `tools.gemini_api` and `agents.enabled` are not `Sensitive`, so a cloned repo's `.gravity/settings.yaml` overrides the user's values (`cmd/gty/settings.go:35`, `cmd/gty/runsetup.go:106`). Missing: `config_test.go:125-157` covers only keys already marked sensitive.
- **high** — `internal/plugins/store.go:129`: a marketplace `source` containing `..` installs any directory on disk. Marketplaces are re-pulled at every start with the error discarded (`cmd/gty/mcp_cmd.go:39-43`), and their hooks run unsandboxed (`internal/ext/runner.go:38`). Missing: a traversal or auto-update case; `store_test.go:30` installs only an in-tree fixture.
- **high** — `internal/runtime/loop.go:287,357-361,594`, `cmd/gty/main.go:621-633`: declining an approval ends the run with an unanswered `functionCall` committed to history and saved to disk, so the next prompt and `/resume` resend it. Missing: an assertion on `l.History` after `NeedsApproval` (`e2e_test.go:418` checks only the outcome).
- **high** — `internal/runtime/compaction.go:75`, `internal/ctx/compact.go:27`: compaction splits by turn count, so the kept window can open on a `functionResponse` whose call was replaced by the snapshot. Missing: a call/response-interleaved fixture; `compaction_test.go:12` uses text-only turns.
- **medium** — `internal/policy/destructive.go:17-18,78-91`: `git -C . push --force` and `git -c a=b reset --hard` evade both the regex and the argv check. There is no rebase pattern at all (`destructive.go:12-28`), though `README.md:69-71` promises rebase needs approval. Missing: global-option and rebase cases in `policy_test.go`.

### Why
The default backend is drive-agy (`internal/config/config.go:91`), and on that path the repo-MCP spawn (`cmd/gty/main.go:231`), the missing reviewer (`internal/agydrive/host.go:70`), the repo-settable keys and the plugin traversal all apply. The two B bugs sit in the direct loop (`internal/runtime/loop.go:212`), which that path does not use as I read `cmd/gty/acp_tools.go:63-76`. The suite exercises these boundaries only on the trusted side: `internal/keyring/keyring_test.go:11-44` tests the in-memory fake and one quoting helper, while `keyring.go:75-76` passes a secret containing a newline straight into `security -i`. Docs already claim more than the code does (`internal/sandbox/network.go:10-11` says MCP servers run sandboxed; `MCPAllowed` at `network.go:85` has no caller). That Gemini rejects unpaired call/response turns is my own knowledge, medium-high confidence.

Provenance: I read the security packages myself; two delegated reads covered the B and C packages, and I re-read every line cited from them. No tests were run, because the task is read-only.

### What would change my mind
Evidence that the owner only runs `gty` in repos they wrote, with no MCP servers or marketplaces configured, and mainly on `--backend=api-key`; then the two history bugs hit first and B leads.

### Risk if this is wrong
The owner spends the first fix cycle on boundaries nobody attacks, while direct-API sessions keep dying after a declined approval or at the 128k compaction point.

### Better option (only if one exists)
Block rc1 on one seven-item list chosen by blast radius, not by package: the five high trust-boundary defects above plus the two history-pairing defects, each landing with the regression test named. Everything else, including the git-option bypass, the keyring newline and the CLI flag parsing, becomes a logged follow-up.
