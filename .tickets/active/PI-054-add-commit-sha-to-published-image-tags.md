---
id: PI-054
github_issue: 54
github_url: https://github.com/caktus/pipen/issues/54
last_synced: "2026-12-11T22:55:40.869811+00:00"
synced_hash: a70f0383a547eb3ea2be75f6002a08f9c9a51d49175c1d45c131818d1af4d495
title: Add commit SHA to published image tags
labels:
  - priority/p2
  - phase/in-progress
context:
  relates_to: []
---

As a cluster operator, I want every published pipen image tag to include the source commit SHA, so that a tag always refers to unique, immutable image content.

The publish workflows tag images by date (`YYYYMMDD`, `YYYYMMDD-pi<version>`). A second publish on the same day overwrites the tag in place, so a pin recorded in a deploy repo (the hosted-llm operator and dev-image pins) can silently point at different content than what was running at deploy time — and with `IfNotPresent` pull policy, re-pushed tags are invisible to the live fleet.

### To Do

- Decide the tag shape (short vs full SHA, position) for the `publish` and `publish-operator` workflows
- Assess the impact of the new tag format on deploy-side pins (hosted-llm herdr vars) and on the `pipen up --image` docs

## AC

- [ ] Every publish run pushes a tag containing the commit SHA the image was built from, so a tag never points at two different manifests
- [ ] `:latest` still tracks the newest build and the digest-compare gate still skips pushing unchanged content
- [ ] READMEs and docs showing example image tags are updated to the new format
