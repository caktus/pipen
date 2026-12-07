---
id: PI-023
github_issue: 23
github_url: https://github.com/caktus/pipen/issues/23
last_synced: "2026-11-24T21:17:10.080139+00:00"
synced_hash: 9790d0c751d72ba999fb0748fa51318d58ae4919cdec771dceea1bc0eacd106e
title: Run pens on systemd for kind
type: Task
assignee: "@me"
labels:
  - phase/done
context:
  relates_to: []
---

As a developer who runs a kata pen, I want `kind create cluster` to work inside my pen, so that I can develop against a local Kubernetes cluster without leaving the pen.

On guest kernel >= 6.13 the pod-container cgroup becomes a thread root when dockerd enables the threadable controllers while container tasks sit in it. The kernel then refuses `+memory` on that subtree permanently, and a kind node's systemd dies at boot. A guest-kernel downgrade is not an option. The fix belongs in the pen image. It runs systemd as PID 1. Docker runs on the systemd cgroup driver. The fix also adds a thin derived kind node image. The image covers the kata guest device gap. The kata guest has no `/dev/kmsg`, and the kubelet hard-fails without it.

Validated on a local microk8s + kata 3.29.0 cluster. The guest kernel is 6.18.15. The branch is `fix/ho052-systemd-kata`. The candidate image boots. Memory delegation works. A nested kind cluster reaches Ready. It uses `KIND_EXPERIMENTAL_CONTAINERD_SNAPSHOTTER=native` and the thin node image. `kubectl exec` into a kata pen fails with EBUSY after the cutover. The kata agent joins the pod-container cgroup. The accepted workflow is SSH.

### To Do

- Commit the candidate on this branch
  - systemd pen: `herdr-boot` /run projection copy, `pen-env-import` + `pen-setup` units, docker/ssh unit drop-ins, explicit `native.cgroupdriver=systemd`
  - `kind-node/` thin image
  - CI probes
  - docs
- Decide: bake kind/kubectl into the pen image or document the two-curl install
- Document that in-pen `docker build`/`docker commit` is broken by the virtiofs rootfs. The rootfs has no xattr support. Images must be built outside the pen and loaded in

## AC

- [ ] The pen boots with systemd as PID 1. The `pen-setup` oneshot, docker, and ssh are active services. The dev user is created from the `DEV_USER` container env
- [ ] The pod-container cgroup stays a delegable domain (not `domain threaded`) after docker and kind run. A `--memory`-limited container gets its limit in its scope
- [ ] `KIND_EXPERIMENTAL_CONTAINERD_SNAPSHOTTER=native kind create cluster --image pipen-kind-node:<tag>` completes in a pen. The node reaches Ready and a smoke pod runs
- [ ] SSH key login works with a rotated Secret (new key in, old key out). Existing pens recover via new image + pod recreation, no guest rebuild

## Related tickets

- caktus/hosted-llm#52

<!-- tickets:research -->

## Root cause (investigated 2026-11-22 under PI-016, verified live on the storage nodes)

- Every kata artifact on the nodes was byte-identical to the stock kata-deploy 3.29.0 release (kernel `vmlinux-6.18.15-189`, guest image, agent, shim, runtime all hash-verified against the official release tarball). No component is custom.
- The cgroup namespace is stock kata behavior: the kata agent (`src/agent/rustjail/src/container.rs:567`, tag 3.29.0) unconditionally runs `unshare(CLONE_NEWCGROUP)` when the guest is cgroup v2. The cgroupns root is the delegated pod-container cgroup the agent creates.
- Since kernel 6.13 (`kernel/cgroup/cgroup.c`), a domain cgroup that has tasks in it and has threadable controllers (`cpuset cpu pids`) enabled in its own `subtree_control` becomes a thread root. `"domain threaded"` in `cgroup.type` is the display label for that state; no component ever writes `cgroup.type`.
- The trigger is the docker daemon inside the pen: when runc creates docker child cgroups it enables the controllers it needs in the parent's `subtree_control` — the pen's container cgroup, which already holds the container tasks. At that moment the container cgroup becomes a thread root.
- Consequence: enabling the domain-only `memory` controller on a thread root returns EOPNOTSUPP, and the state is irreversible while tasks are present. Observed end state: container cgroup `cgroup.type = "domain threaded"`, `subtree_control = "cpuset cpu pids"`, docker child cgroups with no memory interface. systemd in the kind node never gets the memory controller and dies; kind hangs in "Preparing nodes".
- Upstream check (2026-11-22): kata 4.4.0 (then-latest) still unshares `CLONE_NEWCGROUP` unconditionally on v2 and ships guest kernel v6.18.62. Upgrading kata does not fix this; no upstream issue addressing the thread-root breakage was found.
- The breakage is a general docker-in-docker-on-cgroup-v2 rule, not a kata quirk: the pen's container cgroup has internal processes, so it can never delegate the memory controller to dockerd's children. A non-kata pen on a >= 6.13 host kernel hits the identical state.
- Red herring: kata issues #4886/#5153 "threaded mode" is host-side vCPU accounting (cgroup v1 + cgroupfs). It is unrelated to this failure; the label made it look like someone had enabled threaded mode.
