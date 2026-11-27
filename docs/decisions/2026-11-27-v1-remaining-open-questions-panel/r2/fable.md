🫥 VERDICT: E
CONFIDENCE: high

### Changed from round one
No. I have no round-one transcript in this session; the option label attributes E to me, and an independent re-read lands there. The new evidence below is the stdio lifecycle in `internal/runtime/mcp.go`, which no round-one quote cites. I did not open the executor's `tool_search` code or the theme files, so fact 4 is taken as given.

### Why
F's trigger almost never fires. Stdio servers are declared from a manifest cache, forked only on the first tool call and killed after 10 idle minutes (`internal/runtime/mcp.go:18-23,76-87,126-128`), and `stdioClient.rpc` reads stdout only inside a call (`internal/mcp/client.go:113-147`). A `list_changed` is therefore seen only when a later call reaches the same live process, a re-dial after idle-stop does not re-list (`mcp.go:63-64`), and the HTTP transport the PRD prefers (`docs/prd.md:436`) cannot receive one at all (`client.go:201-226`).

F would also make `Exec.MCP` and `Exec.MCPDeferred`, both assigned once at loop assembly (`internal/runtime/environment.go:104-109`), mutable mid-session, and at 20 tools or fewer there is no index to refresh (`mcp.go:215-218`).

The retrieval clause of `EXT-4` (`docs/prd.md:438`) stays unmet on most configurations under either option, so E should record it as deferred and name re-list-on-re-dial as the mechanism to build later.

B adds per-profile ceilings that `docs/prd.md:242` does not ask for, on a failover path never exercised live (`docs/wiring-status.md:71`), and D leaves ceilings dropped on save (`internal/account/persist.go:15-20`) and the stdio desync (`client.go:128-145`) unfixed.
