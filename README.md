# Gravity (`gty`)

A coding agent for Gemini models — a single self-contained Go binary with a
terminal UI and a headless runtime, built to replace Google's `agy` CLI for
Gemini work and to read as Google-grade engineering.

The full technical spec is **[`docs/prd.md`](docs/prd.md)**; the design decisions
are in `docs/decisions/`, the research in `docs/research/`, and the gated TUI mock
in `docs/design/tui/` (`gravity-tui.html`).

## Status

Early implementation. The first slice is the terminal UI shell:

- `internal/theme` — the working Gemini-derived palette (PRD TUI-2).
- `internal/tui/splash` — the one-off launch sequence (PRD TUI-19): the letters of
  `gravity` are pulled into the wordmark while particles fall into the centre of
  mass, cell-based and truecolor.
- `internal/tui/firstrun` — the static first-run screen (PRD main-empty).
- `internal/tui` + `cmd/gty` — the Bubble Tea application wiring them together.

The agent loop, the `generateContent` model/auth layer (present-as-`agy`), tools,
sandbox and eval harness are the next milestones (PRD §23).

## Build and run

```bash
go build -o gty ./cmd/gty
./gty                   # start the terminal UI (launch animation → first-run)
./gty --no-splash       # skip the animation
./gty splash            # play the launch animation in place (demo)
./gty splash --frame N  # print one frame (0..43)
```

Requires Go 1.26+. The launch animation needs a truecolor terminal
(`COLORTERM=truecolor`); under `NO_COLOR` it is skipped and `gty` opens on the
first-run screen.

## Licence and non-affiliation

Gravity is licensed under the Apache License 2.0 (see `LICENSE`), copyright Luke
Rhodes. It is an independent, personal project. It is **not** affiliated with,
endorsed by, or sponsored by Google. "Gemini", "Antigravity", "Google" and
related marks belong to Google LLC; Gravity uses them only to describe
interoperation. Gravity ships no Google credential and no Google code — the
present-as-`agy` identity and OAuth client credentials are read at runtime from
the user's own installed `agy` (`docs/prd.md` §8.5). A name/trademark review runs
before the repository goes public.
