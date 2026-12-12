#!/usr/bin/env bash
# Delete the old date-tagged versions of one published GHCR package,
# keeping the 14 newest. The publish workflows call this step only on a
# changed push, so it runs rarely and deletes little.
#
# The registry (distribution) API has no DELETE on GHCR, so the step uses
# the GitHub packages REST API. The publishing workflow holds the package
# admin role, which allows version deletion. Deletions are restorable for
# 30 days in the GitHub UI.
#
# Env:
#   IMAGE        full image reference, for example ghcr.io/caktus/pipen
#   GITHUB_TOKEN the workflow token
#
# The selection program is select-versions.jq next to this script. It is
# tested by test.sh against committed fixtures.
set -euo pipefail

: "${GITHUB_TOKEN:?GITHUB_TOKEN is not set; the workflow step must provide it}"

org="caktus"
pkg="${IMAGE##*/}"
base="https://api.github.com/orgs/${org}/packages/container/${pkg}/versions"
dir=$(cd "$(dirname "$0")" && pwd)

pages=$(mktemp)
trap 'rm -f "$pages"' EXIT

# Fetch every page of the version list and append it to a file. Each page
# is one JSON array, so jq -s over the file yields an array of pages.
page=1
while :; do
  json=$(curl -fsSL \
    -H "Authorization: Bearer ${GITHUB_TOKEN}" \
    -H "Accept: application/vnd.github+json" \
    "${base}?per_page=100&page=${page}")
  jq -c . <<<"$json" >>"$pages"
  count=$(jq 'length' <<<"$json")
  if [ "$count" -lt 100 ]; then
    break
  fi
  page=$((page + 1))
  # Guard against a misbehaving API: stop if the list does not end
  # after 100 pages.
  if [ "$page" -gt 100 ]; then
    echo "error: version list did not end after 100 pages" >&2
    exit 1
  fi
done

selects=$(jq -rs -f "${dir}/select-versions.jq" "$pages")
if [ -z "$selects" ]; then
  echo "no date tags beyond the 14 newest; nothing to delete"
  exit 0
fi

while read -r tag id; do
  code=$(curl -s -o /dev/null -w '%{http_code}' -X DELETE \
    -H "Authorization: Bearer ${GITHUB_TOKEN}" \
    -H "Accept: application/vnd.github+json" \
    "${base}/${id}")
  case "$code" in
    2??)
      echo "deleted ${tag} (version ${id})"
      ;;
    422)
      # GitHub refuses to delete a version with 5,000 or more
      # downloads. Warn and continue: a person can delete the version
      # in the GitHub UI.
      echo "warning: ${tag} (version ${id}) refused deletion with 422; delete it in the GitHub UI"
      ;;
    *)
      echo "error: delete of ${tag} (version ${id}) returned HTTP ${code}" >&2
      exit 1
      ;;
  esac
  sleep 1
done <<<"$selects"
