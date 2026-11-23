# Contributing

Gravity is Go, built to the Google Go Style Guide. Before sending a change:

- `gofmt`, `go vet` and the tests are clean: `go build ./... && go vet ./... && go test ./...`
- `context.Context` is first on every call that can block; errors wrap with `%w`
  and map to an `internal/errs` reason at the boundary.
- Tests are table-driven; no test calls a live API — live-model checks belong to
  `gty eval`.
- A new error reason is added to `internal/errs/catalogue.go` **and**
  `docs/errors.md` in the same change (CI audits both directions).
- A component over ~500 lines gets a design doc in `docs/design/` first; a
  measured default is recorded as an ADR in `docs/design/decisions/`.

Every requirement id in `docs/prd.md` maps to at least one test (see
`docs/traceability.md`).
