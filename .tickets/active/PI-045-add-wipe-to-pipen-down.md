---
id: PI-045
github_issue: 45
github_url: https://github.com/caktus/pipen/issues/45
last_synced: "2026-12-08T04:14:13.254559+00:00"
synced_hash: 48ffa8cbda80b1f97997aa0f87ddde59aff2a1d2b6591633de3a4fa700be9c20
title: Add --wipe to pipen down
type: Feature
assignee: "@me"
labels:
  - phase/draft
context:
  relates_to: []
---

As a developer, I want `pipen down` to take a `--wipe` option that deletes my home PVC along with the pen, so that I can remove my data and reclaim storage without asking an admin.

Today `pipen down` leaves the `<name>-home` PVC and its data behind; the dev Role deliberately has no pvc delete, and wiping is an admin kubectl step. The wipe must also work when the pen is already deleted, so the CLI cannot rely on the Pen CR still existing.

### To Do

- Confirm the wipe path: pvc delete granted in the dev Role versus an operator-mediated delete, and how it keeps working after the Pen CR is gone
- Decide the destructive-action guard for the flag (plain flag versus a confirm step)

## AC

- [ ] `pipen down <name> --wipe` deletes the pen and the `<name>-home` PVC
- [ ] `pipen down <name> --wipe` succeeds when the pen is already deleted (idempotent, no error)
- [ ] `pipen down <name>` without `--wipe` prints the copy-pastable `pipen down <name> --wipe` command
- [ ] The dev token can delete only PVCs in its own namespace
