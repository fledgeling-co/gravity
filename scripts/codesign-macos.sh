#!/usr/bin/env bash
# Developer ID codesign hook for GoReleaser builds (ENG-5, SEC-5).
#
# Usage: codesign-macos.sh <binary> <goos>
#
# GoReleaser calls this as a post hook for every per-target build and for the
# universal macOS binary, BEFORE archives, checksums and SBOMs are produced, so
# every Mach-O gty that ends up in dist/ or in a release archive carries a
# Developer ID Application signature with the hardened runtime and a secure
# timestamp. Non-darwin targets (Linux ELF) are not Mach-O and are left as-is.
#
# Environment:
#   APPLE_DEVELOPER_ID  the Developer ID Application identity (required for
#                       darwin targets; the release fails without it rather than
#                       shipping an unsigned macOS binary)
set -euo pipefail

bin="${1:?usage: codesign-macos.sh <binary> <goos>}"
goos="${2:?usage: codesign-macos.sh <binary> <goos>}"

if [[ "$goos" != "darwin" ]]; then
  exit 0
fi

identity="${APPLE_DEVELOPER_ID:-}"
if [[ -z "$identity" ]]; then
  echo "codesign-macos: APPLE_DEVELOPER_ID is empty; refusing to ship an unsigned macOS binary ($bin)" >&2
  exit 1
fi
if [[ "$(uname -s)" != "Darwin" ]]; then
  echo "codesign-macos: darwin target $bin must be signed on a macOS host (codesign)" >&2
  exit 1
fi
if ! file -b "$bin" | grep -q 'Mach-O'; then
  echo "codesign-macos: $bin is not a Mach-O binary ($(file -b "$bin"))" >&2
  exit 1
fi

codesign --force --timestamp --options=runtime --sign "$identity" "$bin"
codesign --verify --strict --verbose=1 "$bin"
