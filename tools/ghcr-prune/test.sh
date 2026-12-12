#!/usr/bin/env bash
# Fixture test for select-versions.jq.
#
# Runs the selection program against the committed JSON fixtures. The
# fixtures mirror the shape of the GitHub packages REST API (an array of
# version objects per page). jq only, no network. Exits nonzero on any
# wrong output.
#
# Usage: bash tools/ghcr-prune/test.sh
set -euo pipefail

dir=$(cd "$(dirname "$0")" && pwd)
program="${dir}/select-versions.jq"
fixtures="${dir}/fixtures"
fail=0

run_case() {
  local name="$1" expected="$2" actual
  shift 2
  if ! actual=$(jq -rs -f "$program" "$@"); then
    echo "FAIL: ${name}: jq exited nonzero" >&2
    fail=1
    return 0
  fi
  if [ "$actual" != "$expected" ]; then
    echo "FAIL: ${name}" >&2
    echo "--- expected ---" >&2
    if [ -n "$expected" ]; then printf '%s\n' "$expected" >&2; fi
    echo "--- actual ---" >&2
    if [ -n "$actual" ]; then printf '%s\n' "$actual" >&2; fi
    fail=1
  else
    echo "ok: ${name}"
  fi
}

# 16 date-tagged versions plus a latest-only version: exactly the 2
# oldest date tags are selected.
expected=$(cat <<'EOF'
20261102-pi1.6.0-000000000002 2
20261101-pi1.6.0-000000000001 1
EOF
)
run_case "deletes the 2 oldest of 16 date tags" \
  "$expected" "${fixtures}/over-retained.json"

# 15 date tags: the version tagged both a date tag and latest is the
# newest, so it is kept. The latest-only version and the version without
# a date tag are never selected. Only the oldest date tag goes.
expected=$(cat <<'EOF'
20261101-pi1.6.0-000000000104 104
EOF
)
run_case "keeps the date+latest version; never selects latest-only or dateless versions" \
  "$expected" "${fixtures}/mixed.json"

# The same version list split over two pages: the slurped pages (add //
# []) select the 5 oldest date tags of 19.
expected=$(cat <<'EOF'
20261121-pi1.6.0-000000002002 2002
20261120-pi1.6.0-000000002001 2001
20261119-pi1.6.0-000000001004 1004
20261118-pi1.6.0-000000001002 1002
20261117-pi1.6.0-000000001001 1001
EOF
)
run_case "slurps two pages into one selection" \
  "$expected" "${fixtures}/page-a.json" "${fixtures}/page-b.json"

# No version carries a date tag: the output is empty.
run_case "selects nothing when no version has a date tag" \
  "" "${fixtures}/no-date-tags.json"

if [ "$fail" -ne 0 ]; then
  echo "ghcr-prune fixture test: FAIL" >&2
  exit 1
fi
echo "ghcr-prune fixture test: all cases passed"
