# Decision: Post-publish Gravity codebase, CI, and test audit priorities

## Question
After reviewing Gravity's Go codebase, test suite, and GitHub workflows at `HEAD` (`b3f9143`, post-Panels #7/#8 and post-publish to `fledgeling-co/gravity`), which class of remaining uncovered code, CI, and test gaps carries the highest risk and should be remediated first before starting live Gemini API testing?

## Options
- **A. CI/release pipeline, cross-platform & security-boundary hardening first**: Fix the broken retired `macos-14` GitHub Actions runner in `.github/workflows/ci.yml` and `.github/workflows/release.yml` (live push `b3f9143` failed/cancelled with `'macos-14-arm64-us-default' is not supported`, while `ubuntu-latest` passed), and remediate concrete defects and adversarial test gaps across sandboxing (`internal/sandbox`, 88.1% cov), keyring credential storage (`internal/keyring`, 35.4% cov), untrusted repo/prompt-injection handling (`internal/untrusted`, 56.9% cov), config/secret handling (`internal/config`, 59.9% cov), policy enforcement (`internal/policy`, 70.3% cov), redaction, and `agydrive`/approval-IPC boundaries (`internal/agydrive`, 68.5% cov) before other work.
- **B. Core runtime, protocol, concurrency & edit/session durability hardening first**: Remediate concrete remaining defects, edge cases, goroutine/FD leaks, error-handling flaws, and weak tests across the agent loop and executor (`internal/runtime`, 77.0% cov), session durability/resume (`internal/session`, 71.3% cov), transactional edit/rewind/LSP (`internal/edit`, 80.7% cov), MCP client (`internal/mcp`, 80.0% cov), ACP server (`internal/acp`, 82.4% cov), Gemini model/API transport (`internal/model`, 82.3% cov; `internal/gemapi`, 76.1% cov), subagents (`internal/agents`, 77.2% cov), shell (`internal/shell`, 78.3% cov), workspace (`internal/workspace`, 71.0% cov), and toolserver (`internal/toolserver`, 84.5% cov) before other work.
- **C. CLI/TUI entry-point, plugin/extension & low-coverage surface hardening first**: Remediate concrete bugs, flag/command/UX edge cases, silent error drops, doc/flag mismatches, and test blind spots across `cmd/gty` (44.0% cov — the lowest-coverage large package in the repo), `internal/tui` (67.5% cov), `internal/plugins` (66.9% cov), `internal/diag` (69.0% cov), `internal/protocol` (75.0% cov), and public README/docs claims before other work.
- **D. Fix only the broken CI `macos-14` runner and proceed directly to live Gemini API testing (no other blocking code or test defects found)**: Beyond updating `.github/workflows/ci.yml` and `.github/workflows/release.yml` off the retired `macos-14` runner, the codebase and test suite at `b3f9143` have no material correctness, security, or coverage blockers before beginning live direct Gemini API testing.

## Constraints
- "use the panel to review the code base again and test to help uncover gaps and issues. Use argon not carbomn" — the owner, in conversation (every lane must inspect actual Go source, `*_test.go`, and workflow/doc files in `.` and cite concrete `file:line` findings).
- "i dont need a benchmark/evals for the harness yet." — the owner, in conversation (exclude M0/Harbor benchmark sweeps from blocking scope).
- "trademark is not a concern for now." — the owner, in conversation (exclude naming/trademark from blocking scope).
- `OWN-7` (Vertex AI) and `MM-1` (inline multimodal attachments) were explicitly deferred post-1.0 by Panel #6 (`docs/open-questions.md`).
- Panels #7 (`e2df702`) and #8 (`4d60021`) already remediated the earlier 13 security/isolation issues and the runtime/CLI/ACP/session/proxy/HTTP-MCP/StatePartial/HiddenCharCount closure items; do not re-report defects already fixed in code at `b3f9143`.
- Production code only (no mocks/stubs/fallbacks in non-test code); preserve all 7 `PERF-1..7` budgets (`<=15 ms` / `<=15 MiB` `--version`, `<=100 ms` launch, `<=40 MiB` idle, `<=60 MiB` binary) — `scripts/perf-check.sh`.
- Repo is now published publicly at `github.com/fledgeling-co/gravity` (`b3f9143`); zero personal paths or private identifiers in tracked files.

## Files to read
- `.github/workflows/ci.yml`
- `.github/workflows/release.yml`
- `README.md`
- `docs/decisions/2026-11-28-codebase-and-test-audit-panel/decision.md`
- `docs/decisions/2026-11-28-final-v1-gaps-and-closure-panel/decision.md`
- Source and tests across `cmd/gty/` (44.0% cov) and `internal/` — especially lowest-coverage and high-risk packages: `internal/keyring` (35.4%), `internal/untrusted` (56.9%), `internal/config` (59.9%), `internal/plugins` (66.9%), `internal/tui` (67.5%), `internal/agydrive` (68.5%), `internal/diag` (69.0%), `internal/policy` (70.3%), `internal/workspace` (71.0%), `internal/session` (71.3%), `internal/protocol` (75.0%), `internal/tools` (75.4%), `internal/gemapi` (76.1%), `internal/runtime` (77.0%), `internal/agents` (77.2%), `internal/shell` (78.3%), `internal/mcp` (80.0%), `internal/edit` (80.7%), `internal/model` (82.3%), `internal/acp` (82.4%), `internal/sandbox` (88.1%).
