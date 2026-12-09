---
id: PI-050
github_issue: 50
github_url: https://github.com/caktus/pipen/issues/50
last_synced: "2026-12-09T03:54:20.982312+00:00"
synced_hash: f2f379314be6dc3b0ac2209e95fd84a3567541ac932523559fb37c9241d94fcc
title: Give the e2e cluster a Block volume so the pen e2e runs Ready
type: Task
assignee: "@me"
labels:
  - phase/draft
context:
  relates_to:
    - PI-048
---

As a pipen developer, I want the e2e job to run a Ready pen on a real block disk, so that the pause, resume, resize and ingress paths are tested against real storage.

PI-048 moved pen storage to a Block-mode PVC. The e2e cluster (kind) cannot provide a Block volume: local-path (the kind provisioner) is Filesystem-only, and k8s 1.35 has no in-tree block PV source. The in-tree hostPath plugin has no block mapper at all (verified live: the kubelet answers "FindMapperPluginBySpec failed to find BlockVolumeMapper plugin" for both hostPath File and hostPath BlockDevice). So the e2e pen never becomes Ready, and the job asserts the block wiring at the API level instead (PVC volumeMode, the pod volumeDevices entry, the "persist PVC not bound" pen status). The in-pen disk behavior (format, mount, grow, persistence) is proven by the CI boot probe, which gives the pen image a real loop device.

### To Do

- Work out why the kind-node kubelet did not register the minimal static CSI driver (tools/e2e-block-csi) in local probing: the registration socket exists and the registrar ran, but the kubelet shows no driver activity. A/B against a stock csi-driver-host-path needs a working image tag first
- Once the driver registers: wire the driver and a loop device into the e2e job and restore the Ready-pen steps (pod Ready, the ingress hostname, the cpu/memory resize, the credentials Ready check, the resume Ready check)
- Decide the disk-resize e2e: a static loop volume cannot expand. Options: assert the grow stamp and let the pen fail on the stall timeout, or give the driver a controller expand

## AC

- [ ] The e2e pen reaches Ready on a real block volume
- [ ] The pause, resume, resize and ingress e2e steps run again
- [ ] The e2e asserts the persist PVC is Bound

<!-- tickets:research -->

Evidence from the PI-048 review pass (local kind cluster, stock kindest/node v1.35.8, kind 0.33.0):

- File-backed Block PV (hostPath type File): the pod stays in ContainerCreating; kubelet logs "FindMapperPluginBySpec failed to find BlockVolumeMapper plugin. Volume plugin is nil."
- Loop-backed Block PV (hostPath type BlockDevice): the same error. In-tree hostPath has no block mapper in k8s 1.35, so no hostPath shape works
- The plan's original static file PV also used `kind exec`, which is not a kind command (the kind CLI has no exec subcommand); the kind node is a docker container and `docker exec <node>` is the way in
- tools/e2e-block-csi (a minimal static block CSI driver, ~150 lines, committed with PI-048) builds and serves the CSI socket, and a csi-node-driver-registrar sidecar writes its registration socket. The kind-node kubelet never registered the driver in local probing. The A/B with the stock csi-driver-host-path was inconclusive (image tag not found)
- The kind node image has /usr/sbin/losetup and working loop devices; it has no mknod or mkfs
