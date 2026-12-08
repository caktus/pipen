---
id: PI-048
github_issue: 48
github_url: https://github.com/caktus/pipen/issues/48
last_synced: "2026-12-08T23:57:14.478544+00:00"
synced_hash: 5872b25d8697946b9b6274a661e05b563f738b552af59456695a20660d2b99c4
title: Refactor pen storage to a block disk
assignee: "@me"
labels:
  - phase/in-progress
context:
  relates_to:
    - PI-044
    - PI-023
---

As a pen user, I want my home directory and docker state to survive pen recreation, so that I don't re-pull images or re-clone repos every time my pen's pod restarts.

Pens run on virtiofs (image rootfs and the Filesystem-mode home PVC), which breaks in-pen docker: no security xattrs, no overlayfs, and `docker commit` fails outright. Only /home persists today; OS and tooling must keep updating from image pin bumps.

### To Do

- Spike Block-PVC passthrough in a kata pod: device in guest, mkfs.xfs, overlayfs and file-capability xattrs on the mount, docker build/commit on it
- Confirm the agent-sandbox Sandbox CR accepts a Block-mode volume

## AC

- [ ] Pen recreation keeps /home and previously pulled docker images without re-pull
- [ ] An image pin bump updates the OS and baked tools while leaving /home and docker state intact
- [ ] A stock kindest/node v1.35.x cluster comes up in a pen with no derivative image and no native-snapshotter config
- [ ] A project adopting a newer cluster version (new kindest/node tag in its kind config) works efficiently: the image is pulled once and reused on subsequent pen boots without re-pull

<!-- tickets:research -->

Current state: pens are kata containers running systemd via the agent-sandbox Sandbox CR. The rootfs is the container image over virtiofs; /home is a Filesystem-mode PVC, which is also virtiofs in the guest. Only /home survives pod recreation; docker state, installed tools, and /var/lib/containerd die with the pod.

Findings from the kind-in-pen investigation behind #44, each verified live in a pen:

- virtiofs carries no `security.*` xattrs: `docker load`/`import` of any image whose files carry file capabilities (e.g. the coredns binary in kindest/node) dies with `lsetxattr ... operation not supported`
- virtiofs has no overlayfs: in-guest containerd is forced onto the native snapshotter, whose on-demand image unpack runs over virtiofs. Measured as a ~100s silent stall during kind bootstrap, which exceeds kubeadm's fixed 40s control-plane deadline; stock `kindest/node:v1.35.x` cannot bootstrap at all
- `docker commit` is broken in-guest (xattr reads on `.dockerenv`)
- a file-creation ceiling in the virtiofsd path (~40-60k files)
- all rootfs writes count against the pod ephemeral-storage limit: docker's multi-GB footprint pushed a pen past its 20Gi cap and triggered eviction (observed)

Counterpart, also verified: a Block-mode PVC passed to the kata guest as a raw device, formatted in-guest (xfs) and mounted, resolves all of the above. Overlayfs, xattrs including `security.capability`, and docker build/commit all work on it.

<!-- tickets:approaches -->

Three ways to draw the line between "persists" and "updates flow":

- **A (chosen): image owns software, one block disk owns state.** Rootfs from the image every boot; a single Block PVC formatted in-guest (xfs) holds the state paths via bind mounts. Updates are structurally guaranteed to flow (new pin = fresh rootfs); persistence is a fixed set of state paths. Validated in-pen during the #44 investigation.
- **B (rejected): persist the whole rootfs** (block root disk, image copy-up on first boot). Maximum continuity, but freezes the OS/entrypoint/tools at first-boot versions until the disk is wiped, which directly contradicts the update-flow requirement; needs a re-imaging mechanism (a second product).
- **C (rejected): image rootfs + persistent overlay for user drift.** Persists /etc edits and package state while the base updates, but package files split between base layer and overlay; after a pin bump dpkg's view and the actual files disagree. Conflict management no one has asked for.

Rejected variant of A: two separate Block PVCs (home + docker). Superseded by the single disk (one mkfs, one grow, one re-provision); shared capacity is a sizing choice, not a design problem.

## Chosen design (A, agreed)

- One Block PVC per pen (`volumeMode: Block`, virtio-blk into the guest). The entrypoint formats it once (xfs, if empty), mounts it at /persist, and bind-mounts /persist/home to /home, /persist/docker to /var/lib/docker, /persist/containerd to /var/lib/containerd. Single device, single filesystem, single grow path (xfs_growfs); systemd mount units keyed by UUID; docker ordered after the mounts.
- The image owns all software (OS, systemd, entrypoint, baked tools, /etc, dpkg) and refreshes every boot; the block disk owns only those three state paths.
- Update contract: the entrypoint never assumes empty volumes and converges forward against pre-existing state, never reformatting or resetting a formatted volume.
- Software provisioning: an idempotent entrypoint manifest (apt/binary installs) is the escape hatch for user package needs. A casual in-pen `apt install` does not survive recreation, by design.
- Non-goals: running-state revival (kind clusters, compose stacks), persisting /etc or other rootfs paths, whole-disk rootfs persistence, per-path capacity quotas (one shared disk size, overridable per pen).
- Knock-on: once this lands, the pre-unpack node-image pipeline and the native-snapshotter kind config from #44 can be dropped.
