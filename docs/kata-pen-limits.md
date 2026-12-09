# Kata pen limits

The pen rootfs is FUSE/virtiofs-backed (PI-016). This document records the
environment limits observed on a kata/virtiofs pen in a field session
(2026-12-08), the detection command for each one, and the recovery
procedure for the breakage they cause.

Since PI-048, `/home`, `/var/lib/docker` and `/var/lib/containerd` live on
the pen's xfs block disk (`/dev/persist`), not the virtiofs rootfs. The
caps below still apply to the rest of the rootfs; the docker and
containerd state paths are no longer affected by them.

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

| Symptom                                                                                      | Cause                                                                                                      |
| -------------------------------------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------- |
| `docker build` (legacy builder) dies with `failed to get xattr ...: operation not supported` | virtiofs has no xattr support                                                                              |
| buildkit snapshot commit fails with `failed to open target ...: too many open files`         | virtiofs file-handle cap (below)                                                                           |
| any `open()` on the share fails with `EMFILE` (Error 24), even for unrelated processes       | leaked open-file state after creating many NEW files (below)                                               |
| `docker system df` fails with `too many open files`                                          | leaked snapshot trees hold the cap (below)                                                                 |
| MS SQL Server container crash-loops (`remainingProcessors == 0`)                             | sparse CPU mask with IDs >= 64; pin `cpuset: "0"` in compose                                               |
| node kubelet dies with `open /dev/kmsg: no such file or directory`                           | kata guest has no `/dev/kmsg`; the pen entrypoint `mknod`s it and the shipped kind config `extraMount`s it |
| `wait-control-plane: rate limiter Wait would exceed context deadline`                        | CPU/RAM starvation during control-plane bootstrap; stop co-located services first                          |

## The virtiofs caps

### xattr (the known one)

virtiofs carries no `security.*` xattrs, so a filesystem on the rootfs
cannot store file capabilities. Since PI-048 the docker and containerd
state paths sit on the xfs block disk, where xattrs work and in-pen
`docker build`/`commit` succeed. The rootfs itself remains virtiofs: a
filesystem or a path that stays on the rootfs still hits this cap. For
such paths, the workaround is to keep the data on the block disk (a
symlink or bind under `/persist`) or build outside the pen and `docker
load`.

### File handle cap (measured, not documented elsewhere)

- churn is fine: open+close the same file 200k times works
- creating ~40-60k NEW files leaks open-file state on the share; afterwards
  any `open()` on the share fails with `EMFILE` (Error 24), even for
  unrelated processes (shell, python imports)
- deleting the files releases the handles; the system recovers
- raising `LimitNOFILE` does not help. This is not an RLIMIT

Consequences for the rootfs:

- creating >~40k NEW files in a single rootfs tree (a `node_modules` tree
  is 100k+) leaks the cap
- files that live on the block disk (`/persist`) are not affected: the
  cap is a property of the virtiofs share, not of the guest

Recovery:

```sh
rm -rf <the leaked rootfs tree>
```

## kind: the shipped form and the restricted-host flags

The pen ships a minimal kind config (`/usr/share/pipen/kind.yaml`, used by
`pipen-kind`): a stock `kindest/node` image plus a `/dev/kmsg`
`extraMounts` line (the guest's entrypoint `mknod`s the device). No
snapshotter env var: the node's containerd uses the overlayfs snapshotter
because its state lives on the xfs block disk.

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
- a pinned older node image: a field session ran node v1.31.12 because a
  newer kubelet (1.37) died in cAdvisor rootfs detection on virtiofs
  (`cannot find filesystem info for device "none"`). Since PI-048 the node
  rootfs itself runs from the block disk, so newer node images are usable
  again; a project may pin its own `kindest/node` tag in its own kind
  config

## docker builds in the pen

- In-pen builds run on the xfs block disk since PI-048: overlayfs,
  xattrs, and `docker commit` all work
- The rootfs stays virtiofs: a build that writes a very large file tree
  to a rootfs path still hits the file-handle cap
- long builds: pipe output to a file and poll. Interactive output drops

## Platform asks (not addressable in this repo)

- ~~P0: a real block device (ext4/xfs) for `/var/lib/docker` +
  `/var/lib/containerd`~~ — resolved by the pen's block disk (PI-048)
- P0: expose `/dev/fuse` in the pod (the block disk removes the need for
  it in the docker path, but the rootfs is still FUSE)
- P1: contiguous CPU mask with IDs < 64 and >= 6 CPUs; cpuset controller in
  the docker daemon cgroup
- P2: >= 12 GB RAM so services, a kind node, and a build coexist
