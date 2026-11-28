#!/usr/bin/env bash
# ENG-6: map every v1.0 and v2.0 PRD requirement id to its evidence (tests/files) from the ledgers.
set -euo pipefail
cd "$(dirname "$0")/.."

v1_ledger="docs/goals/requirements.tsv"
v2_ledger="docs/goals/requirements-v2.tsv"
out="docs/traceability.md"

[ -f "$v1_ledger" ] || { echo "MISSING $v1_ledger" >&2; exit 2; }
[ -f "$v2_ledger" ] || { echo "MISSING $v2_ledger" >&2; exit 2; }

count_rows() {
  awk -F'\t' 'NR > 1 && $1 != "" { n++ } END { print n + 0 }' "$1"
}

emit_table() {
  local ledger="$1"
  printf '| ID | Status | Evidence |\n'
  printf '|---|---|---|\n'
  tail -n +2 "$ledger" | while IFS=$'\t' read -r id status evidence || [ -n "${id:-}" ]; do
    [ -z "${id:-}" ] && continue
    local ev="${evidence:-—}"
    ev="${ev//|/\\|}"
    printf '| %s | %s | %s |\n' "$id" "$status" "$ev"
  done
}

v1_count=$(count_rows "$v1_ledger")
v2_count=$(count_rows "$v2_ledger")
total=$((v1_count + v2_count))

{
  printf '# Traceability (ENG-6)\n\n'
  printf 'Every PRD requirement id maps to its implementation evidence (file:symbol\n'
  printf 'and test). Generated from `docs/goals/requirements.tsv` (v1.0, %d requirements)\n' "$v1_count"
  printf 'and `docs/goals/requirements-v2.tsv` (v2.0, %d requirements; %d total) by\n' "$v2_count" "$total"
  printf '`scripts/gen-traceability.sh`.\n\n'
  printf '## PRD v1.0 (`docs/prd.md` — %d requirements)\n\n' "$v1_count"
  emit_table "$v1_ledger"
  printf '\n## PRD v2.0 (`docs/PRD-v2.md` — %d requirements)\n\n' "$v2_count"
  emit_table "$v2_ledger"
} > "$out"

echo "wrote $out ($v1_count v1.0 + $v2_count v2.0 = $total rows)"
