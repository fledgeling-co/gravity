# Decision: Gravity codebase and test audit priorities

## Question
After reviewing Gravity's Go codebase and test suite at `HEAD` (`9a491a3`), which class of uncovered code and test gaps carries the highest risk and should be remediated first before treating local `0.1.0-rc1` as ready for daily use?

## Options
- **A. Security, isolation & trust-boundary fixes first**: Remediate concrete defects and adversarial test gaps across sandboxing, policy enforcement, keyring credential storage (`internal/keyring`, 27.5% cov), untrusted repo/prompt-injection handling (`internal/untrusted`, 56.0% cov), config-narrowing/secret refusal (`internal/config`, 57.2% cov), redaction, and `agydrive`/approval-IPC boundaries (`internal/agydrive`, 67.0% cov) before other work.
- **B. Runtime, protocol & data-integrity fixes first**: Remediate concrete defects and missing regression tests across the agent loop, concurrency/races, resource leaks, transactional edits/rewind/compaction/sessions (`internal/runtime` 76.4%, `internal/session` 77.4%, `internal/edit` 80.7%), MCP stdio/HTTP (`internal/mcp` 65.5%), ACP server (`internal/acp` 73.6%), toolserver (`internal/toolserver` 84.5%), and Gemini transport/API retries (`internal/model` 82.3%, `internal/gemapi` 76.1%) before other work.
- **C. CLI/TUI wiring & low-coverage entry-point hardening first**: Remediate concrete bugs, silent error drops, flag/config/command-routing flaws, and test blind spots across `cmd/gty` (41.7% cov), `internal/tui` (67.5% cov), and `internal/plugins` (66.0% cov) before other work.
- **D. Ship `0.1.0-rc1` as-is (no blocking code or test defects found)**: The codebase and tests at `9a491a3` have no material correctness, security, or coverage blockers for local `0.1.0-rc1`; log only minor follow-ups for post-1.0 without blocking now.

## Constraints
- "i dont need a benchmark/evals for the harness yet." — the owner, in conversation (exclude M0/Harbor benchmark sweeps from blocking scope).
- "trademark is not a concern for now." — the owner, in conversation (exclude naming/trademark from blocking scope).
- "use the panel to review the code base and test to help uncover gaps and issues." — the owner, in conversation (every lane must inspect actual Go source and `*_test.go` files in `/Users/lukerhodes/Dev/gravity` and cite concrete `file:line` findings).
- Local commits only on `main`; never push; keep `PERF-1..7` budgets green (`10 MiB` binary, `<=15 ms` / `<=15 MiB` `--version`, `<=100 ms` launch, `<=40 MiB` idle) — `/Users/lukerhodes/Dev/gravity/scripts/perf-check.sh`.
- Production code only (no mocks/stubs/fallbacks in non-test code); zero personal paths in `cmd/` and `internal/` — `/Users/lukerhodes/Dev/gravity/docs/decisions/2026-11-27-agyident-embedded-prompt-and-pii.html`.
- Post-1.0 items already explicitly deferred by Panel #6 (`OWN-7` Vertex AI, `MM-1` inline multimodal attachments) — `/Users/lukerhodes/Dev/gravity/docs/open-questions.md`.

## Files to read
- `/Users/lukerhodes/Dev/gravity/README.md`
- `/Users/lukerhodes/Dev/gravity/docs/wiring-status.md`
- `/Users/lukerhodes/Dev/gravity/docs/privacy.md`
- `/Users/lukerhodes/Dev/gravity/docs/open-questions.md`
- Source and tests across `/Users/lukerhodes/Dev/gravity/cmd/gty/` (41.7% cov) and `/Users/lukerhodes/Dev/gravity/internal/` — especially lowest-coverage and high-risk packages: `internal/keyring` (27.5%), `internal/untrusted` (56.0%), `internal/config` (57.2%), `internal/mcp` (65.5%), `internal/plugins` (66.0%), `internal/agydrive` (67.0%), `internal/tui` (67.5%), `internal/policy` (68.2%), `internal/diag` (69.0%), `internal/workspace` (71.0%), `internal/acp` (73.6%), `internal/sandbox` (75.6%), `internal/gemapi` (76.1%), `internal/runtime` (76.4%), `internal/session` (77.4%), `internal/edit` (80.7%), `internal/model` (82.3%), `internal/toolserver` (84.5%).
