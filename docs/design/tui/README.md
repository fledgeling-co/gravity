# Gravity TUI — composed mock

Twelve frames of the terminal UI (PRD §16), compiled from declarative specs in `specs/` by the
tui-design compiler (so the cell arithmetic is the tool's, not hand-drawn) and gated: **all twelve
pass `--gate --strict` with 0 findings** — no failing role-ladder, state-carrier or focus-channels
check, no overflow, no torn borders, and no colour/weight advisories. Open `gravity-tui.html` to see
them with colour; the compiled cell grids are in `frames/`. These are design frames — evidence about
the design, not about a running program. Regenerate with `python3 gen.py` then `python3 render.py`.

The layout follows the inline, borderless grammar shared by Claude Code, Codex and Grok's terminals
(studied from real screenshots in `refs/`): a flowing transcript on the ground, tool work shown as
`⏺`/`⎿` receipts, a live todo list, a status line for the running step, and a single bordered input
that carries its mode chip and model on the border rule. Palette: provisional dark, accent `#B4C5FF`,
which doubles as the focus colour; the real seed is chosen in M4 (TUI-2).

## State grid (surface × state)

A `✓` is a frame rendered for that cell; "within ideal" means the state is shown inside another
frame rather than as its own; `n/a` with a reason is a cell that does not apply.

| Surface | first-run/empty | loading | ideal | partial | error | done |
|---|---|---|---|---|---|---|
| Session view | ✓ `main-empty` | within ideal (`⏺ running … 12s` status line) | ✓ `main-ideal` (+ `main-ideal-80` floor) | ✓ `research` (background job) | ✓ `main-error` (refusal) | ✓ `main-done` |
| Command approval | n/a: only appears mid-task | n/a | ✓ `main-approval` | n/a | within `main-error` (refusal path) | n/a |
| Edit / diff | n/a | within ideal (edit collapsed) | ✓ `main-diff` (expanded) | n/a | n/a: syntax-gate error shown at the tool line | within ideal (`+18 −0`) |
| Command palette | ✓ (empty filter = full list) | n/a | ✓ `slash` | n/a | n/a | n/a |
| Deep research job | n/a | ✓ `research` (running) | within ideal (folds in on done) | ✓ `research` | n/a: ends in transcript | within transcript |
| `gty usage` | within (no api-key → setup hint) | n/a | ✓ `usage` | n/a | within (`◷ 0%` in `main-error`) | n/a: continuous |
| `gty auth list` | n/a: needs ≥1 account | n/a | ✓ `auth` | n/a | n/a | n/a |
| `gty doctor` | n/a | n/a | ✓ `doctor` | ✓ `doctor` (1 warn, 1 missing) | ✓ `doctor` (✗ row) | n/a |

Interactions shown: streaming (`main-ideal`), the four approval scopes (`main-approval`), expand/collapse
a tool call (`main-diff`), the `☒ ◐ ☐` todo list (every session frame), background-job hand-off
(`research`), account switch and failover (`auth`), and the slash palette (`slash`).

## Not yet drawn (honest list)

- A dedicated skeleton **loading** frame for `gty usage`/`auth` (shown instead as the running markers
  inside the session). - The **offline** and **disabled** conditional states. - `/rewind`, `/fork`,
  `/compact`, `/cost`, `/mode`, `/think` panels (the palette lists them; their own surfaces are not
  drawn). - The media tools (`/image`, `/tts`, `/video`, `/transcribe`). - Light theme (TUI-3 ships
  both; only dark is composed here). - `--screen-reader` linear mode (TUI-13).

## Fonts (TUI-16)

Documentation and screenshots use **Google Sans Code**, Google's open
fixed-width family made for Gemini and Android Studio. The terminal font is the
user's choice; Gravity does not depend on it and renders correctly in any
monospace font.
