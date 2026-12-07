---
id: PI-030
github_issue: 30
github_url: https://github.com/caktus/pipen/issues/30
last_synced: "2026-12-07T21:14:07.757192+00:00"
synced_hash: 24353c5e101e23e1e2ba61a5d96acc38b432534a4d920d7b982be304b5ef2d33
title: Roll the broker pod on config change
type: Task
assignee: "@me"
labels:
  - phase/plan-ready
context:
  relates_to:
    - PI-027
---

As an operator, I want the broker pod to restart when its configuration changes, so that a helm upgrade applies new policies, callers, or app ids without a manual step.

The Deployment mounts the chart-owned `gh-token-broker-config` ConfigMap but carries no checksum annotation on the pod template, and the broker reads its config (and the mounted App key) only at startup. A values change therefore upgrades the ConfigMap and leaves the old pod serving the old config until someone runs `kubectl rollout restart` — this bit a consuming cluster (caktus/hosted-llm) twice in one day: an app-id change and a policy change both needed manual restarts to take effect. The same gap applies to App key rotation, which only swaps the external Secret the chart mounts.

### To Do

- Add a `checksum/config` pod-template annotation over the rendered broker config so any config change rolls the Deployment
- Add a `podAnnotations` values passthrough (and document it) so the operator can force a rollout when the external App-key Secret is rotated

## AC

- [ ] A values change that alters the rendered config (e.g. a policy condition or the app id) rolls the Deployment to a new pod with no manual restart
- [ ] A values change that leaves the rendered config untouched does not roll the pod (no churn)
- [ ] `podAnnotations` renders onto the pod template, and the chart README documents using it for App-key rotation
