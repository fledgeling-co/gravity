#!/usr/bin/env bash
# Build a signed, notarized, stapled macOS .dmg for gty (ENG-5, SEC-5): sign the
# binary with the Developer ID Application identity and the hardened runtime,
# wrap it in a .dmg, sign the .dmg, submit it to Apple notarization with
# `xcrun notarytool`, require an `Accepted` verdict, staple the ticket, and
# verify with spctl --assess + xcrun stapler validate. A bare CLI binary cannot
# be stapled (stapler error 73), so the .dmg is the stapleable,
# offline-verifiable artifact the release ships.
#
# Usage: make-macos-dmg.sh <gty-binary> <output.dmg>
# Environment:
#   SIGN_IDENTITY            the Developer ID Application identity (required),
#                            e.g. "Developer ID Application: Example Org (TEAMID1234)"
# Notarization credentials (exactly one form is required):
#   NOTARY_KEY_PATH          App Store Connect API key (.p8) path, with
#   NOTARY_KEY_ID            its key ID and
#   NOTARY_ISSUER_ID         its issuer UUID (the CI form; see release.yml), or
#   NOTARY_KEYCHAIN_PROFILE  a profile saved locally with
#                            `xcrun notarytool store-credentials <profile>`
set -euo pipefail

bin="${1:?usage: make-macos-dmg.sh <gty-binary> <output.dmg>}"
out="${2:?usage: make-macos-dmg.sh <gty-binary> <output.dmg>}"
identity="${SIGN_IDENTITY:?set SIGN_IDENTITY to the Developer ID Application identity}"

if [[ "$(uname -s)" != "Darwin" ]]; then
  echo "make-macos-dmg: must run on macOS (codesign/notarytool/stapler)" >&2
  exit 2
fi

notary_auth=()
if [[ -n "${NOTARY_KEY_PATH:-}" || -n "${NOTARY_KEY_ID:-}" || -n "${NOTARY_ISSUER_ID:-}" ]]; then
  if [[ -z "${NOTARY_KEY_PATH:-}" || -z "${NOTARY_KEY_ID:-}" || -z "${NOTARY_ISSUER_ID:-}" ]]; then
    echo "make-macos-dmg: NOTARY_KEY_PATH, NOTARY_KEY_ID and NOTARY_ISSUER_ID must all be set together" >&2
    exit 2
  fi
  if [[ ! -s "$NOTARY_KEY_PATH" ]]; then
    echo "make-macos-dmg: notary API key $NOTARY_KEY_PATH is missing or empty" >&2
    exit 2
  fi
  notary_auth=(--key "$NOTARY_KEY_PATH" --key-id "$NOTARY_KEY_ID" --issuer "$NOTARY_ISSUER_ID")
elif [[ -n "${NOTARY_KEYCHAIN_PROFILE:-}" ]]; then
  notary_auth=(--keychain-profile "$NOTARY_KEYCHAIN_PROFILE")
else
  echo "make-macos-dmg: no notarization credentials; set NOTARY_KEY_PATH/NOTARY_KEY_ID/NOTARY_ISSUER_ID or NOTARY_KEYCHAIN_PROFILE" >&2
  exit 2
fi

stage="$(mktemp -d "${TMPDIR:-/tmp}/gty-dmg.XXXXXX")"
trap 'rm -rf "$stage"' EXIT
mkdir "$stage/root"
cp "$bin" "$stage/root/gty"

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
      wait "$pid" 2>/dev/null || true
      echo "make-macos-dmg: '$1' exceeded ${secs}s and was killed" >&2
      return 124
    fi
    sleep 1; waited=$((waited + 1))
  done
  wait "$pid"
}

echo "signing the binary with a hardened runtime"
codesign --force --timestamp --options=runtime --sign "$identity" "$stage/root/gty"

echo "building the dmg"
mkdir -p "$(dirname "$out")"
rm -f "$out"
if ! run_with_timeout 120 hdiutil create -volname "Gravity" -srcfolder "$stage/root" -ov -format UDZO "$out"; then
  echo "make-macos-dmg: hdiutil did not finish; cannot build the dmg" >&2
  exit 1
fi

echo "signing the dmg"
codesign --force --timestamp --sign "$identity" "$out"

echo "notarizing the dmg"
result="$stage/notary.json"
if ! xcrun notarytool submit "$out" "${notary_auth[@]}" --wait --timeout 1h --output-format json >"$result"; then
  echo "make-macos-dmg: notarytool submit failed:" >&2
  cat "$result" >&2
  exit 1
fi
status="$(plutil -extract status raw -o - "$result" 2>/dev/null || true)"
if [[ "$status" != "Accepted" ]]; then
  echo "make-macos-dmg: notarization verdict is '${status:-unknown}', not Accepted" >&2
  cat "$result" >&2
  sub_id="$(plutil -extract id raw -o - "$result" 2>/dev/null || true)"
  if [[ -n "$sub_id" ]]; then
    xcrun notarytool log "$sub_id" "${notary_auth[@]}" >&2 || true
  fi
  exit 1
fi

echo "stapling the ticket"
xcrun stapler staple "$out"

echo "verifying (SEC-5)"
spctl --assess --type open --context context:primary-signature -vv "$out"
xcrun stapler validate "$out"
echo "make-macos-dmg: $out is signed, notarized and stapled"
