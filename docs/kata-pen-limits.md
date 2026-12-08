# Kata pen limits

The pen rootfs is FUSE/virtiofs-backed (PI-016). This document records the
environment limits observed on a kata/virtiofs pen in a field session
(2026-12-08), the detection command for each one, and the recovery
procedure for the breakage they cause.

## Detecting the pen class

A kata/virtiofs pen matches all of these:

```sh
findmnt -no SOURCE,FSTYPE /    # virtiofs
mount | grep -i kata           # kataShared
test -e /dev/kmsg              # absent in the guest
test -e /dev/fuse              # absent in the guest
cat /sys/fs/cgroup/cgroup.controllers   # cgroup v2
# the CPU mask can be sparse with IDs >= 64 (e.g. 0,76-79):
grep Cpus_allowed_list /sys/fs/cgroup/cgroup.procs | head -1 || \
  grep Cpus_allowed_list /proc/self/status
```

### The xattr probe must target the rootfs, not /tmp

`/tmp` is a tmpfs inside the guest and supports xattrs. A probe that
tests `/tmp` reports the wrong answer. Probe a rootfs path (as root):

```sh
sudo python3 -c "import os;p='/root/.xattr-t';open(p,'w').close();os.setxattr(p,'user.t',b'1');os.remove(p)"
# on a virtiofs pen: fails with Operation not supported
```

## Symptom table

| Symptom                                                                                      | Cause                                                                                |
| -------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------ |
| `docker build` (legacy builder) dies with `failed to get xattr ...: operation not supported` | virtiofs has no xattr support                                                        |
| buildkit snapshot commit fails with `failed to open target ...: too many open files`         | virtiofs file-handle cap (below)                                                     |
| any `open()` on the share fails with `EMFILE` (Error 24), even for unrelated processes       | leaked open-file state after creating many NEW files (below)                         |
| `docker system df` fails with `too many open files`                                          | leaked snapshot trees hold the cap (below)                                           |
| MS SQL Server container crash-loops (`remainingProcessors == 0`)                             | sparse CPU mask with IDs >= 64; pin `cpuset: "0"` in compose                         |
| node kubelet dies with `open /dev/kmsg: no such file or directory`                           | kata guest has no `/dev/kmsg`; the pipen-kind-node image `mknod`s it (kmsg-fix unit) |
| `wait-control-plane: rate limiter Wait would exceed context deadline`                        | CPU/RAM starvation during control-plane bootstrap; stop co-located services first    |

## The virtiofs caps

### xattr (the known one)

The containerd image store cannot export layers without xattr, so the
legacy docker builder and buildx builds with a non-empty diff both die on
this pen class (re-verified 2026-12-08). Builds with an empty diff
succeed. Workarounds:

- build on the host (outside the pen) and `docker load` into the pen
- keep single-stage in-pen file creation under ~35k files

### File handle cap (measured, not documented elsewhere)

- churn is fine: open+close the same file 200k times works
- creating ~40-60k NEW files leaks open-file state on the share; afterwards
  any `open()` on the share fails with `EMFILE` (Error 24), even for
  unrelated processes (shell, python imports)
- deleting the files releases the handles; the system recovers
- raising `LimitNOFILE` does not help. This is not an RLIMIT

Consequences for builds:

- a build stage that creates >~40k files in-image (a `node_modules` tree
  is 100k+) fails in buildkit's snapshot commit
- a FAILED build leaks snapshot trees under
  `/var/lib/containerd/io.containerd.snapshotter.v1.native/snapshots/`
  that hold the cap, and `docker system df` fails with `too many open
files` until they are pruned

Recovery:

```sh
sudo docker builder prune -af
```

Workarounds for big builds: build big file trees on the host and `COPY`
the output into the image; vendor network-fragile packages as local files
(observed `packages.microsoft.com` egress resets mid-transfer).

## kind: the shipped form and the restricted-host flags

The pen ships a minimal kind config (`/usr/share/pipen/kind.yaml`, used by
`pipen-kind`): only the pinned `pipen-kind-node` image, with the snapshotter
set from the wrapper's `KIND_EXPERIMENTAL_CONTAINERD_SNAPSHOTTER=native`
env var. Pens validated on 2026-12-08 did NOT need any of the flags below.

Some hosts are more restricted (a FUSE rootfs plus a docker daemon cgroup
that cannot get the cpuset controller under cgroup v2's
no-internal-process rule, plus CPU/RAM pressure). Such hosts may need these
extra kind flags:

- `containerdConfigPatchesJSON6902` (kind >= 0.33 field name: a list of
  strings, each a FULL JSON patch array; JSON-pointer dots are literal):
  - CRI `runtimes/runc/options/SystemdCgroup` -> `false` (in-node CRI
    passes fs-style cgroup paths; runc in systemd mode rejects them)
  - `snapshotter` -> `native` (the node entrypoint auto-selects
    fuse-overlayfs, which needs `/dev/fuse`)
- `kubeadmConfigPatches`: `cgroups-per-qos: "false"` +
  `enforce-node-allocatable: ""`
- a `/dev/kmsg` `extraMounts` stand-in file (only if the node image does
  not already `mknod` it; pipen-kind-node does)
- a pinned older node image: a field session ran node v1.31.12 because a
  newer kubelet (1.37) died in cAdvisor rootfs detection on virtiofs
  (`cannot find filesystem info for device "none"`)

## docker builds in the pen

- buildx (BuildKit) is required; the legacy builder is broken by xattr
- in-pen builds of non-empty diffs remain broken on this pen class. Build
  outside the pen and `docker load`
- long builds: pipe output to a file and poll. Interactive output drops

## Platform asks (not addressable in this repo)

- P0: a real block device (ext4/xfs) for `/var/lib/docker` +
  `/var/lib/containerd`, or a non-kata VM. Fixes xattrs, the file-handle
  cap, overlayfs, and most build issues at once
- P0: expose `/dev/fuse` and `/dev/kmsg` in the pod
- P1: contiguous CPU mask with IDs < 64 and >= 6 CPUs; cpuset controller in
  the docker daemon cgroup
- P2: >= 12 GB RAM so services, a kind node, and a build coexist
