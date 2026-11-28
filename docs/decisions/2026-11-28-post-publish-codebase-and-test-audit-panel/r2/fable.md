🫥 VERDICT: A
CONFIDENCE: medium

### Changed from round one
Did not vote in round one: this session holds no round-one verdict of mine, so this is a fresh read of the cited files.

### Why
The option A defects are silent and irreversible under live testing, and I confirmed three of them in the code.
- **Reviewer bypass:** `CrossesSandbox` matches `~/`, `$HOME`, `/etc/`, `/usr/` and `/Library/` but no absolute `/Users/...` path (`internal/runtime/reviewer.go:160-164`). `ShouldReviewAutoCommand` then runs the command unreviewed when sandboxed (`reviewer.go:148-151`), while the read-deny list covers only SSH, AWS, gcloud, shell history and keychains (`internal/sandbox/sandbox.go:103-113`).
- **Budget cap disabled by a repo file:** `validValue` accepts any non-negative float (`internal/config/config.go:166-171`) and `repoStricter` treats `0.5` as stricter than `50` (`config.go:244`). `int(num("budget.turns"))` then truncates it to `0` (`cmd/gty/runconfig.go:95-96`), which `Exceeded` reads as unlimited (`internal/loop/loop.go:54-57`).
- **Repo config outranks user config:** `failover`, `tools.surface`, `tools.choice`, `model.retries` and `subscription.drive_agy` carry no `Sensitive` flag (`config.go:86-92`), so the repo layer wins over the user layer (`config.go:214-218`).

The option B stream defects are also real: `DecodeSSE` drops `promptFeedback` and in-stream errors (`internal/model/transport.go:86-95`), and a no-call reply with any finish reason other than `MAX_TOKENS` ends as `done` or `done_unverified` (`internal/runtime/loop.go:364`, `400-403`). They fail visibly, though, and live Gemini testing is the activity that surfaces them, whereas a credential sent to Google or a lifted spend cap cannot be recalled and live testing will not show either one.

`macos-14` at `.github/workflows/ci.yml:20` also keeps the macOS-only perf gate (`ci.yml:51-53`) from running, so any fix lands without that check until option A's CI repair is done.

Confidence is medium for two reasons: I did not open `internal/sandbox/exec.go` to confirm the Seatbelt read allowance behind the `StateBwrap` branch, and I confirmed the basename-only secret check at `internal/runtime/executor.go:298` but not the edit and write sites at `603` and `638`.
