🫥 VERDICT: A  
CONFIDENCE: high

### Ranking

A — A repository can disable a trusted turn or token limit on a metered run. The defect is in how the limit is converted after the trust check accepts it. `internal/config/config.go:209`, `internal/config/config.go:244`, `cmd/gty/runconfig.go:95`, `cmd/gty/runconfig.go:96`, `internal/loop/loop.go:54`, `internal/loop/loop.go:57`  
B — A direct Gemini stream that ends cleanly without a finish reason can produce `done` on a read-only task, even if the reply was incomplete. `internal/model/transport.go:108`, `internal/runtime/loop.go:560`, `internal/runtime/loop.go:573`, `internal/runtime/loop.go:400`, `internal/loop/loop.go:124`  
C — The documented API-key login command enters the browser OAuth flow and, on success, records a subscription account. The documented environment-variable route works independently. `README.md:177`, `README.md:179`, `cmd/gty/auth_cmd.go:116`, `cmd/gty/auth_login.go:68`, `cmd/gty/auth_login.go:86`, `cmd/gty/auth.go:34`  
D — Replacing the runner restores the opportunity to run the macOS performance gate. It leaves the budget defect intact, and release packaging still takes the first executable named `gty` from a build targeting both Linux and Darwin. `.github/workflows/ci.yml:20`, `.github/workflows/ci.yml:52`, `.github/workflows/release.yml:20`, `.github/workflows/release.yml:63`, `.goreleaser.yaml:17`, `cmd/gty/runconfig.go:95`

### Why

Gravity accepts positive fractions for every budget and treats a smaller repository value as stricter than the user's limit. `internal/config/config.go:167`, `internal/config/config.go:171`, `internal/config/config.go:209`, `internal/config/config.go:244`  
For turns and tokens, a positive value below one becomes integer zero, which disables that specific check before the next model call. `cmd/gty/runconfig.go:95`, `cmd/gty/runconfig.go:96`, `internal/loop/loop.go:54`, `internal/loop/loop.go:57`, `internal/runtime/loop.go:301`  
The existing regression checks a negative dollar override, and the CLI conversion test uses whole-number turns and tokens. Add an end-to-end assertion that a repository override preserves a positive trusted limit all the way through `Budget.Exceeded`. `cmd/gty/security_audit_test.go:54`, `cmd/gty/security_audit_test.go:65`, `cmd/gty/runconfig_test.go:15`, `cmd/gty/runconfig_test.go:20`  
For B, add a stream fixture that ends after a text chunk without a terminal event. The existing end-to-end helper supplies `STOP` by default, masking precisely that case. `internal/runtime/e2e_test.go:149`, `internal/runtime/e2e_test.go:150`  
This was a read-only source review at `b3f9143`. I did not rerun tests or measure performance.

### What would change my mind

I would rank B first if a production-path regression showed that a positive trusted turn or token cap survives fractional repository input and still stops the loop at the trusted threshold.

### Risk if this is wrong

Prioritizing A could delay the first live test while incomplete replies still look successful. I would keep the first patch focused on budget enforcement and restoring macOS CI, require all seven performance budgets to stay green, and address stream completion before relying on live results.

### Better option

none