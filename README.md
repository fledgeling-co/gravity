# Gravity (`gty`)

A fast, single-binary Go coding agent for Gemini models — combining an inline
Bubble Tea terminal UI, a scriptable headless runtime, an OS-sandboxed tool
executor, an ACP server, and native Gemini API subcommands in a ~10 MiB binary.

Full specification: **[`docs/prd.md`](docs/prd.md)** ·
Wiring & verification map: **[`docs/wiring-status.md`](docs/wiring-status.md)** ·
Privacy & data handling: **[`docs/privacy.md`](docs/privacy.md)** ·
Design decisions: `docs/decisions/` ·
Gated TUI mock: `docs/design/tui/gravity-tui.html`.

## Install & build

Requires Go 1.26+.

```bash
# Build a stripped local binary (~10 MiB)
go build -ldflags="-s -w" -o ~/.local/bin/gty ./cmd/gty
```

Signed, notarized, and stapled macOS `.dmg` builds are produced with
`scripts/make-macos-dmg.sh` and verified by `scripts/release-check.sh`
(`spctl --assess` + `xcrun stapler validate`, SPDX SBOM, SHA-256 checksums).

## Quick start

```bash
gty                                      # interactive inline TUI
gty --no-splash                          # start TUI immediately
gty -p "fix the bug and run go test ./..." --permission=auto
gty -p "..." --output-format=json        # single JSON summary (model, cost_usd, usage)
gty -p "..." --output-format=stream-json # newline-delimited CLI-6 event stream
gty --backend=api-key -p "..."           # explicit direct Gemini API run
gty acp --permission=auto                # stdio JSON-RPC 2.0 ACP server (editors / Harbor)
gty doctor                               # check sandbox, auth, MCP, terminal, agy (0 tokens)
gty help                                 # 6-section man-page help for all 26 command groups
```

Gemini API tools (requires a billing-enabled `api-key` account):

```bash
gty research "<question>" [--max] [--timeout=90m]   # Deep Research (prints id immediately; --status/--resume)
gty analyze <file> "<prompt>"                       # multimodal image/PDF/audio/video analysis
gty image "<prompt>" [--out=out.png]                # image generation
gty tts "<text>" --out=clip.wav                     # speech synthesis (via gemini-api CLI)
gty transcribe --input=clip.wav --out=clip.md       # audio transcription (via gemini-api CLI)
gty files list | delete <name>                      # Gemini Files API
```

## Authentication modes

1. **Subscription (`MODEL-9` default, `subscription.drive_agy=true`)** — drives
   your locally installed `agy` binary over ACP against your signed-in Google
   account while enforcing Gravity's permission gating, Unix-socket approvals,
   `ctrl+o` tool output inspection, `/rewind`, and `/resume`. Run
   `gty auth login --import-agy` or `gty auth login`.
2. **Direct Gemini API key (`--backend=api-key`)** — calls
   `generativelanguage.googleapis.com` directly using a key stored in the OS
   keychain (`dev.gravity.cli`) or `GEMINI_API_KEY`. Funds both the coding loop
   and the Gemini API tools (`docs/credits.md`).
3. **OpenAI-compatible gateway (`--backend=gateway`)** — routes through
   `AI_GATEWAY_URL` + `AI_GATEWAY_API_KEY` (`MODEL-10`).

Vertex AI (`OWN-7`) is deferred post-1.0 (`docs/decisions/2026-11-27-v1-remaining-open-questions.html`).

## What Gravity refuses to do

- **Never touches git unasked (`GIT-1..4`):** read-only git inspection is
  allowed; commits happen only when requested; force-push, hard reset, branch
  deletion, and rebase always require explicit approval (`POL-4`).
- **Never leaks secrets (`WS-6`, `SEC-1`, `SEC-2`, `CFG-5`):** secret-shaped
  values are refused in config files and redacted from `.env`/key files, tool
  outputs, session logs, diagnostic logs, and `gty doctor --bundle`.
- **Never runs model commands unconfined silently (`SBX-1..5`):** commands run
  in macOS Seatbelt or Linux `bubblewrap` by default (workspace-only writes,
  `.git`/`.gravity` read-only, `~/.ssh`/`~/.aws`/keychains unreadable, OS network
  off). Without a sandbox, commands fail closed unless `--host-is-sandboxed` or
  `--no-sandbox` is explicitly passed.
- **Never swaps backends silently (`AUTH-11`):** subscription refusals never
  silently cross onto a metered API key; failover follows only an explicit
  user-configured chain (`gty auth failover`).
- **Never phones home (`SEC-4`):** telemetry is off by default.

## Performance budgets (§19, empirically verified)

| Measure | Budget | Measured (macOS arm64) |
|---|---|---|
| `gty --version` (`PERF-1`) | ≤ 15 ms / ≤ 15 MiB peak RSS | **6.0 ms / 13.7 MiB** |
| Launch to first interactive frame (`PERF-2`) | ≤ 100 ms | **26.3 ms** |
| Idle TUI (`PERF-3`) | 1 proc, ≤ 40 MiB RSS | **1 proc, 17.5 MiB** |
| 100-turn active session (`PERF-4`) | ≤ 150 MiB RSS | **11.5 MiB heap** |
| Streaming keystroke latency (`PERF-6`) | ≤ 50 ms p95 | **0.67 ms p95** |
| Stripped binary size (`PERF-7`) | ≤ 60 MiB | **10 MiB** |

## Documentation

- [`docs/config.md`](docs/config.md) — settings precedence, named configurations, repo-narrows-user rules
- [`docs/credits.md`](docs/credits.md) — Google AI plan credits, API keys, and billing setup
- [`docs/errors.md`](docs/errors.md) — AIP-193 error reason catalogue
- [`docs/privacy.md`](docs/privacy.md) — what leaves the machine, local storage, and purge instructions
- [`docs/protocol.md`](docs/protocol.md) — `json`, `stream-json`, ACP, and hook wire schemas
- [`SECURITY.md`](SECURITY.md) & [`CONTRIBUTING.md`](CONTRIBUTING.md)

## Licence and non-affiliation

Gravity is licensed under the Apache License 2.0 (see `LICENSE`), copyright Luke
Rhodes. It is an independent, personal project. It is **not** affiliated with,
endorsed by, or sponsored by Google. "Gemini", "Antigravity", "Google" and
related marks belong to Google LLC; Gravity uses them only to describe
interoperation. Gravity ships no Google credential and no Google code.
