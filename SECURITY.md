# Security policy

Gravity is a coding agent that runs model-issued shell commands and edits files.
Its defences are code, not documentation: a sandbox on by default (fail-closed),
a deterministic destructive-command classifier, secret-file redaction, and
untrusted-content framing. See `docs/prd.md` §12, §20 and the `internal/policy`,
`internal/sandbox`, `internal/workspace` and `internal/untrusted` packages.

## Reporting a vulnerability

Report privately to the maintainer rather than opening a public issue. Include
the version (`gty version`), the reproduction, and the impact. You will get an
acknowledgement within a few days.

## Scope

In scope: sandbox escape, the destructive-command or read-only classifier being
bypassed, secret values reaching model context or the logs, prompt-injection
breakout of the framing tags, and credential handling. The present-as-`agy`
subscription path is interoperation with the owner's own account (`docs/prd.md`
§8.5); its terms-of-service risk is documented, not a vulnerability.
