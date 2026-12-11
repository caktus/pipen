---
id: PI-045
github_issue: 45
github_url: https://github.com/caktus/pipen/issues/45
last_synced: "2026-12-11T22:10:41.873394+00:00"
synced_hash: 68f04b3a31c28fb16aaedee209c5c8e0e97cd45cb842f764c3e51091cbf4c32c
title: Add --wipe to pipen down
type: Feature
assignee: "@me"
labels:
  - priority/p2
  - phase/in-progress
context:
  relates_to: []
---

As a developer, I want `pipen down` to take a `--wipe` option that deletes my persist PVC along with the pen, so that I can remove my data and reclaim storage without asking an admin.

Today `pipen down` leaves the `<name>-persist` PVC and its data behind; the dev Role deliberately has no pvc delete, and wiping is an admin kubectl step. The wipe must also work when the pen is already deleted, so the CLI cannot rely on the Pen CR still existing.

### To Do

- Grant the dev Role pvc delete in its own namespace (charts/dev-namespace role.yaml) and implement the CLI-side delete in `pipen down --wipe`. The idempotency AC (works after the Pen CR is gone) rules out an operator- or CR-mediated wipe
- Decide the destructive-action guard for the flag (plain flag versus a confirm step)

## AC

- [ ] `pipen down <name> --wipe` deletes the pen and the `<name>-persist` PVC
- [ ] `pipen down <name> --wipe` succeeds when the pen is already deleted (idempotent, no error)
- [ ] `pipen down <name>` without `--wipe` prints the copy-pastable `pipen down <name> --wipe` command
- [ ] The dev token can delete only PVCs in its own namespace
