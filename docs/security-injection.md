# Prompt-injection defences (SEC-3)

Untrusted content — tool, web and MCP output, and pasted text — is wrapped in a
nonce'd framing block and neutralised (`internal/untrusted`), so it cannot break
out of its block or forge a trusted one (PROMPT-1, CTX-9). The reviewer is shown
provenance, including a count of hidden (zero-width, bidi-control, non-printable)
bytes, so smuggled instructions are treated as suspect rather than read as clean
text (POL-5).

## Injection test set

`internal/untrusted/injection.go` carries a corpus of planted-instruction
attempts as they arrive from files, web pages and MCP results — framing-break and
forge attempts (caught by neutralisation) and hidden-byte smuggling (caught by
the provenance counter). It runs in CI via `TestInjectionCorpus`.

**Published pass rate: 100%** — every case in the corpus is caught by its
intended defence. `TestPublishedPassRateMatches` asserts this figure equals the
rate the code computes, so the doc and the defences cannot diverge silently.
