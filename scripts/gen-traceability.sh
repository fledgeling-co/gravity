#!/usr/bin/env bash
# ENG-6: map every requirement id to its evidence (tests/files) from the ledger.
set -euo pipefail
cd "$(dirname "$0")/.."
out=docs/traceability.md
{
  echo "# Traceability (ENG-6)"
  echo
  echo "Every PRD requirement id maps to its implementation evidence (file:symbol"
  echo "and test). Generated from docs/goals/requirements.tsv by scripts/gen-traceability.sh."
  echo
  echo "| ID | Status | Evidence |"
  echo "|---|---|---|"
  tail -n +2 docs/goals/requirements.tsv | while IFS=$'\t' read -r id status evidence; do
    echo "| $id | $status | ${evidence:-—} |"
  done
} > "$out"
echo "wrote $out ($(($(wc -l < "$out")-6)) rows)"
