#!/usr/bin/env bash
# Finish-line gate for PRD v1 (docs/prd.md -> docs/goals/requirements.tsv).
# Exit 0 iff:
#   1. every PRD requirement ID (scripts/prd-ids.sh) has exactly one ledger row,
#      marked done|blocked with non-empty evidence (todo/wip/missing keeps it red);
#   2. the ledger has no duplicate rows and no orphan IDs absent from the PRD;
#   3. every cited Go file / package wildcard / scripts/*.sh path exists on disk;
#   4. every cited `Test*` function exists in cmd/ or internal/ (and in the paired
#      `*_test.go` file when written as `path/foo_test.go (TestA, TestB)`).
# Evidence is read as every field from column 3 onward, so tabs inside evidence
# never truncate what is validated.
set -euo pipefail
cd "$(dirname "$0")/.."

LEDGER=docs/goals/requirements.tsv
[ -f "$LEDGER" ] || { echo "MISSING ledger $LEDGER" >&2; exit 2; }

tmp_dir="$(mktemp -d "${TMPDIR:-/tmp}/gty-prd-gate.XXXXXX")"
trap 'rm -rf "$tmp_dir"' EXIT

prd_ids_file="$tmp_dir/prd_ids.txt"
tsv_ids_file="$tmp_dir/tsv_ids.txt"
test_index_file="$tmp_dir/test_index.txt"

scripts/prd-ids.sh | awk 'NF' | sort -u >"$prd_ids_file"
total="$(wc -l <"$prd_ids_file" | tr -d ' ')"
if [ "$total" -eq 0 ]; then
  echo "ERROR: scripts/prd-ids.sh produced 0 requirement IDs" >&2
  exit 1
fi

# Ledger hygiene: duplicates and orphans.
dup=0
orphan=0
tail -n +2 "$LEDGER" | awk -F'\t' 'NF > 0 && $1 != "" {print $1}' >"$tsv_ids_file"
while IFS= read -r d; do
  [ -z "$d" ] && continue
  echo "DUPLICATE $d (appears multiple times in $LEDGER)" >&2
  dup=$((dup + 1))
done < <(sort "$tsv_ids_file" | uniq -d)
while IFS= read -r tid; do
  [ -z "$tid" ] && continue
  if ! grep -Fxq "$tid" "$prd_ids_file"; then
    echo "ORPHAN    $tid (present in $LEDGER but not in docs/prd.md)" >&2
    orphan=$((orphan + 1))
  fi
done < <(sort -u "$tsv_ids_file")

# Index of every `func Test*(` across cmd/ and internal/: "<file>\t<TestName>".
while IFS= read -r gofile; do
  [ -z "$gofile" ] && continue
  awk -v f="$gofile" '
    /^func Test[A-Z0-9_][A-Za-z0-9_]*[[:space:]]*\(/ {
      name = $2
      sub(/\(.*/, "", name)
      print f "\t" name
    }
  ' "$gofile"
done < <(find cmd internal -type f -name '*_test.go' | sort) >"$test_index_file"

open=0
missing=0
noevi=0
missing_file=0
missing_test=0
mismatch_test=0
file_refs=0
test_refs=0

while IFS= read -r id; do
  [ -z "$id" ] && continue
  row="$(awk -F'\t' -v id="$id" 'NR > 1 && $1 == id {print; exit}' "$LEDGER")"
  if [ -z "$row" ]; then
    echo "MISSING  $id" >&2
    missing=$((missing + 1))
    continue
  fi
  st="$(printf '%s' "$row" | cut -f2)"
  evi="$(printf '%s' "$row" | cut -f3-)"
  case "$st" in
    done | blocked) ;;
    *)
      echo "OPEN     $id = ${st:-todo}" >&2
      open=$((open + 1))
      continue
      ;;
  esac
  if [ -z "$(printf '%s' "$evi" | tr -d '[:space:]')" ]; then
    echo "NO-EVID  $id ($st, evidence empty)" >&2
    noevi=$((noevi + 1))
    continue
  fi

  # Cited Go source/test files.
  while IFS= read -r fp; do
    [ -z "$fp" ] && continue
    file_refs=$((file_refs + 1))
    if [ ! -f "$fp" ]; then
      echo "MISSING-FILE $id -> $fp" >&2
      missing_file=$((missing_file + 1))
    fi
  done < <(printf '%s\n' "$evi" | grep -oE '(cmd|internal)/[A-Za-z0-9_./-]+\.go' | sort -u || true)

  # Cited package wildcards (internal/foo/*).
  while IFS= read -r wp; do
    [ -z "$wp" ] && continue
    dir="${wp%/*}"
    file_refs=$((file_refs + 1))
    if [ ! -d "$dir" ] || ! find "$dir" -maxdepth 1 -type f -name '*.go' | grep -q .; then
      echo "MISSING-PKG  $id -> $wp" >&2
      missing_file=$((missing_file + 1))
    fi
  done < <(printf '%s\n' "$evi" | grep -oE '(cmd|internal)/[A-Za-z0-9_./-]+/\*' | sort -u || true)

  # Cited scripts.
  while IFS= read -r sp; do
    [ -z "$sp" ] && continue
    file_refs=$((file_refs + 1))
    if [ ! -f "$sp" ]; then
      echo "MISSING-FILE $id -> $sp" >&2
      missing_file=$((missing_file + 1))
    fi
  done < <(printf '%s\n' "$evi" | grep -oE 'scripts/[A-Za-z0-9_./-]+\.sh' | sort -u || true)

  # Cited Test* names must exist somewhere in cmd/ or internal/. A trailing `*`
  # (e.g. `TestRepair*`) cites a family and must match at least one test by prefix.
  while IFS= read -r tname; do
    [ -z "$tname" ] && continue
    test_refs=$((test_refs + 1))
    if [ "${tname%\*}" != "$tname" ]; then
      prefix="${tname%\*}"
      if ! awk -F'\t' -v p="$prefix" 'index($2, p) == 1 {found=1; exit} END {exit !found}' "$test_index_file"; then
        echo "MISSING-TEST $id -> $tname (no test with prefix $prefix in cmd/ or internal/)" >&2
        missing_test=$((missing_test + 1))
      fi
    elif ! awk -F'\t' -v t="$tname" '$2 == t {found=1; exit} END {exit !found}' "$test_index_file"; then
      echo "MISSING-TEST $id -> $tname (not found in cmd/ or internal/)" >&2
      missing_test=$((missing_test + 1))
    fi
  done < <(printf '%s\n' "$evi" | grep -oE '(^|[^A-Za-z0-9_])Test[A-Z0-9_][A-Za-z0-9_]*\*?' | sed -E 's/^[^T]//' | sort -u || true)

  # `path/foo_test.go (TestA, TestB)` pairs: each Test* must live in that file.
  while IFS= read -r pair; do
    [ -z "$pair" ] && continue
    tfp="${pair%%[[:space:]](*}"
    tfp="${tfp%%(*}"
    inside="${pair#*(}"
    inside="${inside%)}"
    while IFS= read -r tname; do
      [ -z "$tname" ] && continue
      if ! awk -F'\t' -v f="$tfp" -v t="$tname" '$1 == f && $2 == t {found=1; exit} END {exit !found}' "$test_index_file"; then
        echo "TEST-FILE-MISMATCH $id -> $tname not defined in $tfp" >&2
        mismatch_test=$((mismatch_test + 1))
      fi
    done < <(printf '%s\n' "$inside" | tr -cs 'A-Za-z0-9_' '\n' | grep -E '^Test[A-Z0-9_][A-Za-z0-9_]*$' | sort -u || true)
  done < <(printf '%s\n' "$evi" | grep -oE '(cmd|internal)/[A-Za-z0-9_./-]+_test\.go[[:space:]]*\([^)]+\)' || true)
done <"$prd_ids_file"

done_blocked=$((total - open - missing - noevi))
failures=$((open + missing + noevi + dup + orphan + missing_file + missing_test + mismatch_test))
echo "---"
echo "requirements: $total · done+blocked(with evidence): $done_blocked · open: $open · missing: $missing · no-evidence: $noevi · duplicates: $dup · orphans: $orphan"
echo "evidence refs: $file_refs file/pkg/script refs checked (missing: $missing_file) · $test_refs Test* refs checked (missing: $missing_test, file-mismatch: $mismatch_test)"
[ "$failures" -eq 0 ]
