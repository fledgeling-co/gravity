#!/usr/bin/env bash
# Build gty and drive it through every TUI scenario, writing colour screenshots
# and text dumps to OUT (default: a temp dir). Exits non-zero if any on-screen
# expectation fails. Needs Python 3 and network access once to install pyte and
# Pillow into a private venv.
#
#   scripts/tui-shots/run.sh [OUT] [scenario.json ...]
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
repo="$(cd "$here/../.." && pwd)"
out="${1:-$(mktemp -d -t gty-shots)}"
shift || true
venv="${GTY_SHOTS_VENV:-${TMPDIR:-/tmp}/gty-shots-venv}"
if [ ! -x "$venv/bin/python" ]; then
  python3 -m venv "$venv"
  "$venv/bin/pip" install -q pyte pillow
fi
bin="$(mktemp -d -t gty-bin)/gty"
(cd "$repo" && go build -o "$bin" ./cmd/gty)
python3 "$here/gen_scenarios.py" >/dev/null
if [ "$#" -gt 0 ]; then
  scenarios=("$@")
else
  scenarios=("$here"/scenarios/*.json)
fi
"$venv/bin/python" "$here/drive.py" "$bin" "${scenarios[@]}" "$out"
echo "screenshots: $out"
