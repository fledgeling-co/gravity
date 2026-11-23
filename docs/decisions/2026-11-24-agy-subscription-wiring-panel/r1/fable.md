VERDICT: N
CONFIDENCE: medium

### Ranking
- N: A's selection rule plus a persisted ToS latch, with the live-generation requirement reported BLOCKED rather than complete; it is the only option that meets all four constraints.
- A: the wiring is right, but nothing stops a second generation attempt on the banned account, and its completion definition contradicts the M1 exit criterion.
- C: safe for the account, but it leaves AUTH-1..11 unreachable in the binary and makes a later live verification impossible without another wiring pass.
- B: it sends every run to the known-banned account first, and it enables the path from token presence instead of the explicit opt-in the PRD requires.

### Why
The PRD makes subscription "Default for interactive work" (docs/prd.md:199) but also "never the default for a new user" and opt-in at `gty auth login` (docs/prd.md:229, docs/prd.md:650), and it selects by the active account (docs/prd.md:240). Selection by an explicitly imported active account therefore satisfies both, and B's token-presence default does not. Today no command constructs the subscription transport: both run paths call `BuildAPIKeyTransport` (cmd/gty/main.go:118, cmd/gty/main.go:177) and wiring-status says so (docs/wiring-status.md:96-99), so C leaves a must-level requirement set as dead code. A grep of non-test Go under `internal` and `cmd` finds `UNSUPPORTED_CLIENT` as a refusal reason (internal/account/refusal.go:13) and no `TOS_VIOLATION`, and AUTH-11's refusal list does not name it either (docs/prd.md:236), so A as written would 403 on every run against the banned account. M1's exit criterion is `gty -p` completing the development set "on both the `subscription` and `api-key` backends" (docs/prd.md:665), which "protocol-verified + wired + fakes-tested" does not meet; under the owner's rule that is BLOCKED on a non-banned account (docs/wiring-status.md:84-85), not complete. One wiring detail to fix regardless: `BuildSubscriptionTransport` sends the request without an `Authorization` header when the token function errors (internal/runtime/transport_build.go:136-139), which presents as agy unauthenticated instead of ending the run with `SUBSCRIPTION_AUTH_EXPIRED` (docs/prd.md:219).

### What would change my mind
Evidence that bootstrap calls (`loadCodeAssist`, `fetchAvailableModels`) on a banned account carry the same account risk as generation would push me to C until a clean account exists. An owner statement that M1's "completes on both backends" was never meant as a live gate would make plain A's completion definition acceptable.

### Risk if this is wrong
If the latch is over-cautious, the owner has to run one explicit clear command after a successful appeal, which costs one command. If the selection rule is wrong, the owner's daily driver stays on api-key until they run `gty auth switch`, which is visible and reversible.

### Better option (only if one exists)
N: wire as A (the active account's mode selects the backend, `--backend subscription` overrides for one run, no token-presence default), and add `TOS_VIOLATION` as a named refusal that persists a `tos_disabled` mark on that account record, so later runs end before any network call with the reason and the fix until the owner clears it with an explicit `gty auth login` or re-import; this refusal never triggers failover, ACP fallback or an api-key offer taken automatically. PRD-complete is then stated in two rows: "wired, protocol live-verified to bootstrap, fakes-tested, latch tested" as done, and "live generation on subscription (M1 exit, docs/prd.md:665)" as BLOCKED, owner-gated on a non-banned account.

The files are silent on whether bootstrap calls on a banned account add risk, on whether a `--backend` flag is already specified anywhere, and on how a ToS ban is lifted or detected as lifted. I did not read `docs/prd.md` in full: I read lines 205-279 and grepped the rest for auth, backend and ban terms.
