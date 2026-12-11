---
id: PI-055
github_issue: 55
github_url: https://github.com/caktus/pipen/issues/55
last_synced: "2026-12-11T22:09:10.064081+00:00"
synced_hash: 47c74cd5d902d1a5a75361e5d795d81c4282aa82249a474f340d14484c12cedb
title: Distinguish provisioning from stuck in the pen status
type: Bug
assignee: "@me"
labels:
  - priority/p1
  - phase/in-progress
context:
  relates_to: []
---

As a pen user, I want the pen status to say the persist PVC is still provisioning while it is, so that a healthy cluster does not look like a storage failure.

A fresh pen's persist PVC is unbound for the first seconds while the storage class provisions it. The operator reports that window with the message reserved for the stuck case (a Block-incapable storage class leaves the claim Pending forever): "persist PVC <name>-persist is not bound (its storage class may not provision block volumes); check its events". On a healthy cluster the PVC binds shortly after and the pen reaches Ready, but the message already told the user their storage class may be broken.

### To Do

- Decide how the operator distinguishes the transient from the stuck state (PVC creationTimestamp vs the injected clock, grace window size, wording for each state)
- Check the e2e wait for the "not bound" text against the grace window

## AC

- [ ] While the persist PVC has been unbound less than the grace window, the pen status says the PVC is provisioning
- [ ] When the persist PVC stays unbound past the grace window, the pen status says it is not bound and points at its events
- [ ] The e2e "pen names the unbound persist PVC" step still passes on the Block-incapable kind cluster

<!-- tickets:research -->
<!-- research: 2026-12-09, reported from a live cluster run -->

Reported run: `pipen up roots --size 50Gi` printed `Creating: persist PVC copelco-roots-persist is not bound (its storage class may not provision block volumes); check its events`, then the pen reached Ready and the CLI printed the ssh line.

Findings (all on origin/main, commit 3028ec7 "Refactor pen storage to a block disk (#49)"):

- The message is written by the operator, not the CLI: `operator/internal/pen/reconcile.go` (not-bound check, added in #49) returns `Creating` with that message on every reconcile pass where the persist PVC `Status.Phase != ClaimBound`, before sandbox conditions are mapped to Ready
- The first reconcile pass of any fresh pen always sees a just-created, unbound PVC (the operator creates the PVC and checks it in the same pass), so the message is written on every `pipen up` on every cluster, for as long as provisioning takes
- The Ready status is gated on the PVC being Bound: the reported pen reached Ready, which is only possible once the PVC bound. The storage class provisioned the 50Gi Block volume fine; the message was the transient provisioning window
- The message exists to diagnose the stuck case: a Block-incapable storage class leaves the claim Pending forever (the kind e2e cluster, where the e2e asserts this exact message, "The pen names the unbound persist PVC" in `.github/workflows/verify.yml`). README.md states a stuck "not bound" status "means the storage class does not support Block volumes"
- The e2e waits up to 60s (30 x 2s) for the "not bound" text, so a grace window for the provisioning wording must stay under that or the e2e wait must grow
- `growPVC` carries the same parenthetical in "disk resize refused" wording; it only fires on resize of an already-broken pen, so it is lower priority

Direction (open): use the PVC's creationTimestamp with the operator's injected clock. Under a grace window (candidate: 60s) say the PVC is provisioning; past it, keep the current stuck wording. Wording and window size are open.
