#!/usr/bin/env bash
# PERF-9: measure the CI-gated budgets and fail on a regression beyond 10%.
# Measures PERF-7 (binary size) here; PERF-1 and PERF-3 need a built binary + a
# process sampler, run in CI.
set -euo pipefail
cd "$(dirname "$0")/.."
go build -o /tmp/gty-perf ./cmd/gty
size=$(stat -f%z /tmp/gty-perf 2>/dev/null || stat -c%s /tmp/gty-perf)
budget=$((60 * 1024 * 1024))
limit=$(( budget + budget/10 ))  # +10% tolerance
echo "PERF-7 binary size: $((size/1024/1024)) MiB (budget 60 MiB +10%)"
rm -f /tmp/gty-perf
[ "$size" -le "$limit" ]
