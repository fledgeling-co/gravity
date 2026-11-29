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

step "prd-v2-gate"
./scripts/prd-v2-gate.sh

step "docs-check"
./scripts/docs-check.sh

if [ "$quick" -eq 0 ]; then
  step "govulncheck"
  vuln_out="$(mktemp "${TMPDIR:-/tmp}/gty-govulncheck.XXXXXX")"
  vuln_rc=0
  if command -v govulncheck >/dev/null 2>&1; then
    govulncheck ./... 2>&1 | tee "$vuln_out" || vuln_rc=${PIPESTATUS[0]}
  else
    go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./... 2>&1 | tee "$vuln_out" || vuln_rc=${PIPESTATUS[0]}
  fi
  if [ "$vuln_rc" -ne 0 ]; then
    if grep -qiE 'dial tcp|no such host|network is unreachable|temporary failure in name resolution|lookup (vuln\.go\.dev|proxy\.golang\.org)|i/o timeout|TLS handshake timeout' "$vuln_out"; then
      echo "govulncheck: unable to reach vulnerability database or module proxy (offline/network error; exit $vuln_rc)." >&2
      echo "govulncheck: re-run with network access, or use './scripts/gate.sh --quick' for offline local checks." >&2
    elif grep -q 'Standard library' "$vuln_out"; then
      echo "govulncheck: vulnerabilities detected in Go toolchain $(go version | awk '{print $3}') (exit $vuln_rc)." >&2
      echo "govulncheck: upgrade your Go toolchain or run with a patched GOTOOLCHAIN (e.g. GOTOOLCHAIN=go1.26.11 ./scripts/gate.sh)." >&2
    else
      echo "govulncheck: failed with vulnerabilities or scan error (exit $vuln_rc)." >&2
    fi
    rm -f "$vuln_out"
    exit "$vuln_rc"
  fi
  rm -f "$vuln_out"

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
