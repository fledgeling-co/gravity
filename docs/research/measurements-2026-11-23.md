## Excerpt M — measurements taken on the owner's machine, 23 Nov 2026 (macOS 27, Apple silicon)

M1. Startup, `<binary> --version`, 7 runs, median of runs 2-7 (Python `os.wait4` timing and `ru_maxrss`):
| harness (language) | binary size | startup | peak RSS |
|---|---|---|---|
| codex 0.169.1 (Rust) | 268 MB | 11 ms | 19.2 MB |
| grok 1.0.89 (Rust) | 182 MB | 11 ms | 20.4 MB |
| agy 1.5.14 (Go) | 219 MB | 59 ms | 123.5 MB |
| claude 2.1.330 (TypeScript, native build) | 347 MB | 13 ms | 26.1 MB |
| cursor-agent 2026.10.01 (TypeScript, shell launcher) | n/a | 240 ms | 187.3 MB |

M2. Idle interactive TUI, launched in a pseudo-terminal, no prompt sent (no model call), process-tree RSS sampled 6-10 s after launch:
| harness | process-tree RSS | processes | breakdown |
|---|---|---|---|
| agy (Go) | 2,652 MB | 23 | agy itself 341 MB; the other 22 are MCP servers from the owner's agy config, each spawned eagerly at startup as its own Node/npx process (chrome-devtools-mcp 153 MB, media-gen-pro 127 MB, yt-transcript 127 MB, mcp-remote 122 MB, dossier 97 MB, ref-tools 96 MB, ...) |
| codex (Rust) | 516 MB | 7 | codex TUI 148 MB; `codex app-server --listen` 275 MB; `codex app-server daemon` 72 MB; git processes fetching a plugin marketplace ~30 MB |
| grok (Rust) | 268 MB | 2 | not broken down |
| claude (TypeScript native) | 247 MB | 1 | MCP reached through one HTTP router, so no per-server child processes |
Interpretation limit: configuration (which MCP servers each tool is set up to start) differs per tool, so M2 measures each harness as the owner actually runs it, not language overhead in isolation. The harness-core numbers (agy 341 MB Go; codex 148+275+72 MB Rust; claude 247 MB TypeScript) are the closer like-for-like.

M3. The owner's private benchmark, diolog-swe-bench (full-stack TypeScript / Next.js / NestJS tasks, behavioural build+test grading; SQLite store with 49,554 run directories). Same-model, same-task paired comparison of harnesses on Gemini 4 Argon, 14-16 Oct 2026, host execution. agy = Google's Antigravity CLI; mini = mini-swe-agent (~100-line bash-only loop) reaching the model through the Vercel AI Gateway API. Per-task mean pass rate, averaged over shared tasks; ± is a 95% interval on the paired difference.
| effort | shared tasks | agy pass | mini pass | agy − mini | median seconds agy / mini | median tokens agy / mini |
|---|---|---|---|---|---|---|
| low | 48 | 93.8% | 91.7% | +2.1 pp ± 7.1 | 192 / 262 | 55k / 136k |
| medium | 20 | 65.0% | 85.0% | −20.0 pp ± 22.9 | 561 / 764 | 133k / 368k |
| high | 20 | 70.0% | 70.0% | 0.0 pp ± 14.2 | 824 / 440 | 182k / 193k |
Unmatched for effort, the same data reads agy 78.0% vs mini 85.3% (−7.3 pp ± 6.4) over 86 tasks, because 171 of agy's 319 Argon runs were at low effort; the effort-matched table supersedes it. Serving path also differs (agy's subscription backend vs the Vercel gateway API), so the comparison changes harness and route together.
Other same-model pairs in the store (mini vs the retired third-party "Zero 0.3" agent): gemini-3.5-flash mini 50.0% vs Zero 54.9% (105 tasks, −4.9 ± 7.6); gemini-3.1-pro mini 55.2% vs Zero 45.8% (83 tasks, +9.4 ± 9.8); glm-5.2 mini 85.2% vs Zero 75.6% (45 tasks, +9.6 ± 9.0); grok-4.5 mini 53.1% vs Zero 51.8% (99 tasks, +1.3 ± 8.0). The benchmark retired Zero from leaderboard runs.

M4. Context from the previous panel (same day): five lanes chose a greenfield Go harness 4-0 for a public, open-source agy replacement that should feel Google-built, mainly because agy itself is Go (go1.26 toolchain markers, charmbracelet TUI libraries) and Go is Google's house language for developer tooling. That panel did not have M1-M3.

M5. Go runtime baseline and agy's MCP configuration (measured after the panel, same day).
- A minimal Go 1.26.4 program (an `http.Client` and 9 goroutines, idle): 9.2 MB RSS; binary 4,992,178 bytes.
- fzf (a Go TUI, go1.25.4) idle in a pseudo-terminal holding 10,000 items: 8.0 MB RSS.
- gh 2.x (Go) `--version`, first run: 126 ms, 48.0 MB peak RSS.
- agy reads `~/.gemini/settings.json`, which lists 18 MCP servers directly (Ref, agy-plugins, ai-elements, chrome-devtools, docker-mcp, dossier, github, google-search, lifeline, linear, media-gen-pro, mobbin, namecheap, obscura, pocketsmith, router, sift, yt-transcript). It includes `router` and also servers the router already fronts; agy starts each stdio server eagerly at launch, several as an `npm exec` + `node` pair, which accounts for the 22 child processes in M2. Claude Code's user scope lists only `router`.
Conclusion recorded at the time: Go's own idle cost is about 9 MB; agy's 341 MB core and 2.3 GB of children are agy's contents and the owner's configuration, not the language.
