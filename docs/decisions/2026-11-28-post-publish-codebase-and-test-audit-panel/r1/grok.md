I'll review Gravity at `b3f9143` read-only, starting with the required workflows and the two prior panel decisions so I don't re-report closed findings.

VERDICT: A
CONFIDENCE: high

### Ranking
A. Live `--backend=api-key --permission=auto` runs shell and file tools on this Mac and ships the output to Gemini, and the remaining holes are read-scope, secret-redaction, and repo-config trust bugs, with the dead `macos-14` runner in the same class.
B. Panels #7/#8 already closed the durability, MCP-cancel, and `StatePartial` fail-open bugs I re-checked. I did not find a later runtime or session defect that outranks secret egress.
C. Low `cmd/gty` coverage is real, but the entry-point bugs that still matter are repo settings overriding the user, which are trust-boundary bugs.
D. Replacing `macos-14` does not close the credential and repo-override holes the first live auto run will exercise.

### Why
In auto mode a full Seatbelt sandbox only sends a command to the reviewer when `CrossesSandbox` matches, and that list has `~/` and `$HOME` but not an absolute `/Users/...` path (`internal/runtime/reviewer.go:144-151`, `internal/runtime/reviewer.go:160-164`), while the profile still allows every read (`internal/sandbox/exec.go:28`) except SSH, AWS, gcloud, shell history, and keychains (`internal/sandbox/sandbox.go:103-113`). `cat /Users/<you>/.git-credentials` or `~/.gemini/mcp-oauth-tokens-v2.json` therefore runs unreviewed, and the redactor only masks `AIza`, `ya29.`, `GOCSPX-`, `sk-`, and bearer tokens (`internal/redact/redact.go:19-25`), so other secrets are wrapped into the model request (`internal/runtime/loop.go:761`). `view_file`, `edit`, and `write_to_file` decide WS-6 from the requested basename (`internal/runtime/executor.go:298`, `internal/runtime/executor.go:603`, `internal/runtime/executor.go:638`), whereas `grep_search` also checks the resolved name (`internal/runtime/executor.go:453`), so a benign symlink onto `.env` is shown and edited in the clear. `failover`, `tools.surface`, `tools.choice`, `model.retries`, and `subscription.drive_agy` are not sensitive (`internal/config/config.go:86-92`), and a repo `.gravity/settings.yaml` outranks the user file (`internal/config/config.go:214-218`, `internal/config/load.go:76-79`), which can seed a failover chain (`cmd/gty/failover.go:115-126`), force `tools.surface=full` (`cmd/gty/runconfig.go:46-48`), or set an unbounded retry count (`cmd/gty/runconfig.go:133-139`). `.github/workflows/ci.yml:20` and `.github/workflows/release.yml:20` still request `macos-14`, and the perf gate runs only on macOS (`.github/workflows/ci.yml:52-54`), so that fix belongs in this pass and does not justify starting live calls first.

### What would change my mind
A disposable Unix account with no credential files, no `--permission=auto`, and only this trusted repo (no foreign `.gravity/settings.yaml`) would make D reasonable. A verified first-turn history or double-charge bug would move B ahead of A.

### Risk if this is wrong
If the first live failure is actually a session or protocol bug, this delays the API run while boundaries are tightened and that bug is still there. If A is right and you start testing anyway, the first auto run can send home credentials or an unredacted `.env` to Gemini and let a cloned repo raise spend.

### Better option (only if one exists)
none
