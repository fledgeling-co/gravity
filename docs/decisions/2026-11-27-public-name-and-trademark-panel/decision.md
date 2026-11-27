# Decision: Public name and trademark posture for Gravity (`gty`)

**Question:** Should the project keep the public name "Gravity" (`gty`), rename before any public release to avoid trademark friction with Google's "Antigravity" (`agy`), or keep "Gravity" locally while gating a final trademark search and possible rename on public release?

## Context
Gravity (`gty`) is an open-source (Apache-2.0) Go coding agent built to replace Google's `agy` (Antigravity) CLI for Gemini models. All 211 PRD requirements, 26 CLI groups, 22 TUI slash commands, and 40/40 interactive PTY TUI scenarios are implemented and live-verified locally on `agy` 1.5.18 (`48dc0b1`). The repository is currently local-only (unpushed). PRD §22 (Risks) and §24 Q8 flag trademark friction between "Gravity" and Google's "Antigravity" in the same software category (CLI coding agents for Gemini models), and `README.md` already carries an explicit non-affiliation notice (`ENG-4`).

## Constraints
- Apache-2.0 license with owner (Luke Rhodes) as copyright holder and explicit README non-affiliation notice (`/Users/lukerhodes/Dev/gravity/docs/prd.md:640`, `/Users/lukerhodes/Dev/gravity/README.md`).
- Never claim Google authorship in prompts or binary (`/Users/lukerhodes/Dev/gravity/docs/prd.md:129`, `/Users/lukerhodes/Dev/gravity/docs/prd.md:649`).
- TUI splash and docs are themed around the wordmark "gravity" (`/Users/lukerhodes/Dev/gravity/docs/prd.md:548`, `/Users/lukerhodes/Dev/gravity/internal/tui/splash/`).
- The repo is local-only today; nothing has been pushed publicly yet (owner, in conversation).
- The owner wants every open question settled by `/decision-panel` so the project can reach completion cleanly (owner, in conversation).

## Options
- **A. Keep "Gravity" (`gty`) permanently with the non-affiliation notice:** Ship publicly under "Gravity" (`gty`), relying on the ordinary English word, the `README.md` non-affiliation notice, and zero Google branding/logos.
- **B. Rename the project and CLI now before any public release:** Choose a distinct, non-conflicting name unrelated to "Antigravity" and rename the Go module, binary, config dir (`~/.config/gravity`), docs, and TUI wordmark while the repo is still private and cheap to rename.
- **C. Keep "Gravity" (`gty`) for local/internal use and gate the final trademark check + rename strictly on going public:** Do not churn the codebase today; record a pre-publication checklist item requiring a formal USPTO/EUIPO/IP Australia mark search (and a pre-picked fallback name) before pushing publicly or publishing a Homebrew tap.
- **D. Dual-brand (`gty` CLI command, distinct outward project/repo name at public release):** Keep the `gty` binary name for ergonomics and change only the outward project/repository title before making it public.

## Files to read
- `/Users/lukerhodes/Dev/gravity/docs/prd.md` (especially §22 Risks lines 645-659, §24 Open questions lines 672-686, and TUI-2/TUI-19 lines 528-548)
- `/Users/lukerhodes/Dev/gravity/README.md`
- `/Users/lukerhodes/Dev/gravity/docs/wiring-status.md`
