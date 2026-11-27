VERDICT: A
CONFIDENCE: medium

### Ranking
- A — the only listed option that can meet the §19 gate in one binary, but its RSS result is unmeasured and it costs per-token fence highlighting.
- B — cheap and reversible, but 25 MiB puts `gty --version` above the Codex 19 MB reference the budget was set against.
- C — breaks "one Go binary" (`docs/prd.md:5`) and doubles signing, notarization and release packaging (`docs/prd.md:626`, `docs/prd.md:641`).
- D — this is the present state, and it violates PERF-9 (`docs/prd.md:618`) and the release gate that every §19 budget is met (`docs/prd.md:601`).

### Why
1. PERF-1 traces to a product goal, "the lightest serious harness measured" (`docs/prd.md:42`), and to a release gate (`docs/prd.md:601`), while TUI-5 justifies Glamour only as "the charmbracelet stack `agy` uses" (`docs/prd.md:534`), and A keeps Bubble Tea and Lip Gloss.
2. B's 25 MiB sits above the Codex 19 MB reference in the PERF-1 row (`docs/prd.md:609`) and inside the 19–26 MB competitor band the Problem section cites (`docs/prd.md:33`), so it concedes the comparison.
3. A gives up less than it appears to: `paletteStyle` recolours text, headings, inline code and links but never `CodeBlock.Chroma` (`internal/tui/markdown.go:29-51`), so fenced code takes Glamour's stock dark token colours (my knowledge of glamour v0.10, medium confidence), which the one-scheme rule in TUI-4 already disallows (`docs/prd.md:530`). Chroma is only an indirect dependency (`go.mod:15`), so no first-party diff code uses it.
4. The supplied numbers do not prove A's RSS claim: the three `init()` allocations total 4.7 MiB, and reaching the 16.5 MiB CI ceiling needs 6.9 MiB off 23.4 MiB. The rest would have to come from binary shrink and embedded lexer pages no longer touched (my inference, low confidence); the files are silent.
5. Under any option, `scripts/perf-check.sh` does not measure PERF-1 today: it labels launch-to-first-frame "PERF-1" at 150 ms (`scripts/perf-check.sh:22`, `:83-85`) against PERF-2's 100 ms (`docs/prd.md:610`, `internal/perf/perf.go:17`), and line 20 runs `version` only to warm the cache. The unit also differs: MB in `docs/prd.md:609`, MiB in `internal/perf/perf.go:16`.

### What would change my mind
A build with `render` in `markdown.go` stubbed to plain text that still measures above 16.5 MiB on `gty --version`. Then A alone cannot meet PERF-1, and the budget has to be reset to a measured floor whether or not Glamour stays, which makes B the cheaper move.

### Risk if this is wrong
Luke spends days writing and then maintaining a markdown renderer alone (tables, nested lists, ANSI-aware wrapping), against a risk the PRD already rates high for one developer's bandwidth (`docs/prd.md:658`). He also puts the 40 PTY scenarios at risk, loses fence highlighting, and may still miss 15 MiB. Glamour has a single importer, so reverting is a one-file change.

### Better option (only if one exists)
A, plus fence highlighting through the `chroma/v2` core package alone, without `lexers` or `styles`: embed about eight lexer XML files (Go, Python, TypeScript, Bash, JSON, YAML and similar), build them on the first fence under `sync.Once`, and colour them with a `chroma.Style` derived from the TUI-2 palette. This keeps per-token highlighting, makes it palette-compliant and moves its cost off startup, but that core chroma has negligible `init()` cost is my knowledge at medium confidence and untested, so I rank it as an increment on A, not my verdict.
