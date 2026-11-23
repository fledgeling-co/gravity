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
