VERDICT: A
CONFIDENCE: high

### Ranking
- A: Preserves determinism, avoids inheriting `agy`’s headless silent-failure bug (E4), surfaces all auth/ToS signals immediately (E6, E7), and minimizes maintenance burden for a solo developer (E8).
- C: Correctly protects headless determinism and ToS signals (E7, E8), but auto-falling back to `agy`-over-ACP for expired tokens or mechanical failures adds branching complexity and risks degraded execution (E4) when a simple re-login or retry prompt would suffice.
- B: Masks critical ToS/identity refusal signals (E7), breaks headless determinism (E8), and exposes runs to `agy`’s silent command-denial flaws (E4).

### Why
Gravity exists specifically to eliminate `agy`'s silent failures, whereas `agy`-over-ACP carries known headless weaknesses where command permissions are auto-denied with empty returns (E4, E6). Automatically switching engines mid-run changes tool-execution semantics and undermines the determinism and low maintenance burden required by a solo developer (E8). Because refusals already have distinct, named causes (E2), halting immediately with an explicit error and actionable remediation (e.g., re-login, update `agy`, or pass a flag for MODEL-9 or a metered backend) satisfies the core mandate of stated outcomes without surprise spend (E5, E6). Even for transient or expired-token errors in interactive mode (Option C), swapping the underlying transport to an ACP subprocess is the wrong mechanism for a credential refresh problem and risks masking degraded behavior (E2, E4). If the user is in an interactive session, presenting a fast, actionable failure (or an explicit one-key confirmation prompt to switch to `agy`-over-ACP or re-authenticate) keeps the developer in control without hidden state transitions (E7, E8).

### Interactive vs headless
In headless/eval mode, any refusal must immediately terminate with a non-zero exit status and the exact named reason (E2, E6) so runs remain 100% deterministic and never silently degrade into `agy`'s command-denial mode (E4, E8). In interactive mode, Gravity should still refuse to auto-fallback silently, though it may follow the stated error with an interactive prompt offering one-key recovery actions (such as triggering re-login or explicitly switching the session to `agy`-over-ACP) so the developer does not stall (E8).

### The ToS-signal concern
Yes, automatic fallback risks hiding that Google's endpoint is rejecting Gravity's client presentation or tightening enforcement, which could leave the owner unaware that the primary path is dying or their account is at risk (E1, E7). Option A directly addresses this by treating every refusal as a first-class, visible stop with the exact reason code (E2, E6), ensuring `UNSUPPORTED_CLIENT` or bootstrap refusals are seen immediately.

### What would change my mind
If `agy`-over-ACP (E3) were proven completely free of `agy`'s headless command-permission failures (E4) and required zero extra maintenance overhead (E8), I would support Option C provided the fallback only triggered after an explicit interactive confirmation or a banner warning.

### Better option (only if one exists)
none

Assumptions:
- Included the global user-rule "Assumptions" footer at the end of the required output template rather than omitting it for strict template-only output.
- Interpreted Option A ("let the user choose the next backend") as permitting an interactive CLI error output to suggest exact copy-pasteable commands or an explicit prompt, rather than requiring a silent crash.
