VERDICT: A
CONFIDENCE: high

### Ranking
A: Preserves a completely clean `.git` directory and reuses Gravity's already-built edit/session snapshot undo (E3) without adding solo-maintainer git-plumbing complexity (E7).
C: Protects the visible branch and enforces confirmation gates (E4), but duplicates existing snapshot undo (E3) while still silently mutating `.git/objects` and `.git/refs`.
B: Shadow auto-commits adapt Aider's model (E2) at the cost of unrequested `.git` writes in headless/eval runs (E7), redundant undo machinery (E3), and weaker outward-action guardrails than C (E4).

### Why
Gravity already snapshots every edit and restores files plus conversation state together for `/rewind` (E3), so rebuilding undo on git shadow refs solves an already-solved problem for a solo developer (E7). Keeping git strictly opt-in matches `agy` and Claude Code (E1), honours the owner's standing rule to commit or push only when asked (E4), and leaves `git diff` and `git status` clean for human review (E6). Even shadow refs in C and B (adapting Aider's E2 model) silently write blobs, trees, and refs into `.git`, which violates headless/eval expectations of zero surprise writes to the user's repository (E7) and fails in non-git directories or on gitignored files. Under A, existing ephemeral subagent worktrees (E5) remain bounded to transient diff generation rather than persistent history, while any user-requested push, branch deletion, or force-push still hits an explicit confirmation gate (E4).

### Interactive vs headless / default vs opt-in
In interactive mode, Gravity defaults to zero unprompted git writes, offers `/commit` as an explicit convenience, and requires interactive confirmation before any user-requested outward or destructive git action such as push, force-push, or branch deletion (E4, E7). In headless or eval mode, Gravity rejects outward or destructive git actions outright and blocks even prompt-requested commits unless an explicit CLI flag (such as `--allow-git-commit`) is passed, guaranteeing deterministic runs with zero surprise writes to `.git` (E7).

### What would change my mind
If Gravity's native file snapshots (E3) caused severe disk or latency overhead on multi-hundred-file edits, or if users needed git-native diffing across checkpoints that E3 could not provide, git-backed snapshots (C) would earn their keep. Even then, the shadow object/ref store should live in Gravity's own app-data directory rather than inside the user's `.git` so repository state stays untouched (E7).

### Better option (only if one exists)
none

Assumptions:
- Appending this `Assumptions` section to satisfy the global reporting rule will not break downstream parsing of the required verdict template.
- Option A's "never touch git without an explicit ask" governs user-repo staging, commits, branches, and remotes while still allowing read-only git inspection and existing ephemeral subagent worktrees (E5).
- Option A remains subject to the mandatory E4 constraint requiring explicit user confirmation even when a prompt asks for push, force-push, or branch deletion.
