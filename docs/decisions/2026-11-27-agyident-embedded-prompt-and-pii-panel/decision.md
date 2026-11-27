# Decision: How should Gravity handle internal/agyident's embedded Antigravity prompt and personal paths?

**Question:** Gravity's `internal/agyident/system_prompt.txt` (tracked in git) embeds Google's proprietary Antigravity system prompt verbatim along with 76 personal `/Users/lukerhodes/...` paths, while `subscription.drive_agy` (`MODEL-9`) is now the live-verified default subscription path and `README.md:45` states "Gravity ships no Google credential and no Google code" — how should Gravity handle `internal/agyident`?

## Context

`internal/agyident/` embeds `system_prompt.txt` (~75 KB) and `tools.json` via `//go:embed` (`internal/agyident/agyident.go:18-22`) for the opt-in wire-reconstruction subscription path (`subscription.drive_agy=false` + `subscription.present_as_agy=true`, `cmd/gty/subscription.go:202,217`). Today:
- `subscription.drive_agy` defaults to `true` (`internal/config/config.go:92`) and `subscription.present_as_agy` defaults to `false` (`internal/config/config.go:91`), and `MODEL-9` drive-agy (`agy` 1.5.18 over ACP) is live-verified across headless, TUI, ACP, review, and eval.
- `internal/agyident/system_prompt.txt` contains 76 occurrences of `/Users/lukerhodes/...` (personal home paths, local plugin paths, `dAIolog` workspace rules) plus Google's proprietary Antigravity system prompt text.
- `README.md:45` states: "Gravity ships no Google credential and no Google code — the present-as-agy identity and OAuth client credentials are read at runtime from the user's own installed agy".
- `docs/open-questions.md` `OWN-4` & `REL-1` flag shipping Google's proprietary assets/prompt vs runtime-only discovery as an open repo/legal risk.

## Constraints

- Owner, in conversation: *"i dont need a benchmark/evals for the harness yet. utilise /decision-panel to resolve any open questions. the ensure all remaining work is complete and all possible testing has been performed"* and *"trademark is not a concern for now"*.
- `README.md:45`: Gravity ships no Google credential and no Google code.
- `docs/prd.md:622-623` (`SEC-1`/`SEC-2`) and `docs/prd.md:640` (`ENG-4`): clean Apache-2.0 repo with no personal secrets/PII or proprietary third-party code embedded.
- `internal/config/config.go:91-92`: `subscription.drive_agy=true` is the default; `subscription.present_as_agy=false` is opt-in only.

## Options

- **A. Load wire-reconstruction identity from user-local files only (`~/.config/gravity/agy-ident/` or `GRAVITY_AGY_IDENT_DIR`); remove `system_prompt.txt` and `tools.json` from git and the binary:** Keep the opt-in `subscription.present_as_agy` code path working when a user supplies local capture files (failing closed with a clear AIP-193 error when absent), while removing Google's proprietary prompt/tools and all 76 `/Users/lukerhodes` paths from the repo and binary.
- **B. Remove `internal/agyident` and `subscription.present_as_agy` wire-reconstruction prompt/tools entirely:** Standardize the subscription backend on `MODEL-9` drive-agy (default) and Gravity's own prompt/tools (when `drive_agy=false`), deleting `internal/agyident` and `subscription.present_as_agy` while keeping `internal/agyauth` OAuth/quota/identity headers.
- **C. Keep `internal/agyident` embedded in git and the binary, scrubbing only the 76 personal `/Users/lukerhodes` / local-plugin / workspace lines:** Preserve zero-config `subscription.present_as_agy=true` parity while removing personal paths (accepting that Google's proprietary system prompt remains embedded and revising `README.md:45`).
- **D. Leave `internal/agyident/system_prompt.txt` and `tools.json` verbatim as-is.**

## Files to read

- `/Users/lukerhodes/Dev/gravity/internal/agyident/agyident.go`
- `/Users/lukerhodes/Dev/gravity/cmd/gty/subscription.go`
- `/Users/lukerhodes/Dev/gravity/internal/runtime/agyident_parity_test.go`
- `/Users/lukerhodes/Dev/gravity/README.md`
- `/Users/lukerhodes/Dev/gravity/docs/open-questions.md` (lines 11-24, 137-146)
- `/Users/lukerhodes/Dev/gravity/docs/wiring-status.md`
