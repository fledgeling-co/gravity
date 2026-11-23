#!/usr/bin/env bash
# Release check (SEC-5). Gatekeeper, not codesign, decides whether a macOS binary
# will run: codesign --verify passes artifacts that spctl rejects. So this gate
# runs `spctl --assess --type execute` and `xcrun stapler validate` on every
# macOS binary in the release dir, and fails the release if any is not a
# notarized Developer ID artifact with its ticket stapled. On a non-macOS host
# the macOS checks are skipped with a stated reason rather than passing silently.
set -euo pipefail

dist="${1:-dist}"
if [[ ! -d "$dist" ]]; then
  echo "release-check: no dist directory at $dist" >&2
  exit 2
fi

fail=0

note() { printf '%s\n' "$*"; }

if [[ "$(uname -s)" != "Darwin" ]]; then
  note "release-check: not on macOS — spctl/stapler checks skipped (run the release on a macOS runner)."
  # Still verify the non-macOS deliverables exist.
fi

# Checksums must be present (ENG-5).
if [[ ! -f "$dist/checksums.txt" ]]; then
  note "FAIL: checksums.txt missing"
  fail=1
fi

# An SBOM must be present (ENG-5).
if ! ls "$dist"/*.sbom.spdx.json >/dev/null 2>&1; then
  note "FAIL: no SBOM (*.sbom.spdx.json) in $dist"
  fail=1
fi

# macOS Gatekeeper assessment (SEC-5), only where the tools exist.
if [[ "$(uname -s)" == "Darwin" ]]; then
  shopt -s nullglob
  macbins=()
  while IFS= read -r -d '' f; do macbins+=("$f"); done \
    < <(find "$dist" -type f -perm -111 -name 'gty' -print0 2>/dev/null)

  if [[ ${#macbins[@]} -eq 0 ]]; then
    note "FAIL: no macOS gty binary found in $dist to assess"
    fail=1
  fi

  for bin in "${macbins[@]}"; do
    note "assessing $bin"
    if ! spctl --assess --type execute -vv "$bin" 2>&1; then
      note "FAIL: spctl --assess rejected $bin (not notarized Developer ID)"
      fail=1
    fi
    if ! xcrun stapler validate "$bin" 2>&1; then
      note "FAIL: xcrun stapler validate failed for $bin (notarization ticket not stapled)"
      fail=1
    fi
  done
fi

if [[ $fail -ne 0 ]]; then
  note "release-check: FAILED — the release must not be published."
  exit 1
fi
note "release-check: PASS"
