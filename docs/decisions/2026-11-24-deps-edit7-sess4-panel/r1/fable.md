🫥 VERDICT: C
CONFIDENCE: medium

### Ranking
- **C** — the only option that delivers EDIT-7's value beyond Go and JSON without CGo; the registry already has the seam for it, and SESS-4 is a should whose value the scan already delivers.
- **A** — safe for the release, but a MUST stays unmet for every language except two while traceability records it as done.
- **B** — matches the spec's named tools, but pays in CGo or a large SQLite port for parse errors that C gets from toolchains and for an index over logs that a linear scan reads fine.

### Why
The gate is a no-op for any extension outside `.go` and `.json` (`internal/edit/syntax.go:39-42`, `:66-69`), so a general coding agent editing Python or TypeScript gets none of the lint-on-edit benefit the PRD cites as worth 3 SWE-agent points (`docs/prd.md:348`). `SyntaxChecker` is an interface with a registry where a later registration wins (`syntax.go:17-37`), so toolchain-backed checkers fit with no change to `CheckSyntax`. Shelling out to a per-language tool already has a precedent in the edit path: EDIT-8's LSP runs a configured server with `exec.CommandContext` under a timeout (`internal/edit/lsp.go:52-60`). SESS-4 is a should, and the PRD itself says the JSONL log is the record and the index is rebuildable from it (`docs/prd.md:489`); `Search` is a substring scan over one session's events (`internal/session/fork.go:60-72`), which is adequate until someone measures it being slow. Whichever option wins, `docs/traceability.md:65` should stop saying EDIT-7 is "done" without stating its two-language coverage, and `docs/open-questions.md:92` (what happens for a language with no grammar) needs the answer written down.

Three conditions on C that I would hold it to:
- **Parse without side effects.** Feed content on stdin to something like `python -c "import ast,sys; ast.parse(sys.stdin.read())"`; `py_compile` writes `__pycache__`.
- **Bound the cost.** `CheckSyntax` parses before and after (`syntax.go:70-71`), so each edit spawns two processes; use a short timeout and treat a timeout as unchecked.
- **Say when nothing was checked.** A missing toolchain should surface in the tool result as "not checked", and the binary should come from the same permission gate as `run_command`, because a repo-local venv or `node_modules/.bin` can control what runs.

I did not check how `cmd/gty sessions search` iterates across sessions, nor prototype any checker.

### What would change my mind
A measurement showing that toolchain absence leaves most real edits ungated, or that two spawns per edit add latency users notice, would move me to in-process parsing. A pure-Go or WASM Tree-sitter runtime that passes the notarized build without CGo would then beat B's CGo binding.

### Better option (only if one exists)
C plus one free addition: `mvdan.cc/sh/v3` is already a direct dependency (`go.mod`), so its parser can gate shell scripts in-process with no new dependency and no spawn. The Tree-sitter slot the registry comment reserves under a build tag (`syntax.go:25-27`) can stay open for REL-3's prototype (`docs/open-questions.md:143`) rather than being decided now.
