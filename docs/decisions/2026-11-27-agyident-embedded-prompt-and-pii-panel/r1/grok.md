I'll read the decision brief and the Gravity files that constrain how `internal/agyident` can be handled, then give a verdict.

VERDICT: A
CONFIDENCE: medium

### Ranking
A — The embed is what puts Google's prompt and the 76 home paths into git and every binary; `subscription.present_as_agy` is still a supported opt-in, so the payload belongs only in a user-supplied local capture that fails closed when missing.
B — Clears the repo too, but deletes `subscription.present_as_agy`, which the 2026-11-27 default flip turned off and left implemented.
C — Scrubbing the 76 paths leaves Google's prompt in an Apache-2.0 tree and breaks the byte-identical parity the embed exists for.
D — Ships the proprietary prompt and the personal paths in the tree and, through `//go:embed`, in the binary.

### Why
`internal/agyident/agyident.go:8-22` calls the embedded `system_prompt.txt` Google's proprietary content and compiles it, with `tools.json`, into the binary; that file contains 76 `/Users/lukerhodes` paths, so the opt-in would send this machine's plugin and workspace layout. `README.md:45-46` says Gravity ships no Google code and reads the present-as-agy identity at runtime, which the code does for version and changelist from the installed binary (`cmd/gty/subscription.go:43-60`), and `docs/prd.md:640` (ENG-4) makes the repo Apache-2.0 with Luke Rhodes as copyright holder — [own knowledge, high confidence] an Apache grant by a non-owner does not clear copyright in a verbatim third-party prompt. The live default is `subscription.drive_agy=true` and `subscription.present_as_agy=false` (`internal/config/config.go:91-92`); MODEL-9 on agy 1.5.18 is the verified subscription path (`docs/wiring-status.md:41-43`, `docs/agy-fidelity-2026-11-26.md:227-229`), and `cmd/gty/subscription.go:198-217` reads `agyident` only when that opt-in is on. The opt-in is still specified (`internal/config/config.go:91`, `docs/agy-fidelity-2026-11-26.md:47-49`), the capture is from agy 1.5.17 (`agyident.go:2`) against a 1.5.18 client, and `internal/runtime/agyident_parity_test.go:53-59` requires the prompt byte-for-byte, including "You are Antigravity", which also cuts against `docs/prd.md:129` (PROMPT-5); A keeps that mode only from a local capture. `docs/open-questions.md:20` (OWN-4) and `:141` (REL-1) stay open; this verdict does not close them, and `internal/agyauth` stays.

### What would change my mind
A recorded decision to delete `subscription.present_as_agy`, or a reconstruct test that cannot pass from a user-supplied capture, would flip this to B. The note that trademark is not a concern does not reach C or D: `agyident.go:8` already calls the text proprietary, and `docs/prd.md:129` is an authorship rule.

### Risk if this is wrong
If the mode should die, A leaves an impersonation path that still carries the account-ban risk in `docs/prd.md:650` for anyone who sets the flag and supplies a capture, and it costs a loader rather than a deletion. Removing the files from the tree does not purge history; these files are silent on a rewrite, so the blobs can remain in old commits until a separate destructive purge.

### Better option
none
