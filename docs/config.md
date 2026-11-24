# Configuration

Settings resolve in one precedence order (highest first): a command-line flag, an
environment variable (`GRAVITY_<UPPER_SNAKE>`), the repo file
`.gravity/settings.yaml`, the active user configuration
`~/.config/gravity/configurations/<active>.yaml`, then the built-in default
(CFG-1). `gty config get <key>` shows the resolved value and its layer.

Security-sensitive keys — `permission.mode`, `sandbox.mode`, `budget.*` — may be
made **stricter** by the repo layer but never looser, because the repo file ships
with an untrusted workspace (CFG-3). Secrets are never config values: a value
matching a secret shape is refused with the `gty auth` command to use instead
(CFG-5).

The schema (every key, its default, and its allowed values) is the registry in
`internal/config/config.go`; `gty config list` prints the full resolved set.

## Writing settings

| Command | Writes |
|---|---|
| `gty config set <key> <value>` | the active configuration's file |
| `gty --config <name> config set <key> <value>` | that configuration's file |
| `gty config set --repo <key> <value>` | `.gravity/settings.yaml` in the current directory |
| `gty config unset <key> [--repo]` | removes the key from that file, so the next layer applies |

A write is validated exactly as a read is: an unknown key, a value outside its
allowed set, or a secret is refused and nothing is written. A `--repo` write of a
sensitive key that does not tighten the current value is saved, and the command
says it has no effect.

## Named configurations (CFG-2)

`gty config configurations create <name>`, `activate <name>` and `list` (the
active one is marked `❯`). The first `gty config set` creates `default` when no
configuration exists. `--config <name>` selects a configuration for one command;
naming one that does not exist stops the command rather than running on other
settings. A configuration's `model:` line is `model.default`.

## Problems in a settings file

Gravity reads the files at start and names every value it refused — the file,
the key and the reason — before the command runs (CFG-4). A refused value takes
no effect; the rest of the file still applies.

## The sandbox setting (SBX-5)

`sandbox.mode` is `auto` (the best boundary this machine has), `bwrap` or
`partial` (require at least that boundary), `host` (an external boundary already
exists; recorded) or `none` (accept no boundary; recorded). `--host-is-sandboxed`
and `--no-sandbox` set it for one command. With `auto` and no boundary available,
model commands are refused with `SANDBOX_UNAVAILABLE` while read-only work goes
on; a command whose sandbox cannot be applied is refused, never run unconfined.
