🫥 VERDICT: N
CONFIDENCE: high

### Ranking

N — Complete A’s local, reversible work now; retain the clone and defer fresh notarization submissions and paid runs unless specifically authorized. This respects the confirmation constraint while advancing the pending fixes (`decision.md:13,23–28`).

A — Best listed option, but it bundles clone deletion and re-notarization into an otherwise local completion pass without documenting specific authorization for those actions (`decision.md:19–28`).

B — A corpus-to-verifier pilot would add evidence beyond the recorded adapter smoke, but three tasks do not establish a dollar ceiling or satisfy M0 (`decision.md:10,29`; `docs/prd.md:664`).

C — Requires spending approval and a frozen comparison protocol before execution; the recorded price deadline does not waive either requirement (`decision.md:23,30`; `docs/prd.md:572,590,653`).

### Why

Reviewer inference, high confidence: close the local release-candidate preparation pass while explicitly leaving M0 and 1.0 acceptance open, because the requirement ledger measures component completion and the PRD separately requires held-out accuracy, token economy, cost and long-horizon evidence (`docs/wiring-status.md:3–9`; `docs/prd.md:590–601`).  
The adapter’s successful terminal classification is distinct from independent workspace grading, and it currently returns unavailable dollar cost plus model/effort fields copied from requested configuration, so neither the recorded smoke nor a three-task count establishes benchmark validity or bounded spend (`packages/harness/src/adapters/gravity.ts:99–104,230–242,268–277`; `decision.md:10`).  
The Harbor manifest supplies a local ACP command with `--host-is-sandboxed`, but contains no explicit model, backend, thinking level, dataset version or budget; launch preparation must resolve these and establish the actual sandbox boundary (`eval/harbor/gravity-acp.json:8–14`; `docs/prd.md:373–375,572–577`).  
The status document also needs reconciliation: its earlier section still says Harbor is absent and billing-dependent checks remain gated, whereas the decision brief records those prerequisites and checks as available or exercised (`docs/wiring-status.md:64–69`; `decision.md:3,9–15`).  
The PRD estimates $250–$670 for the metered M0 baseline matrix alone and records a December price increase, which supports prompt approval of a concrete budget—not automatic execution (`docs/prd.md:189,653`).

### What would change my mind

Specific authorization covering notarization and clone removal would move me to A; an approved pilot budget with enforced limits and development-only task selection would move me to B. The supplied files do not establish those specific approvals (`decision.md:19–24,29`; `docs/prd.md:590`).

### Risk if this is wrong

The owner could receive the final notarized artifact later and lose time before the PRD’s stated pricing deadline (`docs/prd.md:653`). Deferring the pilot could also postpone discovery of a corpus-to-verifier integration defect beyond the currently recorded adapter smoke (`decision.md:10,29`).

### Better option (only if one exists)

N: Execute A’s local gates, rebuild and prepare the candidate artifacts, commit only Gravity changes locally, reconcile status, retain the temporary clone, preserve unrelated benchmark edits, and label the result “local RC prepared; M0/1.0 acceptance pending.” Prepare exact isolated launch commands with pinned versions, backend/model/effort, split hashes, baseline pairing, budget and retry limits, then obtain confirmation for any unapproved notarization submission, deletion or metered execution.