---
id: PI-016
github_issue: null
github_url: null
last_synced: "2026-12-07T18:41:25.058160+00:00"
synced_hash: null
title: Make kind boot inside the pen guest
type: Bug
assignee: "@me"
labels:
  - priority/p1
  - phase/cancelled
context:
  relates_to:
    - PI-014
---

As a developer, I want `kind create cluster` to finish inside the pen, so that I can run a Kubernetes e2e suite in the guest.

The pod-container cgroup in the kata guest turns into a kernel thread root as soon as the docker daemon inside the pen enables the threadable controllers (cpuset cpu pids) in it. On the 6.18 guest kernel, the kernel then permanently refuses to enable the memory controller in that subtree. The kind node image boots systemd, which needs the memory controller on cgroup v2. systemd dies, and `kind create cluster` waits in "Preparing nodes" forever.

### To Do

- Find the last kata-deploy release that ships a guest kernel below 6.13, and pin that kernel in the kata-deploy helm values (hosted-llm repo)
- Verify on the reference pen that dockerd, docker containers, and kind all work on the pinned kernel

## AC

- [ ] The kata-deploy helm values pin a guest kernel below 6.13, and existing pens recreate cleanly with it
- [ ] In a pen on the pinned kernel, `docker run` of a test image works and `kind create cluster` finishes, with a test pod reaching Running
- [ ] The README Prerequisites state the guest-kernel floor, and document that docker containers in a pen have no delegated memory controller (no memory limits)

<!-- tickets:research -->

## Root cause (2026-11-22, verified live on both storage nodes: tidypiglet, tenderpoodle)

- Node host kernel: 7.0.0-43-generic (tidypiglet, checked 2026-11-22). Well past the 6.13 cgroup thread-root rework.
- Every kata artifact on the nodes is byte-identical to the stock kata-deploy 3.29.0 release (kernel `vmlinux-6.18.15-189`, `kata-ubuntu-noble.image`, agent, shim, runtime all hash-verified against the official `kata-static-3.29.0-amd64.tar.zst`; zero guest-rootfs files modified after the CI build window). No component is custom.
- The cgroup namespace is stock kata behavior: `src/agent/rustjail/src/container.rs:567` (tag 3.29.0) unconditionally runs `unshare(CLONE_NEWCGROUP)` for the container when the guest is cgroup v2 unified. The cgroupns root is the (delegated, `nsdelegate`) container cgroup the agent creates.
- `"domain threaded"` is a display label, not a written state. Since kernel 6.13 (`kernel/cgroup/cgroup.c`), a domain cgroup with tasks in it that has threadable controllers (`cpuset cpu pids`) enabled in its own `subtree_control` is a thread root, and `cgroup_type_show()` prints "domain threaded" for it. No component ever writes `cgroup.type`.
- The trigger is the docker daemon inside the pen: when runc creates docker child cgroups it enables the controllers it needs in the parent's `subtree_control` — the pen's container cgroup, which already holds the container tasks. The 6.13+ relaxation explicitly allows enabling threadable-only controllers on a populated domain; at that moment the container cgroup becomes a thread root.
- Consequence: `cgroup_vet_subtree_control_enable()` returns EOPNOTSUPP for the domain-only `memory` controller on a thread root, and the state is irreversible while tasks are present. Observed end state on both pens: container cgroup `cgroup.type = "domain threaded"`, `subtree_control = "cpuset cpu pids"`, docker child cgroups with no memory interface. systemd in the kind node therefore never gets the memory controller and dies; kind hangs in "Preparing nodes".
- Upstream check: kata 4.4.0 (latest release, 2026-11-17) still unshares `CLONE_NEWCGROUP` unconditionally on v2 (`container.rs:567`) and ships guest kernel v6.18.62. Upgrading kata does not fix this; no upstream issue addressing the thread-root breakage was found.
- History of the red herring: kata issues #4886/#5153 introduced "threaded mode" for host-side vCPU accounting (cgroup v1 + cgroupfs only in shipped code; see PR #11598). That design is unrelated to this failure; the label made it look like someone had enabled threaded mode.

<!-- tickets:approaches -->

- Option A (recommended): pin the kata-deploy guest kernel to a pre-6.13 build. Under pre-6.13 semantics the dockerd controller-enabling attempt fails early (EBUSY) instead of converting the cgroup into a thread root; docker containers run without delegated controllers, and kind's node systemd boots (it tolerates a missing memory controller). One helm-values change in the hosting deployment. Cost: older guest kernel, and no memory-controller delegation for docker containers in pens (no `docker run -m` limits).
- Option B: keep the 6.18 kernel and keep the pen's container cgroup task-free: create an empty cgroup X, delegate all controllers from the pod cgroup (legal while the pod cgroup's subtree_control is still empty at sandbox creation), run sshd/dockerd in X/host, and let docker containers be X/<id> siblings. Legal on every kernel version. Cost: host-side launcher/CRI cooperation; today neither the kata agent nor host runc offers this, so it means an agent patch or a custom CRI/launcher component.
- Option C (rejected): upgrade kata-deploy. 4.4.0 still unshares the cgroupns on v2 and ships kernel 6.18.62, so the failure reproduces. Checked 2026-11-22.
- Option D (rejected): run pens without kata (plain runc pods). The node kernel is 7.0.0, past the 6.13 rework, so a non-kata pen hits the identical thread-root state and EOPNOTSUPP. The breakage is the docker-in-docker-on-cgroup-v2 rule (the pen's container cgroup has internal processes, so it can never delegate the memory controller to dockerd's children), not a kata behavior. The node kernel cannot be pinned per pod; rolling it back cluster-wide is a maintenance event, not a fix.
- Recommendation: Option A, with a live verification gate on a scratch pen before rollout, because the pre-6.13 runc failure mode (EBUSY on the parent subtree_control) and kind's systemd behavior without the memory controller are the investigator's analysis, not yet observed on this cluster.

<!-- tickets:plan -->

1. Find the last kata-deploy release that ships a guest kernel below 6.13
   - Check the `versions.yaml` kernel pin of successive kata releases below 3.29.0 until one pins a 6.12.x (or older) kernel; record the exact vmlinux asset name and its sha256.
   - Verify whether the kata-deploy 3.29.0 helm chart supports a kernel override in values (kernel file path / URL). If it does, the pin is one values entry; if not, either roll the release back or drop the vmlinux asset onto the nodes and point the runtime config at it (check with the chart's values schema first).

2. Test on a scratch pen before touching the working pens
   - Swap the pinned kernel in on tidypiglet (record the original config for revert).
   - Bring up one scratch pen (separate namespace, no developer data) on tidypiglet; confirm QEMU starts with the pinned kernel.
   - Inside the scratch pen: `docker run` of a test image (expect the runc EBUSY-on-parent path; a hard container-creation failure kills Option A), then `kind create cluster` (expect it to finish), and ssh login.
   - Revert the node config and tear down the scratch pen if the test fails; keep it if it passes.

3. Roll out the pin (hosted-llm repo)
   - Add the kernel pin to the kata-deploy helm values for both storage nodes; recreate the working pens; confirm QEMU cmdline shows the pinned vmlinux.

4. README (this repo)
   - Prerequisites: the kata guest kernel must be below 6.13, with the reason in one sentence, next to the existing kata runtime entry.
   - Document the pen limitations: docker containers in a pen have no delegated memory controller (no memory limits on docker containers), and a non-kata pen cannot run kind on this cluster (node kernel 7.0.0 is past the 6.13 cgroup change that blocks the memory controller).
