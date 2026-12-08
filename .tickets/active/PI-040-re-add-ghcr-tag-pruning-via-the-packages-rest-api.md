---
id: PI-040
github_issue: 40
github_url: https://github.com/caktus/pipen/issues/40
last_synced: "2026-12-08T01:40:23.053113+00:00"
synced_hash: 0f92b29ee3bcf373b61948176527322c57aa816ba0e112bc6f9cef84577de688
title: Re-add GHCR tag pruning via the packages REST API
type: Feature
assignee: "@me"
labels:
  - priority/p3
  - phase/plan-ready
context:
  relates_to: []
---

As a maintainer of the pipen images, I want the publish workflows to delete old date-tagged versions through the GitHub packages REST API, so that date tags do not accumulate forever on GHCR.

The registry-API prune steps were removed in #38 because GHCR does not implement manifest deletion. Date tags now accumulate on both public packages. The GitHub docs confirm a supported path: a workflow that publishes a package holds the package admin role and can delete package _versions_ through the REST API.

### To Do

- Implement the prune step with the packages REST API (list versions, keep the 14 newest date tags, delete the rest by version id); the plan section has the details
- Verify the delete path on a changed push to main, since the dev machine has no package permissions and cannot test it

## AC

- [ ] On a publish run with a changed image, the versions older than the 14 newest date tags are deleted and the job is green
- [ ] The version tagged `latest` is never deleted, and versions without a date tag are never touched
- [ ] The workflow headers and the README state the keep-14 retention again

<!-- tickets:research -->

Findings from the December 2026 CI failures (publish and publish-operator on main, plus the branch runs for #36 and #38).

- **GHCR's registry (distribution) API has no DELETE.** Every DELETE -- tag, image index, and plain manifest -- returns `UNSUPPORTED: The operation is unsupported.`, even with a token that pushed successfully seconds earlier (run 47954106370: child-manifest delete `sha256:8037fb...` on `ghcr.io/caktus/pipen-operator`). DELETE is optional in the registry HTTP API v2 spec, and GHCR does not implement it. No crane-based prune can ever work.
- **Date tags point at an OCI image index, not a plain manifest**: buildx pushes the platform manifest plus a build attestation (verified by anonymous manifest GET on `20261123` in both packages). This was a red herring: the UNSUPPORTED error is not index-specific.
- **The supported delete path is the GitHub packages REST API** (docs: _Deleting and restoring a package_):
  - `GET /orgs/caktus/packages/container/<name>/versions` (paginated; each version has `id` and `metadata.container.tags`).
  - `DELETE /orgs/caktus/packages/container/<name>/versions/<id>` (returns 202, asynchronous).
  - Public packages: a version may be deleted if it has fewer than 5,000 downloads. Our internal images are far below that.
  - A GitHub Actions workflow may use `GITHUB_TOKEN` for this: "If your workflow publishes a package, the admin role is granted by default to the repository where the workflow is stored." Both publish workflows publish their own package and already declare `packages: write`.
  - Deleting and restoring packages via Actions is a **public preview** per the docs. Deletions are restorable for **30 days**, which bounds the blast radius of a bug.
- **What the dev machine can and cannot test**: the broker token scope is `contents:write issues:write pull_requests:write workflows:write metadata:read`; a raw exchange requesting `packages:write` is refused by the broker policy ("forbidden by policy"). The App token cannot trigger `workflow_dispatch` (needs `actions:write`; gets 403 "Resource not accessible by integration"). So the delete path is only verifiable in a real workflow run on main.
- **The selection logic is drafted and fixture-tested**: per version, take the max tag matching `^[0-9]{8}` from `metadata.container.tags`, drop versions without one, sort descending, keep 14, delete the rest. A `latest`-only version is never selected. A first full draft of the step was written and reverted on the #38 branch; it contained a jq syntax bug (a missing closing paren in `select(test("^[0-9]{8}"))`), so re-verify the jq program in isolation before committing.

Sources: docs.github.com/en/packages/learn-github-packages/deleting-and-restoring-a-package, live registry manifest GETs, CI run logs 47938605762, 47937412001, 47954106370, 47954106454.

<!-- tickets:approaches -->

Options considered for old-tag cleanup on GHCR:

- **crane DELETE via the registry API** -- dead end. GHCR does not implement DELETE (see research).
- **No pruning** -- the current state after #38. Simplest, CI green; tags accumulate on changed days (about 4 per package per month).
- **Manual deletes in the UI** -- org Packages page, per version. Fine as a one-time cleanup of the accumulated backlog, not a steady state.
- **REST version delete in the publish workflow (recommended)** -- the only supported automated path. About 30 lines of curl and jq per workflow. The 30-day restore window limits the damage of a bug, and the step runs only on changed pushes, so it exercises the delete path rarely and predictably.

<!-- tickets:plan -->

1. In `.github/workflows/publish.yml` and `.github/workflows/publish-operator.yml`, after "Push the date tag and latest" (same `if: env.changed == 'true'`), add a "Prune date tags (keep the 14 newest)" step that:
   - Sets `pkg="${IMAGE##*/}"` and paginates `GET https://api.github.com/orgs/caktus/packages/container/${pkg}/versions?per_page=100&page=N` with `Authorization: Bearer ${GITHUB_TOKEN}` and `Accept: application/vnd.github+json`, appending each page to a temp file until a page returns fewer than 100 items.
   - Selects with jq over the slurped pages (`add // []`): per version, the max of `(.metadata.container.tags // [])[]` matching `^[0-9]{8}`; drop versions without one; `sort_by(.tag) | reverse`; `.[14:]`; print `<tag> <id>` per line.
   - For each line: `curl -fsSL -X DELETE .../versions/<id>` with the same headers, then `sleep 1`.
   - Restores the keep-14 wording in the workflow headers and in README Admins steps 1 and 2.
2. Verify before merging: `bash -n` on the step, a fixture test of the jq selection (over-retained versions, a latest-only version, two pages), pre-commit. The jq program must be tested in isolation; the reverted draft had a missing paren that only a direct `jq` run caught.
3. Merge, then watch the next publish run with a changed image. The first deletes are the 4+ oldest tags per package, which doubles as the backlog cleanup. If a version has more than 5,000 downloads the DELETE returns 422 and the job fails red; in that case skip that version in the selection or delete it in the UI.
