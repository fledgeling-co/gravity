# CLAUDE.md

Guidance for coding agents working in the Gravity (`gty`) repository.

## Project overview

Gravity is an Apache-2.0 single-binary Go coding agent (`cmd/gty`, `internal/*`)
for Gemini models combining an inline Bubble Tea TUI, a headless runtime, an
OS-sandboxed tool executor (macOS Seatbelt / Linux `bubblewrap`), a stdio/HTTP
MCP client, an ACP server (`gty acp`), and native Gemini API subcommands.

See [README.md](README.md), [CONTRIBUTING.md](CONTRIBUTING.md),
[docs/prd.md](docs/prd.md), [docs/wiring-status.md](docs/wiring-status.md), and
[docs/privacy.md](docs/privacy.md) for full architecture and invariants.

## Build & verification

```bash
./scripts/gate.sh          # full canonical verification gate (gofmt, vet, staticcheck, -race, prd gates, docs, govulncheck, perf, tui-shots)
./scripts/gate.sh --quick  # fast check (skips govulncheck, perf-check, tui-shots)
go build ./...
go vet ./...
go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...
go test -race -count=1 -p 4 ./...
./scripts/prd-gate.sh
./scripts/prd-v2-gate.sh
./scripts/docs-check.sh
./scripts/perf-check.sh
./scripts/tui-shots/run.sh
```

Release binary & macOS DMG builds:

```bash
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=0.2.1" -o ~/.local/bin/gty ./cmd/gty
./scripts/make-macos-dmg.sh ~/.local/bin/gty dist/gravity-0.2.1-darwin-arm64.dmg
./scripts/release-check.sh dist
```

## Scrubbed `internal/agyident/` backup (local-only, gitignored)

The legacy `internal/agyident/` package (`system_prompt.txt`, `tools.json`,
`agyident.go`, `agyident_test.go`) was deleted per Decision Panel #5
([docs/decisions/2026-11-27-agyident-embedded-prompt-and-pii.html](docs/decisions/2026-11-27-agyident-embedded-prompt-and-pii.html))
and purged from git history via `git filter-repo --invert-paths --path internal/agyident`.
That captured `system_prompt.txt` came from a live local `agy` session and
contained private MCP server/skill inventories, personal filesystem paths, saved
memories, and Google's proprietary Antigravity system prompt.

- **Local backup location:** `.local/agyident-backup/` (`0700` dir, `0600`
  files), excluded from git by `/.local/` in `.gitignore`.
- **Rule:** Never commit `.local/agyident-backup/`, never re-add
  `internal/agyident/` or captured `agy` prompts/tool schemas to tracked files,
  and never embed personal home paths or private MCP/skill listings in `cmd/`,
  `internal/`, or shipped docs.
- **Supported subscription path:** `MODEL-9` (`subscription.drive_agy=true`),
  which drives the user's locally installed `agy` binary over ACP without
  shipping any Google code or credentials in Gravity.

## Core guardrails

- **No silent fallbacks or fail-open gates:** sandbox (`SBX-5`), MCP/hook
  sandboxing (`SBX-6`), policy/approval gating, and `POL-3` auto-mode review
  must fail closed.
- **No secrets or personal paths in repo/logs:** keep `cmd/`, `internal/`, and
  shipped docs free of personal home paths and credentials; every error reason
  must stay synchronized between `internal/errs/catalogue.go` and
  `docs/errors.md`.
- **Keep performance budgets green (`PERF-1..7`):** verify `scripts/perf-check.sh`
  and `TestPERF4`/`TestPERF5`/`TestPERF6` after runtime or TUI changes.
