VERDICT: N
CONFIDENCE: medium

### Ranking
N — Split the bundled decision: add Tree-sitter for EDIT-7 only, keep JSONL scan for SESS-4.
B — Delivers EDIT-7's value for every language, but also buys SQLite that a SHOULD does not justify.
C — Cheap and dep-free, but compiler-as-parser coverage is partial and unreliable (below).
A — Leaves a MUST unmet for every non-Go edit a general coding agent makes.

### Why
EDIT-7 is a MUST whose cited evidence is a 3-point SWE-agent cost for removing lint-on-edit ([docs/prd.md](/Users/lukerhodes/Dev/gravity/docs/prd.md:348)), yet only `.go`/`.json` checkers are registered ([internal/edit/syntax.go](/Users/lukerhodes/Dev/gravity/internal/edit/syntax.go:39)) and any other language silently returns `Checked:false` ([internal/edit/syntax.go](/Users/lukerhodes/Dev/gravity/internal/edit/syntax.go:64)), so A documents the gap rather than closing it. C looks attractive but its examples do not deliver a parse: `py_compile` writes `__pycache__` into the tree, `node --check` rejects ESM and cannot parse TypeScript/JSX, and compiler checkers for Rust/Java/C++ conflate unresolved imports with syntax errors, which defeats the gate's before/after logic because the pre-edit file already "fails" and a newly broken parse is never reported ([internal/edit/syntax.go](/Users/lukerhodes/Dev/gravity/internal/edit/syntax.go:70)). Tree-sitter is the only option that parses a file standalone, in-process, with no code execution and a uniform error location, and the codebase already designed the seam for it: "Tree-sitter grammar packs register here under a build tag" ([internal/edit/syntax.go](/Users/lukerhodes/Dev/gravity/internal/edit/syntax.go:25)), while EDIT-8's LSP path does not rescue A or C today because only `gopls` is auto-configured ([cmd/gty/envsnapshot.go](/Users/lukerhodes/Dev/gravity/cmd/gty/envsnapshot.go:33)). SESS-4 is the opposite case: it is a SHOULD and the PRD itself calls SQLite a rebuildable accelerator over the JSONL record ([docs/prd.md](/Users/lukerhodes/Dev/gravity/docs/prd.md:489)), so the current linear scan ([internal/session/fork.go](/Users/lukerhodes/Dev/gravity/internal/session/fork.go:57)) already delivers the requirement's value until measured search latency says otherwise. The CGo risk against the universal-macOS-plus-linux signed release ([docs/goals/requirements.tsv](/Users/lukerhodes/Dev/gravity/docs/goals/requirements.tsv:66)) is a one-time release-engineering cost, testable in a spike, whereas A's missing gate is a permanent capability loss on every non-Go edit.

### What would change my mind
Session telemetry showing real edits are overwhelmingly Go/JSON would downgrade EDIT-7 to A, and a failed timeboxed spike — pure-Go/WASM Tree-sitter immature and the CGo build breaking the universal signed release — would make C (parse-only invocations for the languages where they are faithful, e.g. Python/Ruby/shell) the fallback.

### Better option (only if one exists)
N: implement EDIT-7 with Tree-sitter behind the existing build-tag registry seam, evaluating a pure-Go WASM grammar runtime (e.g. wazero) first to preserve the CGO-free cross-compiled signed release, with the CGo binding on native CI runners as fallback. Keep JSONL search for SESS-4 and revisit SQLite only when measured log size or search latency demands an index.
