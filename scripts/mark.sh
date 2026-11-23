#!/usr/bin/env bash
# Mark a requirement in the ledger: scripts/mark.sh <id> <status> <evidence...>
# status ∈ todo|wip|done|blocked. Evidence is required for done|blocked.
set -euo pipefail
cd "$(dirname "$0")/.."
id="$1"; status="$2"; shift 2; evi="$*"
awk -F'\t' -v id="$id" -v st="$status" -v ev="$evi" 'BEGIN{OFS="\t"}
  $1==id{print id,st,ev; found=1; next} {print}
  END{if(!found){print "no such id: " id > "/dev/stderr"; exit 1}}' \
  docs/goals/requirements.tsv > docs/goals/requirements.tsv.tmp
mv docs/goals/requirements.tsv.tmp docs/goals/requirements.tsv
