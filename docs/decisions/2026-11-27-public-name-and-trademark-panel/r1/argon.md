VERDICT: C
CONFIDENCE: high

### Ranking
- C: Zero trademark exposure while local-only, avoids speculative double-churn across a completed local codebase and the `TUI-19` splash animation, and hard-gates any public push on a Class 9/42 search and fallback rename.
- B: Removes Antigravity/Gravity friction before any public commit history or external users exist, but forces premature codebase churn before the owner chooses and clears a replacement brand or commits to a public release date.
- D: Leaves the `gty` binary (still echoing `agy`) disconnected from the outward repo title and either leaves `gravity` paths, error domain, and splash branding exposed or creates an incoherent user experience.
- A: Shipping publicly as "Gravity" (`gty`) with Gemini brand colours in the exact category of Google's "Antigravity" (`agy`) invites a forced post-launch rename that a README disclaimer will not cure.

### Why
The repository is not yet public and all buildable 1.0 wiring is already complete ([docs/wiring-status.md:62](docs/wiring-status.md#L62)), while public release remains gated on external owner actions—billing-enabled API evaluations, release signing, and the trademark review itself ([docs/wiring-status.md:64-69](docs/wiring-status.md#L64-L69), [docs/wiring-status.md:147](docs/wiring-status.md#L147))—matching the gate already documented for M6 ([docs/prd.md:649](docs/prd.md#L649), [docs/prd.md:670](docs/prd.md#L670), [README.md:47-48](README.md#L47-L48)). Shipping publicly as "Gravity" (`gty`) without clearance (Option A) is unsound: [own knowledge, high confidence] under trademark likelihood-of-confusion analysis, an arbitrary root-word play ("Gravity"/"gty") on a direct competitor's mark ("Antigravity"/"agy") for an identical Go Gemini CLI ([docs/prd.md:5](docs/prd.md#L5), [docs/prd.md:30](docs/prd.md#L30), [docs/prd.md:72](docs/prd.md#L72)) is not cured by a README non-affiliation notice ([README.md:41-48](README.md#L41-L48)). That friction is amplified because TUI-2 retired §22's "not a Google brand colour" mitigation to adopt Gemini dark-mode blue `#8AB4F8` ([docs/prd.md:528](docs/prd.md#L528), contradicting [docs/prd.md:649](docs/prd.md#L649)), the repo includes `present_as_agy` code where a tested account already hit `403 TOS_VIOLATION` ([docs/prd.md:205-230](docs/prd.md#L205-L230), [docs/wiring-status.md:87-91](docs/wiring-status.md#L87-L91)), and Google engineers are a target audience ([docs/prd.md:44](docs/prd.md#L44), [docs/prd.md:66](docs/prd.md#L66)). Conversely, renaming now (Option B) across `cmd/gty`, `~/.config/gravity/`, `~/.local/state/gravity/`, AIP-193 error domain `gravity`, and the bespoke `gravity` launch animation ([docs/prd.md:482](docs/prd.md#L482), [docs/prd.md:486](docs/prd.md#L486), [docs/prd.md:548](docs/prd.md#L548), [docs/prd.md:560](docs/prd.md#L560), [README.md:16-18](README.md#L16-L18)) risks double-churn because the files are silent on any release timeline, shortlisted fallback name, or prior Nice Class 9/42 search ([own knowledge, high confidence] local private use creates no trademark infringement liability, and "Gravity" also faces third-party software-mark collisions in Class 9/42 [own knowledge, medium-high confidence]). Option C preserves the intact local build and 40/40 PTY test suite ([docs/wiring-status.md:18](docs/wiring-status.md#L18)) at zero legal risk today while blocking any public push or Homebrew release ([docs/prd.md:641](docs/prd.md#L641)) until a Class 9/42 search clears or triggers a single clean rename.

### What would change my mind
If the owner already has a Class 9/42-cleared replacement name chosen and plans to publish publicly as soon as M6 evaluations complete, I would switch to B to finish the rename in one pass now. Conversely, if trademark counsel formally cleared "Gravity" (`gty`) in Class 9/42 against Google's "Antigravity" and existing software marks—and §22's brand-colour guardrail were reconciled with TUI-2—Option A would become viable.

### Risk if this is wrong
Deferring the rename to a pre-publication gate could tempt the owner to waive the gate under launch momentum and ship publicly as "Gravity", or add minor extra refactor work to update M6 benchmark reports, screenshots, and release packaging created before the rename. If the repository remains private for personal use, however, Option C carries no cost.

### Better option (only if one exists)
none

Assumptions:
1. Assumed the owner has not yet selected or trademark-searched a replacement name (the read files are silent on both).
2. Assumed the repository will not be pushed publicly before the other M6 owner-gated items (billing-enabled API evaluations and macOS `.dmg` signing) are completed.
3. Assumed the pre-publication gate in Option C will be treated as a hard blocker (presuming a rename unless cleared) rather than bypassed at release time.
4. Assumed preserving `TUI-19`'s `gravity` launch animation and local config/session paths has real value while the tool is used privately.
