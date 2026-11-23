VERDICT: A
CONFIDENCE: high

### Ranking
A — Uses proven snapshot undo (E3) while keeping the user's branch and history untouched unless asked (E1, E4, E6).
C — Git-backed undo without visible pollution, but duplicates E3 and still writes to `.git` unasked.
B — Exposed auto-checkpoint history most risks burying user WIP and normalizing unasked git writes (E4, E6).

### Why
A matches the first-party norm of not staging or committing unless explicitly asked (E1) and the owner's rule for hard-to-reverse git actions (E4), while leaving the user's diff clean and reviewable (E6). Gravity already snapshots every edit for `/rewind` and restores files and conversation together (E3), so B and C duplicate a working mechanism and add solo-maintainer complexity around dirty trees, ignored files, non-git folders, locks, and capturing the user's pre-existing work (E6, E7). C is safer than B because its shadow ref stays internal plumbing, but it still writes to `.git` without an ask and risks surprising headless or eval runs (E7). Existing worktree use for subagents (E5) shows git can remain a scoped isolation tool without giving the agent commit authority over the user's history.

### Interactive vs headless / default vs opt-in
Interactive default is A with `/commit` only on explicit command and separate confirmation for any branch, push, amend, or delete (E4), with C available only as an opt-in experimental flag and B never the default. Headless/eval mode must be stricter — no staging, committing, branching, or `.git` writes unless both the task and configuration explicitly allow a commit, with snapshots stored outside the working branch (E3, E7).

### What would change my mind
Measured failures of E3 snapshots on large or binary files, renames, deletions, or cross-session rewind, or demonstrated user demand for git-native review that snapshots cannot provide, would move me to C. Evidence that users expect visible checkpoint history despite the E6 risk would be needed to support B.

### Better option (only if one exists)
none
