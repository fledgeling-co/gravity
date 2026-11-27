# Privacy and Data Handling (PRIV-1)

This document states what leaves your machine when you run Gravity (`gty`), what
Gravity stores locally, and how to inspect or purge it.

## 1. What leaves the machine

Gravity sends data over the network **only** to the endpoints required by the
backend or tool you explicitly configured:

- **Direct Gemini API (`--backend=api-key`)** — sends your prompt, assembled
  system instructions, workspace files you or the model read (with secret values
  redacted by `WS-6` / `SEC-2`), and tool outputs to
  `generativelanguage.googleapis.com` using your own Gemini API key.
- **Subscription (`MODEL-9` default, `subscription.drive_agy=true`)** — drives
  your locally installed `agy` binary over stdio ACP so Google receives `agy`'s
  own requests under your signed-in Google account. Gravity's own gated tools
  run locally via `gty __acp-tools` and apply `WS-6` redaction before returning
  outputs to the session.
- **Gateway (`--backend=gateway`)** — sends chat-completions payloads to the
  `AI_GATEWAY_URL` you explicitly configure.
- **Gemini API subcommands & opt-in tools (`gty research`, `analyze`, `image`,
  `files`, `agent`, `tts`, `music`, `video`, `transcribe`)** — send only the
  arguments/files you invoke them with to `generativelanguage.googleapis.com`
  (or via the `gemini-api` CLI with ambient credentials scrubbed per `GAPI-1a`).
  In-loop model access to these tools is **off by default**
  (`tools.gemini_api=false`).
- **Configured MCP servers (`EXT-1`)** — receive only tool invocations routed to
  the servers you configured in `~/.config/gravity/mcp.json` or `.mcp.json`.
- **Telemetry (`SEC-4`)** — **off by default** (`telemetry=false`). Gravity
  never phones home to a Gravity-operated server. OpenTelemetry traces/metrics
  are exported only when explicitly enabled and pointed at a user-configured
  endpoint.

## 2. Redaction and local boundaries

- **Credentials (`SEC-1`, `AUTH-7`)** — API keys and OAuth tokens are stored in
  your OS keychain under service `dev.gravity.cli` (or read from environment
  variables). Gravity refuses to write secret-shaped values into config files
  (`CFG-5`).
- **Secret file redaction (`WS-6`, `SEC-2`)** — `.env`, key files, and matched
  secret values are redacted in-process before reaching the model, the session
  log, diagnostic logs, or `gty doctor --bundle`.
- **OS sandbox (`SBX-1..5`)** — model-issued shell commands run inside macOS
  Seatbelt (`sandbox-exec`) or Linux `bubblewrap` with writes confined to the
  workspace + temp dir, `.git`/`.gravity` read-only, `~/.ssh`, `~/.aws`,
  `~/.config/gcloud`, shell histories, and OS keychains denied for read, and
  outbound OS network denied by default.

## 3. What is stored locally

| Path | Mode | Contents |
|---|---|---|
| `~/.config/gravity/configurations/*.yaml` | `0600` | Named settings profiles (no secrets) |
| `~/.config/gravity/accounts.json` | `0600` | Account IDs, modes, failover chain, spend ceilings, keychain references (no secrets) |
| `~/.config/gravity/mcp.json` | `0600` | User MCP server definitions |
| `~/.local/state/gravity/sessions/<id>/` | `0700`/`0600` | Redacted session event logs (`events.jsonl`), metadata, and resume history |
| `~/.local/state/gravity/log/` | `0700`/`0600` | Redacted structured JSON diagnostic logs (`LOG-1`/`LOG-2`) |
| `~/.local/state/gravity/evals/runs.jsonl` | `0600` | Local `gty eval` run records |
| OS Keychain (`dev.gravity.cli`) | Keychain ACL | Gemini API key and imported/logged-in OAuth tokens |

## 4. How to inspect or purge local data

- Inspect diagnostic bundle contents before sharing: `gty doctor --bundle`
  writes a `0600` redacted `.tar.gz` and prints every included file.
- Purge session history and logs: `rm -rf ~/.local/state/gravity`
- Purge configuration (non-secret): `rm -rf ~/.config/gravity`
- Remove keychain credentials on macOS:
  `security delete-generic-password -s dev.gravity.cli`
