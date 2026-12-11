---
id: PI-050
github_issue: 50
github_url: https://github.com/caktus/pipen/issues/50
last_synced: "2026-12-11T22:54:42.768171+00:00"
synced_hash: 92378a4cb4550cb2bb99b40a102a352b1a1f051d2b9289f8c22e1821762fa366
title: Give the e2e cluster a Block volume so the pen e2e runs Ready
type: Task
assignee: "@me"
labels:
  - priority/p2
  - phase/in-progress
context:
  relates_to:
    - PI-048
---

As a pipen developer, I want the e2e job to run a Ready pen on a real block disk, so that the pause, resume, resize and ingress paths are tested against real storage.

PI-048 moved pen storage to a Block-mode PVC. The e2e cluster (kind) cannot provide a Block volume: local-path (the kind provisioner) is Filesystem-only, and k8s 1.35 has no in-tree block PV source. The in-tree hostPath plugin has no block mapper at all (verified live: the kubelet answers "FindMapperPluginBySpec failed to find BlockVolumeMapper plugin" for both hostPath File and hostPath BlockDevice). So the e2e pen never becomes Ready, and the job asserts the block wiring at the API level instead (PVC volumeMode, the pod volumeDevices entry, the "persist PVC not bound" pen status). The in-pen disk behavior (format, mount, grow, persistence) is proven by the CI boot probe, which gives the pen image a real loop device.

### To Do

Work in this order; each step is independently verifiable.

1. Spike: get the minimal static CSI driver (tools/e2e-block-csi) registering on the kind node. In local probing the registration socket exists and the registrar ran, but the kubelet shows no driver activity. A/B against a stock csi-driver-host-path needs a working image tag first. Record the finding in the research section
2. Wire the driver and a loop device into the e2e job in verify.yml: build the driver image from tools/e2e-block-csi/Dockerfile, create the loop device on the kind node (docker exec), create the CSIDriver object and a static PV
3. Restore the Ready-pen steps: pod Ready wait, the ingress hostname assert, the credentials Ready check, the resume Ready check, and the cpu/memory resize step
4. Decide the disk-resize e2e: a static loop volume cannot expand. Options: assert the grow stamp and let the pen fail on the stall timeout, or give the driver a controller expand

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

Spike result (2026-12-11, throwaway kind cluster from devenv/kind.yaml, kindest/node v1.35.8, kind 0.33.0, docker 29):

- Root cause of the missing registration: the k8s 1.35 kubelet watches /var/lib/kubelet/plugins_registry for CSI registration sockets. The kubelet source (pkg/kubelet/kubeletconfig/defaults.go) sets the registration dir to plugins_registry, and the plugins dir now holds per-driver data only. The local probing wrote the registration socket to /var/lib/kubelet/plugins, so the kubelet never saw it. There was no CSINode entry and no kubelet log line
- Second trap: the new node-driver-registrar (v2.9.0 and later, including v2.17.0 and v2.18.0) defaults --plugin-registration-path to /registration inside the container and dropped --csi-driver-name (the driver name comes from GetPluginInfo). A pod spec that assumes the old default (host /var/lib/kubelet/plugins) registers nowhere, with no error
- Fix, verified on the node: mount hostPath /var/lib/kubelet/plugins_registry (DirectoryOrCreate) into the registrar container at /registration, and run registrar v2.18.0 with only --csi-address and --kubelet-registration-path. The kubelet log then shows "Register new plugin with name: e2e-block", and the CSINode lists the driver
- A/B reference check: the stock hostpath.csi.k8s.io driver registers on the same node with the same plugins_registry path, from the stock kubernetes-1.35 manifest of csi-driver-host-path v1.19.0. The stock image is registry.k8s.io/sig-storage/hostpathplugin (not csi-driver-host-path), which is why the PI-048 pass found no tag
- The CSIDriver object must set attachRequired: false: the driver has no controller, and the default (true) would leave the volume unattached
- Full publish path verified on the node: a loop file made with truncate -s 2G (the node coreutils truncate rejects the Gi suffix, so the 2G form works) and losetup -f --show, a static PV with volumeMode Block and volumeAttributes.device=/dev/loopN, a 1Gi Block PVC that binds to it, and a privileged pod with a volumeDevices entry that reads /dev/persist (brw-r-----, the loop major:minor)

<!-- tickets:plan -->

Disk-resize e2e: option (a). The e2e asserts the grow stamp, and lets
the pen fail on the stall timeout. The driver gets no controller
expand.

The e2e asks for a 2Gi grow (CLI resize --size 2Gi) after the resume,
asserts the operator's grow stamp on the persist PVC
(pipen.dev/disk-expand-at), then waits for the pen to fail on the
operator's 5 min stall timeout. The pen stays Ready while the grow is
in flight, so the step tests the honest-status path: a stuck grow
reports Failed with "disk expansion stalled". It does not hang.

Why not option (b), the controller expand:

- The e2e pen runs the pause image. It never mounts or resizes the
  filesystem, so a completed expansion cannot be verified in this job.
  The in-pen grow (the filesystem resize on boot) is already proven by
  the boot probe, which gives the pen image a real loop device
- (b) adds a controller RPC to the driver, a resizer deployment in the
  job, and one more external image, to prove only that the PVC
  capacity field moves
- (a) is e2e script only: no driver code, no new images. It tests the
  operator's grow path end to end (the storage class check, the PVC
  patch, the stamp, the stall timeout) against a real API server and a
  real storage class

The stall step costs about 6 min of the 30 min job. It runs after the
resume, because a stalled grow fails the pen on every reconcile, and
the pause and resume steps need a healthy pen.

The PI-055 not-bound e2e step is retired with this change: the cluster
is Block-capable now, so the stuck wording is covered by the operator
unit tests in reconcile_test.go.
