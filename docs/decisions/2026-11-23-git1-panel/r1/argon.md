VERDICT: A
CONFIDENCE: high

### Ranking
A: Aligns strictly with the owner's commit-on-ask rule (E4), first-party agent conventions (E1), and headless safety (E7) while leveraging existing file-snapshot undo (E3) without adding redundant git complexity.
C: Preserves a clean visible branch (E6), but unnecessarily replaces or duplicates an already working file+conversation snapshot mechanism (E3) with hidden git plumbing that still mutates `.git` in headless/non-git environments.
B: Violates the owner's standing preference against unrequested commits (E4) and risks index lock contention, surprise repo writes in headless runs (E7), and muddying uncommitted user work (E6).

### Why
Gravity already solves undo and `/rewind` by snapshotting edited files alongside conversation state (E3), making git-backed checkpointing redundant for recovery. Option A directly honors the owner's standing rule to commit or push only when asked (E4) and matches the established posture of first-party agents like Claude Code and agy (E1). Leaving the working tree uncommitted keeps `git diff` clean for reviewing the agent's changes against the user's baseline (E6). Furthermore, avoiding automatic git object or ref writes guarantees that headless and eval runs make zero surprise modifications to `.git` state (E7), while preserving isolated git worktrees strictly for subagent diff generation where already established (E5).

### Interactive vs headless / default vs opt-in
Both interactive and headless modes should default to Option A (never stage, commit, branch, or push unless explicitly instructed), with interactive mode offering `/commit` as an explicit user-triggered convenience and requiring interactive confirmation prompts for destructive or outward-facing git commands (E4). Headless mode should forbid destructive or outward-facing git operations unless an explicit CLI flag (e.g., `--allow-git-write`) or task prompt authorizes local commits, ensuring deterministic, surprise-free eval runs (E7).

### What would change my mind
If Gravity's file-based snapshot mechanism (E3) proved unable to scale to multi-file refactors or subagent worktree merges (E5) without high disk overhead or corruption, switching the internal storage engine of E3 to `git write-tree` under a private namespace (`refs/gravity/*`, Option C) would become justified.

### Better option (only if one exists)
none

### Assumptions
- Assumed E3's existing file-snapshot mechanism is already implemented or budgeted and performs adequately for local file restoration without needing git's content-addressable storage.
- Assumed Option A still permits read-only git inspection (`git status`, `git diff`, `git log`) and existing subagent isolated worktrees (E5), restricting only unrequested git state mutations on the user's repo.
- Assumed Gravity may sometimes run in directories that are not git repositories (or have dirty indices/locks), where relying on E3 file snapshots is more resilient than shadow git refs (Options B/C).
