# Decision: Resolving `PERF-1` peak RSS (23.4 MiB vs 15 MiB) against `TUI-5` Glamour

**Question:** `PERF-1` (`docs/prd.md:609`) specifies `gty --version` at ≤ 15 ms median and ≤ 15 MiB peak RSS, while `TUI-5` (`docs/prd.md:534`) specifies Bubble Tea, Lip Gloss, and Glamour; live profiling (`GODEBUG=inittrace=1` + `/usr/bin/time -l`) measured `gty --version` at 11.8 ms median (passing) and 23.4 MiB peak RSS because `glamour` runs `chroma/v2/lexers` (2.3 MiB, 8.0 ms), `chroma/v2/styles` (1.6 MiB, 3.0 ms), and `bluemonday` (0.8 MiB) at Go package `init()` time — how should Gravity resolve this spec conflict?

## Context
Measuring `gty --version` on the stripped macOS arm64 binary (`48dc0b1`, 17 MiB) gave 11.78 ms median latency (within the 15 ms budget) and 24,559,616 bytes (23.4 MiB) peak RSS, exceeding `PERF-1`'s 15 MiB (+10% = 16.5 MiB) budget. `internal/tui/markdown.go` is the ONLY file in the repository importing `github.com/charmbracelet/glamour`. `GODEBUG=inittrace=1` showed that `glamour` transitively registers ~250 `chroma/v2/lexers` and styles plus `bluemonday` HTML sanitization during package `init()`, before `main()` even runs `gty --version`. Meanwhile, `PERF-2` (launch to first frame) already measures 33.0 ms (budget 100 ms), `PERF-3` (idle TUI) measures 25.0 MiB / 1 proc (budget 40 MiB / 1 proc), and `PERF-7` (binary size) measures 17 MiB (budget 60 MiB).

## Constraints
- `PERF-1`: `gty --version` ≤ 15 ms median, ≤ 15 MiB peak RSS (`/Users/lukerhodes/Dev/gravity/docs/prd.md:609`, `/Users/lukerhodes/Dev/gravity/internal/perf/perf.go:15-16`).
- `PERF-9`: CI measures `PERF-1`, `PERF-3`, and `PERF-7` on every merge to `main` and fails on >10% regression (`/Users/lukerhodes/Dev/gravity/docs/prd.md:618`, `/Users/lukerhodes/Dev/gravity/scripts/perf-check.sh`).
- `TUI-5`: "Built on Bubble Tea, Lip Gloss and Glamour, the charmbracelet stack `agy` uses [L1], with one render loop." (`/Users/lukerhodes/Dev/gravity/docs/prd.md:534`, `/Users/lukerhodes/Dev/gravity/internal/tui/markdown.go:1-90`).
- `TUI-2` & `TUI-4`: Palette-derived styling for markdown, code blocks, and diffs; single Go binary, 1 process (`PERF-3`, `docs/decisions/2026-11-23-go-vs-rust.html`).
- All 40/40 interactive PTY TUI scenarios (`scripts/tui-shots/run.sh`) must continue passing.

## Options
- **A. Replace `glamour` in `internal/tui/markdown.go` with a direct lightweight `goldmark` + `lipgloss` markdown renderer (removing `glamour`, `chroma/v2`, and `bluemonday`):** Eliminates the 11 ms / ~10+ MiB `init()` overhead so `gty --version` genuinely passes `PERF-1` ≤ 15 ms AND ≤ 15 MiB RSS in `scripts/perf-check.sh`, cuts stripped binary size from ~17 MiB to ~9 MiB, and keeps rich palette-styled headings, lists, links, inline code, tables, and fenced code blocks — while deviating from `TUI-5`'s literal mention of Glamour (no per-token Chroma highlighting inside markdown fences; edit diffs keep their own styling).
- **B. Keep `glamour` (`TUI-5`) and revise `PERF-1` peak RSS budget to ≤ 25 MiB (keeping ≤ 15 ms median) and enforce it in `scripts/perf-check.sh`:** Preserves literal `TUI-5` Glamour compliance and full Chroma syntax highlighting inside markdown fences, recording an ADR revising `PERF-1` RSS from 15 MiB to 25 MiB based on the measured Go+Glamour floor.
- **C. Split `gty` into a tiny CLI launcher binary + a separate `gty-tui` binary:** Meets `PERF-1` ≤ 15 MiB on `--version` while keeping Glamour, at the cost of shipping two binaries and complicating packaging, `PERF-3`, and single-binary distribution.
- **D. Keep `glamour` and leave `PERF-1` peak RSS unmeasured in `scripts/perf-check.sh`:** Avoids editing either code or PRD budget, leaving `PERF-1` RSS unenforced.

## Files to read
- `/Users/lukerhodes/Dev/gravity/internal/tui/markdown.go`
- `/Users/lukerhodes/Dev/gravity/internal/perf/perf.go`
- `/Users/lukerhodes/Dev/gravity/scripts/perf-check.sh`
- `/Users/lukerhodes/Dev/gravity/go.mod`
- `/Users/lukerhodes/Dev/gravity/docs/prd.md` (TUI-5 line 534, §19 lines 603-619)
