#!/usr/bin/env bash
# ENG-7: fail if any ship doc is missing.
set -euo pipefail
cd "$(dirname "$0")/.."
missing=0
for f in README.md docs/errors.md docs/credits.md docs/protocol.md docs/config.md docs/privacy.md SECURITY.md CONTRIBUTING.md LICENSE docs/prd.md; do
  if [ ! -s "$f" ]; then echo "MISSING $f"; missing=1; fi
done
[ -d docs/design ] || { echo "MISSING docs/design/"; missing=1; }
[ "$missing" -eq 0 ] && echo "all ship docs present"
exit "$missing"
