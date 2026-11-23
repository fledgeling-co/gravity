#!/usr/bin/env bash
# Build a signed, notarized, stapled macOS .dmg for gty (ENG-5, SEC-5). This is
# the exact chain verified by hand on 2026-11-23: sign the binary with the
# Developer ID Application identity and the hardened runtime, wrap it in a .dmg,
# sign the .dmg, submit it to Apple notarization, staple the ticket, and verify
# with spctl --assess + xcrun stapler validate. A bare CLI binary cannot be
# stapled (stapler error 73), so the .dmg is the stapleable, offline-verifiable
# artifact the release ships.
#
# Usage: make-macos-dmg.sh <gty-binary> <output.dmg>
# Environment:
#   SIGN_IDENTITY   the Developer ID Application identity (required),
#                   e.g. "Developer ID Application: Luke Rhodes (H4HGFL52W7)"
#   ASC_PROFILE     the asc profile used for notarization (default: luke-rhodes)
set -euo pipefail

bin="${1:?usage: make-macos-dmg.sh <gty-binary> <output.dmg>}"
out="${2:?usage: make-macos-dmg.sh <gty-binary> <output.dmg>}"
identity="${SIGN_IDENTITY:?set SIGN_IDENTITY to the Developer ID Application identity}"
profile="${ASC_PROFILE:-luke-rhodes}"

if [[ "$(uname -s)" != "Darwin" ]]; then
  echo "make-macos-dmg: must run on macOS (codesign/notarytool/stapler)" >&2
  exit 2
fi

stage="$(mktemp -d)"
trap 'rm -rf "$stage"' EXIT
cp "$bin" "$stage/gty"

# run_with_timeout <seconds> <cmd...>: macOS has no coreutils `timeout`, and
# `hdiutil create -srcfolder` can hang on disk-arbitration in a headless or
# contended environment. Bounding it means a hung image build fails the release
# fast rather than wedging it.
run_with_timeout() {
  local secs="$1"; shift
  "$@" &
  local pid=$!
  local waited=0
  while kill -0 "$pid" 2>/dev/null; do
    if (( waited >= secs )); then
      kill -TERM "$pid" 2>/dev/null; sleep 1; kill -KILL "$pid" 2>/dev/null
      echo "make-macos-dmg: '$1' exceeded ${secs}s and was killed" >&2
      return 124
    fi
    sleep 1; (( waited++ ))
  done
  wait "$pid"
}

echo "signing the binary with a hardened runtime"
codesign --force --timestamp --options=runtime --sign "$identity" "$stage/gty"

echo "building the dmg"
rm -f "$out"
if ! run_with_timeout 120 hdiutil create -volname "Gravity" -srcfolder "$stage" -ov -format UDZO "$out"; then
  echo "make-macos-dmg: hdiutil did not finish; cannot build the dmg" >&2
  exit 1
fi

echo "signing the dmg"
codesign --force --timestamp --sign "$identity" "$out"

echo "notarizing the dmg"
asc --profile "$profile" notarization submit --file "$out" --wait

echo "stapling the ticket"
xcrun stapler staple "$out"

echo "verifying (SEC-5)"
spctl --assess --type open --context context:primary-signature -vv "$out"
xcrun stapler validate "$out"
echo "make-macos-dmg: $out is signed, notarized and stapled"
