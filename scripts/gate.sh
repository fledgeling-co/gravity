#!/usr/bin/env bash
# ENG-8: canonical verification gate for Gravity (local and CI).
#
# Usage:
#   ./scripts/gate.sh          # full gate (default)
#   ./scripts/gate.sh --quick  # fast check (skips govulncheck, perf-check, tui-shots)
set -euo pipefail

quick=0
while [ "$#" -gt 0 ]; do
  case "$1" in
    --quick)
      quick=1
      ;;
    -h|--help)
      sed -n '2,6p' "$0" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "gate.sh: unknown option: $1" >&2
      echo "usage: $0 [--quick]" >&2
      exit 2
      ;;
  esac
  shift
done

cd "$(dirname "$0")/.."

step() {
  echo ""
  echo "===> $1"
}

step "gofmt"
unfmt="$(gofmt -l cmd internal)"
if [ -n "$unfmt" ]; then
  echo "Unformatted Go files (run 'gofmt -w cmd internal'):" >&2
  echo "$unfmt" >&2
  exit 1
fi
echo "gofmt clean"

step "go vet"
go vet ./...

step "staticcheck"
go run honnef.co/go/tools/cmd/staticcheck@v0.8.2 ./...

step "go test -race -count=1 -p 4"
go test -race -count=1 -p 4 ./...

step "prd-gate"
./scripts/prd-gate.sh

step "docs-check"
./scripts/docs-check.sh

if [ "$quick" -eq 0 ]; then
  step "govulncheck"
  if command -v govulncheck >/dev/null 2>&1; then
    govulncheck ./...
  else
    echo "govulncheck not installed on PATH; skipping (install: go install golang.org/x/vuln/cmd/govulncheck@latest)"
  fi

  step "perf-check"
  ./scripts/perf-check.sh

  step "tui-shots"
  shots_dir="$(mktemp -d "${TMPDIR:-/tmp}/gty-gate-shots.XXXXXX")"
  trap 'rm -rf "$shots_dir"' EXIT
  ./scripts/tui-shots/run.sh "$shots_dir"
fi

echo ""
if [ "$quick" -eq 1 ]; then
  echo "GATE PASSED (quick)"
else
  echo "GATE PASSED (full)"
fi
