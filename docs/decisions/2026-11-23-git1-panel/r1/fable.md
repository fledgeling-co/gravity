VERDICT: A
CONFIDENCE: high

### Ranking
A — Undo already works without git (E3), so this is the only option that adds no new writes to the user's repository and matches the owner's standing rule (E4) and the first-party default (E1).
C — It keeps the visible branch clean, but it rebuilds a working undo on a second mechanism that writes objects and refs into the user's `.git`, and it still needs the E3 path for non-git directories.
B — Auto-committing every change is the behaviour E7 rules out for headless runs, and a per-edit history is the noise E6 warns about, even on a shadow branch.

### Why
E3 removes the main reason agents auto-commit: Gravity already restores files and conversation together, so git-backed undo buys nothing the user lacks today. Both B and C write to the user's repository unasked; a shadow ref is invisible in `git log` but is still a write into `.git`, which sits badly with "no surprise repo writes" (E7) and "commit only when asked" (E4). A leaves the working tree as the only thing Gravity changes, so `git diff` shows exactly the agent's work beside the user's own uncommitted changes (E6). It also matches what users of agy and Claude Code already expect (E1), whereas the Aider model (E2) is a minority convention the user would have to learn. For one developer, C means maintaining two snapshot back ends, plus gc, hook and worktree (E5) interactions, with no user-visible gain.

### Interactive vs headless / default vs opt-in
Interactive: snapshots on, `/commit` available, a commit or stage only when the task says so, and a confirmation prompt before any push, branch delete or force-push (E4). Headless: no git writes by default, commits only when the task text or an explicit flag asks for them, and a push or other destructive action refused unless pre-authorised by a flag, since nobody is there to confirm; read-only git (`status`, `diff`) is allowed in both modes.

### What would change my mind
Evidence that E3 snapshots miss real changes, such as files modified by shell commands rather than the edit tool, or that they become too expensive on large repositories. Git's content-addressed storage would then earn its place.

### Better option (only if one exists)
None. If git-backed snapshots are ever needed, keep them in a separate git directory outside the user's `.git`, which gives C's benefit without writing to the user's repository.
