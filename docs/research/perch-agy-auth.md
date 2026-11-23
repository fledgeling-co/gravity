# How Perch presents as agy and authenticates (read 23 Nov 2026)

Source: `~/Dev/perch/macos/Sources/RelayCore`, read at commit `772ac8a87`. Perch's Relay already impersonates the Antigravity CLI to Google's Cloud Code Assist endpoint and owns the Google OAuth token pair itself. Gravity reuses this design in Go. File and line references are to Perch; quoted fragments are short and verbatim.

## P1. The endpoint and what it gates on

Relay calls Google's Cloud Code Assist backend at `https://daily-cloudcode-pa.googleapis.com` (`AntigravityBootstrap.swift:105`), with `?alt=sse` on streaming calls ("`?alt=sse` is load-bearing and measured, not decoration"). The production host is `cloudcode-pa.googleapis.com` (both appear in the agy binary). The endpoint gates on the caller's exact product string: an honest `User-Agent` naming Relay returns `UNSUPPORTED_CLIENT`, and so does a CLI-shaped string that still names Relay (`AntigravityRequestIdentity.swift` header). To be served, the caller must look exactly like the Antigravity CLI.

## P2. The identity Relay declares

`User-Agent: antigravity/cli/<version> (aidev_client; os_type=<goos>; arch=<goarch>; cl=<changelist>; auth_method=<method>)` plus `content-type: application/json`; `Authorization` is set last by the transport so nothing can overwrite it (`AntigravityRequestIdentity.swift:93-103`). The shape comes from the binary's own format strings, not a copied sample: `strings` on `agy` carries `%s/%s (%s)`, `aidev_client`, `os_type=%s`, `cl=%d` and `auth_method=%s`. Fields:

- `version` — from `agy --version` on the detected binary, run once at bootstrap (about 40 ms) and cached for the process. `agy` is one ~176 MB Go binary with no versioned path or symlink, so the version is executed, not read (`AntigravityRequestIdentity.swift:144-175`). stdin, stdout and stderr all go to `/dev/null` or a bounded pipe, because `agy version` (the subcommand) opens a TTY and an unread stderr pipe fills at 64 KB and deadlocks the child.
- `cl=` — the binary's Blaze stamp, matched with `changelist ([0-9]{4,}) with baseline` (`AntigravityRequestIdentity.swift:139`). A guessed `cl` fails the gate, so it is read, not invented.
- `os_type` — Go's `GOOS` (`darwin`, `linux`): the backend expects what its own Go client sends.
- `arch` — Go's `GOARCH`; deliberately not the vocabulary Relay's Grok identity uses.
- `auth_method` — a classification string, from the agy binary's own set: `business`, `paygo`, `standard-tier`, `free-tier` (counts in the binary: business dominates). It is not a token.

## P3. OAuth login (installed-app, PKCE, loopback)

`AntigravityOAuthLogin.swift` runs Google's installed-app flow so Relay owns the token pair instead of reading the CLI's keyring item:

- Authorize at `https://accounts.google.com/o/oauth2/auth`, token at `https://oauth2.googleapis.com/token` (`:43-44`).
- Redirect `http://localhost:<port>/auth/callback`, a one-shot 127.0.0.1 listener on an OS-assigned port, loopback only, strict parse of `GET <path> HTTP/1.1` with a state check (`AntigravityOAuthCallback.swift`).
- Scopes: `https://www.googleapis.com/auth/cloud-platform`, `.../auth/userinfo.email`, `.../auth/userinfo.profile` (`:46-50`).
- PKCE: a code verifier and `state`; `grant_type=authorization_code` on exchange (`:149-153`).

## P4. Client id and secret come from the agy binary, never hard-coded

`SubscriptionOAuthClientSource.swift` scans the installed `agy` binary for the OAuth client credentials, because "a constant baked into Relay would go stale the moment either vendor rotated theirs — silently, as an `invalid_client`":

- Client id pattern: `[0-9]{6,}-[a-z0-9]{20,}\.apps\.googleusercontent\.com`.
- Client secret pattern: `GOCSPX-[A-Za-z0-9_-]{20,28}`.
- Anchored patterns, not byte offsets, so a rebuilt binary that moves them is still readable.
- The "secret" is the OAuth installed-app kind, which RFC 8252 §8.5 says is not confidential: it ships inside a binary every user has. It is still never logged.
- The scan cannot tell which id pairs with which secret, so all pairings are returned as candidates and tried in order; a wrong pair is one `invalid_client` and changes no state. Memoised per binary path and mtime, because the scan reads 176 MB.

## P5. Token storage and reusing the CLI's existing login

Relay stores the token pair in its own item, `dev.perch.account.<id>`, rather than the CLI's keyring item, "which is what stops the foreign-item Keychain prompt" (`AntigravityOAuthLogin.swift:1-6`). It can also read the CLI's own login to renew a seat imported from the CLI, but that read is bounded: at most one Antigravity keyring read in flight, awaited for a bounded time, and an unprompted read that never returns is a reported state, not a hang (`AntigravityUsageCredentialRefresh.swift`, PERCH-0782). Neither a keyring approval nor a CLI renewal is allowed to send an expired token.

## P6. agy's own credential storage (for cross-platform reuse)

`agy` stores its OAuth tokens through `zalando/go-keyring` (macOS Keychain, Linux Secret Service over dbus), with a "keyring marker file" fallback; `~/.gemini/google_accounts.json` holds `active` and `old` account ids, and `~/.gemini/mcp-oauth-tokens-v2.json` holds MCP tokens (0600). Relevant env vars in the binary: `AGY_ADC_AUTH`, `AGY_ACCOUNT`, `GEMINI_API_KEY`. So an existing agy login can be reused on Linux by reading the same keyring service, not only on macOS.

## What Gravity takes

The identity (P2), the installed-app OAuth flow (P3), the binary-scanned client credentials (P4), its own token storage with optional reuse of the CLI's login (P5, P6), and the endpoint (P1). Gravity presents as `agy` to be served and authenticates exactly as `agy` does, on the owner's own subscription. The terms-of-service risk this carries is recorded in the PRD (shared-backend bans were seen at the June 2026 cutover, Gemini report line 44).

## P7. Endpoints and envelope (read from Perch, 23 Nov 2026)

Base `https://cloudcode-pa.googleapis.com` (or the `daily-` host). Three `v1internal` RPCs:
- `v1internal:loadCodeAssist` — bootstrap; returns `cloudaicompanionProject` (the Cloud AI Companion project id the later calls carry) and `currentTier.id` (`AntigravityBootstrap.swift:107,235-244`). A missing project is `noProject`.
- `v1internal:fetchAvailableModels` — the gated model list; Perch refuses to spend a call on a model id not in it (`:108`, `AntigravityNativeTransport.swift:81-90`).
- `v1internal:streamGenerateContent?alt=sse` — generation; `?alt=sse` is required (`:115-116`).

The request is the generateContent-family body wrapped in an Antigravity envelope (`AntigravityRequestEnvelope.swift`): `sessionId`, `cascadeId`, `trajectoryId`, `modelInfo {modelEnum, maxOutputTokens}`, `epochMs`, and `labels` including `used_non_gemini_model`, `model_enum` and `request_id`. `Authorization: Bearer <token>` is set last; identity headers (P2) carry the agy `User-Agent`. The endpoint is NOT the Interactions API and is not in the Go SDK, so Gravity calls it raw.

`thinkingLevel` on this path maps `low`/`medium`/`high` to those strings and `xhigh` to the integer `100` (`AntigravityRequestEnvelope.swift:56-61`) — so the `xhigh` level agy lists [L6] is reachable on the subscription path, though the public Argon API page lists only three.
