# Decision: how to wire Gravity's present-as-agy subscription backend given a ToS-banned account

The question: Given that Gravity's present-as-agy Cloud Code protocol is live-verified but the only agy account on the machine is ToS-banned for generation, how should the subscription backend be wired into the `gty` binary, and what defines PRD-complete for it?

## Context
Gravity (`gty`, ~/Dev/gravity) is a Go coding-agent harness for Gemini that authenticates by presenting as the Antigravity CLI (`agy`) to Google's Cloud Code Assist endpoint, on the owner's own subscription. On 2026-11-24 (owner-authorised) a live probe confirmed the protocol: `loadCodeAssist` and `fetchAvailableModels` return HTTP 200 (project `aicode-consumers`, tier `free-tier`, 42 models), the agy identity is accepted (no `UNSUPPORTED_CLIENT`), and the request/response shapes match the code. But `streamGenerateContent` returned HTTP 403 `TOS_VIOLATION` — the account whose token is in the keyring is disabled for a Terms-of-Service violation. A 403 (not 400) on a well-formed envelope means the protocol is correct and the ban is account-level. The owner's api-key was deleted on 18 Nov after a 401, so NO account on this machine can currently make a live generation. The binary today defaults to the api-key transport; the subscription pieces (token decode, bootstrap client, envelope) are built and fakes-tested but not selectable/default end-to-end.

## Options
- A. Subscription selectable, api-key stays default. `gty auth login --import-agy` registers a subscription account; a `--backend subscription` flag or an active subscription account selects it. On a 403/UNSUPPORTED_CLIENT the run ends with the named reason and (interactively) AUTH-11's one-key offer of the next account/backend — never a silent swap. PRD-complete = protocol-verified + wired + fakes-tested; a live generation is owner-gated on a non-banned account.
- B. Subscription is the DEFAULT backend whenever an agy token exists, api-key only when no agy token is present. Same AUTH-11 refusal handling (interactive one-key offer, never silent, never auto-crossing to the metered api-key backend). Matches "present as agy on the owner's subscription" as the primary intent, but routes to the banned account first today, so every run 403s until the owner switches or appeals.
- C. Keep the subscription backend library-only: do not wire it into the binary at all until a non-banned agy account exists. Most conservative; the binary stays api-key-only and the subscription code ships unreachable.

## Constraints the answer must respect
- Never swap backend silently; never auto-fall back to a metered backend — crossing to money is always the user's explicit choice (AUTH-11, docs/prd.md line ~236; panel-decided 2026-11-23).
- Production code only: no stubs, mocks, or code that hides a failure; declare BLOCKED if the real thing cannot be built (CLAUDE.md guardrails).
- The owner's account choice (appeal the banned account vs use a different one) is the owner's, not this panel's — decide the harness wiring, assuming a non-banned account may or may not ever arrive.
- The 403 ban carries real risk to the owner's Google account; the wiring must not make repeated generation attempts on a known-banned account.

## Files to read (most important first)
- /Users/lukerhodes/Dev/gravity/docs/wiring-status.md
- /Users/lukerhodes/Dev/gravity/docs/prd.md  (§8.4 AUTH-1..17, especially AUTH-11)
- /Users/lukerhodes/Dev/gravity/internal/runtime/transport_build.go
- /Users/lukerhodes/Dev/gravity/internal/agyauth/bootstrap.go
- /Users/lukerhodes/Dev/gravity/cmd/gty/main.go
