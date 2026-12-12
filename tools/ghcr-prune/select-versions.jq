# Select the package versions to delete.
#
# Input (read with jq -rs): one value per fetched page. Each page is an
# array of version objects from
# GET https://api.github.com/orgs/<org>/packages/container/<name>/versions
#
# Output: one line per version to delete: "<date-tag> <version-id>"
#
# The date tag of a version is its newest tag that starts with an
# 8-digit UTC date (YYYYMMDD). This covers all published tag shapes:
# YYYYMMDD, YYYYMMDD-pi<pi-version>, and YYYYMMDD-pi<pi-version>-<sha>.
# Versions without such a tag are never selected. This keeps the version
# tagged only latest safe, and the 14 newest date tags safe. The caller
# deletes the rest.
add // []
| map({
    id: .id,
    tag: ((.metadata.container.tags // [])
      | map(select(test("^[0-9]{8}")))
      | max)
  })
| map(select(.tag != null))
| sort_by(.tag)
| reverse
| .[14:]
| .[]
| "\(.tag) \(.id)"
