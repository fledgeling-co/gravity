#!/usr/bin/env bash
# Finish-line gate: exit 0 iff every PRD requirement ID is marked done|blocked
# (with evidence) in docs/goals/requirements.tsv. Anything todo/wip/missing, or
# a done/blocked row with no evidence, keeps it red.
set -uo pipefail
cd "$(dirname "$0")/.."
LEDGER=docs/goals/requirements.tsv
[ -f "$LEDGER" ] || { echo "MISSING ledger $LEDGER"; exit 2; }
open=0; missing=0; noevi=0; total=0
while read -r id; do
  [ -z "$id" ] && continue
  total=$((total+1))
  row=$(awk -F'\t' -v id="$id" '$1==id{print; exit}' "$LEDGER")
  if [ -z "$row" ]; then echo "MISSING  $id"; missing=$((missing+1)); continue; fi
  st=$(printf '%s' "$row" | cut -f2); evi=$(printf '%s' "$row" | cut -f3)
  case "$st" in
    done|blocked)
      if [ -z "${evi// /}" ]; then echo "NO-EVID  $id ($st, evidence empty)"; noevi=$((noevi+1)); fi ;;
    *) echo "OPEN     $id = ${st:-todo}"; open=$((open+1)) ;;
  esac
done < <(scripts/prd-ids.sh)
done_blocked=$(( total - open - missing - noevi ))
echo "---"
echo "requirements: $total · done+blocked(with evidence): $done_blocked · open: $open · missing: $missing · no-evidence: $noevi"
[ "$open" -eq 0 ] && [ "$missing" -eq 0 ] && [ "$noevi" -eq 0 ]
