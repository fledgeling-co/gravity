#!/usr/bin/env bash
# Build gty and drive it through every TUI scenario, writing colour screenshots
# and text dumps to OUT (default: a temp dir). Exits non-zero if any on-screen
# expectation fails. Needs Python 3 and network access once to install the
# hash-pinned dependencies from requirements.txt into a private venv.
#
#   scripts/tui-shots/run.sh [OUT] [scenario.json ...]
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
repo="$(cd "$here/../.." && pwd)"
out="${1:-$(mktemp -d "${TMPDIR:-/tmp}/gty-shots.XXXXXX")}"
shift || true

bin_dir="$(mktemp -d "${TMPDIR:-/tmp}/gty-bin.XXXXXX")"
venv_tmp=""
cleanup() {
  rm -rf "$bin_dir"
  if [ -n "$venv_tmp" ]; then
    rm -rf "$venv_tmp"
  fi
}
trap cleanup EXIT

if [ -n "${GTY_SHOTS_VENV:-}" ]; then
  venv="$GTY_SHOTS_VENV"
elif [ -n "${XDG_CACHE_HOME:-}" ]; then
  venv="$XDG_CACHE_HOME/gravity/tui-shots-venv"
elif [ -n "${HOME:-}" ]; then
  venv="$HOME/.cache/gravity/tui-shots-venv"
else
  venv_tmp="$(mktemp -d "${TMPDIR:-/tmp}/gty-shots-venv.XXXXXX")"
  venv="$venv_tmp"
fi

req_file="$here/requirements.txt"
if command -v sha256sum >/dev/null 2>&1; then
  req_hash="$(sha256sum "$req_file" | awk '{print $1}')"
else
  req_hash="$(shasum -a 256 "$req_file" | awk '{print $1}')"
fi
stamp_file="$venv/.requirements.sha256"

if [ ! -x "$venv/bin/python" ] || [ ! -f "$stamp_file" ] || [ "$(cat "$stamp_file")" != "$req_hash" ]; then
  (
    umask 077
    mkdir -p "$(dirname "$venv")"
    python3 -m venv --clear "$venv"
    "$venv/bin/pip" install --require-hashes -q -r "$req_file"
    printf '%s\n' "$req_hash" >"$stamp_file"
  )
fi

bin="$bin_dir/gty"
(cd "$repo" && go build -o "$bin" ./cmd/gty)
python3 "$here/gen_scenarios.py" >/dev/null
if [ "$#" -gt 0 ]; then
  scenarios=("$@")
else
  scenarios=("$here"/scenarios/*.json)
fi
"$venv/bin/python" "$here/drive.py" "$bin" "${scenarios[@]}" "$out"
echo "screenshots: $out"
