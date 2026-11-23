#!/usr/bin/env bash
# Print every PRD requirement ID (one per line, unique). This defines the
# worklist for the goal gate: a requirement exists iff it appears here.
set -euo pipefail
PRD="${1:-docs/prd.md}"
P='TUI|AUTH|MODEL|LOOP|EDIT|EXT|CTX|EVAL|CLI|TOOL|SHELL|PROMPT|ENG|WS|SESS|SBX|POL|GAPI|CFG|SEC|ERR|AGENT|PLAN|LOG|GIT|COPY|VER|PERF'
{
  grep -oE "(${P})-[0-9]+[a-z]?" "$PRD"
  grep -oE "(${P})-[0-9]+\.\.[0-9]+" "$PRD" | while read -r r; do
    pre=${r%-*}; nums=${r##*-}; lo=${nums%%..*}; hi=${nums##*..}
    for ((n=lo; n<=hi; n++)); do echo "${pre}-${n}"; done
  done
} | sort -u
