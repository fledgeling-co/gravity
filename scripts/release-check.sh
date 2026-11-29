#!/usr/bin/env bash
# Release check (SEC-5). Gatekeeper, not codesign, decides whether a macOS
# artifact will run: codesign --verify passes artifacts that spctl rejects. So
# this gate runs the Gatekeeper-level checks — `spctl --assess` and
# `xcrun stapler validate` — on the distributable, and does not trust
# codesign --verify alone.
#
# Apple's model splits across two artifact shapes, and the gate checks each on
# its own terms:
#   - A bare CLI binary (gty) is signed with a Developer ID and hardened runtime
#     and is notarized, but a notarization ticket CANNOT be stapled to a
#     standalone Mach-O (stapler returns error 73). So for the binary the gate
#     asserts a valid Developer ID signature with the hardened runtime — not
#     ad-hoc, not unsigned.
#   - The stapleable container (.dmg / .pkg) carries the stapled ticket, so for
#     it the gate runs spctl --assess AND xcrun stapler validate, which is the
#     offline-verifiable proof the release is notarized.
# A release must ship at least one stapled container, or there is nothing a
# Gatekeeper check can pass offline.
#
# On a non-macOS host the macOS checks are skipped with a stated reason rather
# than passing silently.
set -euo pipefail

dist="${1:-dist}"
if [[ ! -d "$dist" ]]; then
  echo "release-check: no dist directory at $dist" >&2
  exit 2
fi

fail=0
note() { printf '%s\n' "$*"; }

# --- deliverables that must exist regardless of platform (ENG-5) ---------------
if [[ ! -f "$dist/checksums.txt" ]]; then
  note "FAIL: checksums.txt missing"
  fail=1
fi
if ! ls "$dist"/*.sbom.spdx.json >/dev/null 2>&1; then
  note "FAIL: no SBOM (*.sbom.spdx.json) in $dist"
  fail=1
fi

if [[ "$(uname -s)" != "Darwin" ]]; then
  note "release-check: not on macOS — spctl/stapler checks skipped (run the release on a macOS runner)."
  if [[ $fail -ne 0 ]]; then
    note "release-check: FAILED"
    exit 1
  fi
  note "release-check: PASS (non-macOS: platform deliverables present; Gatekeeper checks deferred to a macOS runner)"
  exit 0
fi

# --- stapleable containers: spctl --assess + stapler validate (SEC-5) ----------
containers=()
while IFS= read -r -d '' f; do containers+=("$f"); done \
  < <(find "$dist" -type f \( -name '*.dmg' -o -name '*.pkg' \) -print0 2>/dev/null)

if [[ ${#containers[@]} -eq 0 ]]; then
  note "FAIL: no stapleable container (.dmg/.pkg) in $dist — a notarized, offline-verifiable artifact is required"
  fail=1
fi

for c in ${containers[@]+"${containers[@]}"}; do
  note "assessing container $c"
  case "$c" in
    *.pkg) assess_type="install" ;;
    *)     assess_type="open" ;;
  esac
  if ! spctl --assess --type "$assess_type" --context context:primary-signature -vv "$c" 2>&1; then
    note "FAIL: spctl --assess rejected $c (not a notarized Developer ID artifact)"
    fail=1
  fi
  if ! xcrun stapler validate "$c" 2>&1; then
    note "FAIL: xcrun stapler validate failed for $c (notarization ticket not stapled)"
    fail=1
  fi
done

# --- bare gty binaries: Developer ID signature + hardened runtime --------------
# dist/ holds the Linux ELF builds alongside the macOS universal binary, so only
# Mach-O gty binaries are codesign-checked. At least one must be present: a
# release with no macOS binary at all fails rather than passing vacuously.
macbins=()
while IFS= read -r -d '' f; do
  if file -b "$f" | grep -q 'Mach-O'; then
    macbins+=("$f")
  else
    note "skipping non-Mach-O binary $f ($(file -b "$f" | cut -d, -f1))"
  fi
done < <(find "$dist" -type f -perm -111 -name 'gty' -print0 2>/dev/null)

if [[ ${#macbins[@]} -eq 0 ]]; then
  note "FAIL: no Mach-O gty binary in $dist — the macOS build must be present and signed"
  fail=1
fi

for bin in ${macbins[@]+"${macbins[@]}"}; do
  note "checking signature of $bin"
  if ! codesign --verify --strict --verbose=1 "$bin" 2>&1; then
    note "FAIL: codesign --verify rejected $bin"
    fail=1
    continue
  fi
  info="$(codesign -d --verbose=2 "$bin" 2>&1 || true)"
  if ! grep -q 'flags=.*runtime' <<<"$info"; then
    note "FAIL: $bin is not signed with the hardened runtime (--options=runtime)"
    fail=1
  fi
  if grep -q 'Signature=adhoc' <<<"$info" || ! grep -q 'Authority=Developer ID Application' <<<"$info"; then
    note "FAIL: $bin is not signed with a Developer ID Application identity"
    fail=1
  fi
done

if [[ $fail -ne 0 ]]; then
  note "release-check: FAILED — the release must not be published."
  exit 1
fi
note "release-check: PASS"
