#!/usr/bin/env bash
# Automated finish-line gate for PRD v2 (docs/PRD-v2.md -> docs/goals/requirements-v2.tsv):
#   1. Parses EVERY requirement ID from docs/PRD-v2.md (all 44 IDs).
#   2. Verifies docs/goals/requirements-v2.tsv has no duplicates/orphans and marks
#      every single PRD v2 ID as `done` with non-empty evidence.
#   3. Verifies every referenced Go file/package path (and script path) exists on disk.
#   4. Verifies every referenced `Test*` function name actually exists in the codebase
#      (and in the paired `*_test.go` file when written as `file_test.go (TestA, TestB)`).
# Exits non-zero on any drift.
set -euo pipefail
cd "$(dirname "$0")/.."

PRD="docs/PRD-v2.md"
LEDGER="docs/goals/requirements-v2.tsv"

[ -f "$PRD" ] || { echo "MISSING $PRD" >&2; exit 2; }
[ -f "$LEDGER" ] || { echo "MISSING $LEDGER" >&2; exit 2; }

tmp_dir="$(mktemp -d "${TMPDIR:-/tmp}/gty-prd-v2-gate.XXXXXX")"
trap 'rm -rf "$tmp_dir"' EXIT

prd_ids_file="$tmp_dir/prd_ids.txt"
tsv_ids_file="$tmp_dir/tsv_ids.txt"
test_index_file="$tmp_dir/test_index.txt"

# 1. Extract every requirement ID declared in docs/PRD-v2.md:
#    - Section 3 bullets: `- **<ID> (P...`
#    - Section 6.5 new performance rows: `| `<ID>` [NEW] |`
{
  grep -oE '^- \*\*[A-Z]+-[0-9]+' "$PRD" | sed 's/^- \*\*//' || true
  grep -oE '^\| `[A-Z]+-[0-9]+` \[NEW\]' "$PRD" | sed -E 's/^\| `([A-Z]+-[0-9]+)` \[NEW\]/\1/' || true
} | sort -u > "$prd_ids_file"

total_prd="$(wc -l < "$prd_ids_file" | tr -d ' ')"
if [ "$total_prd" -eq 0 ]; then
  echo "ERROR: extracted 0 requirement IDs from $PRD" >&2
  exit 1
fi

# Verify TSV header.
header="$(head -n 1 "$LEDGER")"
expected_header="$(printf 'id\tstatus\tevidence')"
if [ "$header" != "$expected_header" ]; then
  echo "BAD-HEADER $LEDGER: got '$header', want 'id<TAB>status<TAB>evidence'" >&2
  exit 1
fi

# 2. Check duplicate IDs and orphan IDs in the ledger.
dup_count=0
orphan_count=0

tail -n +2 "$LEDGER" | awk -F'\t' 'NF > 0 {print $1}' > "$tsv_ids_file"

while IFS= read -r dup; do
  [ -z "$dup" ] && continue
  echo "DUPLICATE $dup (appears multiple times in $LEDGER)" >&2
  dup_count=$((dup_count + 1))
done < <(sort "$tsv_ids_file" | uniq -d)

while IFS= read -r tid; do
  [ -z "$tid" ] && continue
  if ! grep -Fxq "$tid" "$prd_ids_file"; then
    echo "ORPHAN    $tid (present in $LEDGER but not in $PRD)" >&2
    orphan_count=$((orphan_count + 1))
  fi
done < <(sort -u "$tsv_ids_file")

# 3. Build an index of all `func Test*(...)` definitions across cmd/ and internal/.
#    Format per line: "<filepath>\t<TestName>"
while IFS= read -r gofile; do
  [ -z "$gofile" ] && continue
  awk -v f="$gofile" '
    /^func Test[A-Z0-9_][A-Za-z0-9_]*[[:space:]]*\(/ {
      name = $2
      sub(/\(.*/, "", name)
      print f "\t" name
    }
  ' "$gofile"
done < <(find cmd internal -type f -name '*.go' | sort) > "$test_index_file"

# 4. Validate every PRD v2 requirement row, file reference, and Test* reference.
missing_id=0
not_done=0
no_evi=0
missing_file=0
missing_test=0
mismatch_test=0
file_refs_checked=0
test_refs_checked=0

while IFS= read -r id; do
  [ -z "$id" ] && continue
  row="$(awk -F'\t' -v id="$id" 'NR > 1 && $1 == id {print; exit}' "$LEDGER")"
  if [ -z "$row" ]; then
    echo "MISSING   $id (absent from $LEDGER)" >&2
    missing_id=$((missing_id + 1))
    continue
  fi
  status="$(printf '%s' "$row" | cut -f2)"
  evi="$(printf '%s' "$row" | cut -f3-)"
  if [ "$status" != "done" ]; then
    echo "NOT-DONE  $id = ${status:-<empty>} (must be done)" >&2
    not_done=$((not_done + 1))
  fi
  trimmed_evi="$(printf '%s' "$evi" | tr -d '[:space:]')"
  if [ -z "$trimmed_evi" ]; then
    echo "NO-EVID   $id (evidence column is empty)" >&2
    no_evi=$((no_evi + 1))
    continue
  fi

  # 4a. Check every referenced Go source/test file path.
  while IFS= read -r fp; do
    [ -z "$fp" ] && continue
    file_refs_checked=$((file_refs_checked + 1))
    if [ ! -f "$fp" ]; then
      echo "MISSING-FILE $id -> $fp" >&2
      missing_file=$((missing_file + 1))
    fi
  done < <(printf '%s\n' "$evi" | grep -oE '(cmd|internal)/[A-Za-z0-9_./-]+\.go' | sort -u || true)

  # 4b. Check every referenced Go package wildcard path (e.g. internal/voice/*).
  while IFS= read -r wp; do
    [ -z "$wp" ] && continue
    dir="${wp%/*}"
    file_refs_checked=$((file_refs_checked + 1))
    if [ ! -d "$dir" ] || ! find "$dir" -maxdepth 1 -type f -name '*.go' | grep -q .; then
      echo "MISSING-PKG  $id -> $wp" >&2
      missing_file=$((missing_file + 1))
    fi
  done < <(printf '%s\n' "$evi" | grep -oE '(cmd|internal)/[A-Za-z0-9_./-]+/\*' | sort -u || true)

  # 4c. Check referenced scripts/*.sh paths if present.
  while IFS= read -r sp; do
    [ -z "$sp" ] && continue
    file_refs_checked=$((file_refs_checked + 1))
    if [ ! -f "$sp" ]; then
      echo "MISSING-FILE $id -> $sp" >&2
      missing_file=$((missing_file + 1))
    fi
  done < <(printf '%s\n' "$evi" | grep -oE 'scripts/[A-Za-z0-9_./-]+\.sh' | sort -u || true)

  # 4d. Check every referenced Test* function name exists anywhere in cmd/ or internal/.
  while IFS= read -r tname; do
    [ -z "$tname" ] && continue
    test_refs_checked=$((test_refs_checked + 1))
    if ! awk -F'\t' -v t="$tname" '$2 == t {found=1; exit} END {exit !found}' "$test_index_file"; then
      echo "MISSING-TEST $id -> $tname (not found in cmd/ or internal/)" >&2
      missing_test=$((missing_test + 1))
    fi
  done < <(printf '%s\n' "$evi" | tr -cs 'A-Za-z0-9_' '\n' | grep -E '^Test[A-Z0-9_][A-Za-z0-9_]*$' | sort -u || true)

  # 4e. When evidence pairs `path/to/foo_test.go (TestA, TestB)`, verify each Test*
  #     lives inside that exact test file.
  while IFS= read -r pair; do
    [ -z "$pair" ] && continue
    tfp="${pair%% (*}"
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
done < "$prd_ids_file"

failures=$((missing_id + not_done + no_evi + dup_count + orphan_count + missing_file + missing_test + mismatch_test))
done_ok=$((total_prd - missing_id - not_done - no_evi))

echo "---"
echo "prd-v2 requirements: $total_prd · done(with evidence): $done_ok · missing: $missing_id · not-done: $not_done · no-evidence: $no_evi · duplicates: $dup_count · orphans: $orphan_count"
echo "prd-v2 evidence refs: $file_refs_checked file/pkg refs checked (missing: $missing_file) · $test_refs_checked Test* refs checked (missing: $missing_test, file-mismatch: $mismatch_test)"

[ "$failures" -eq 0 ]
