# pipen-kind-node

A thin derived [kind](https://kind.sigs.k8s.io/) node image so `kind
create cluster` works inside a pipen kata pen.

## Why the image exists

Two kata-guest gaps stop stock `kindest/node` from booting in a pen
(neither is a cgroup issue):

1. The kata guest device list has no `/dev/kmsg`, and the node's
   kubelet (v1.32) hard-fails without it. The image adds one oneshot
   unit that `mknod`s `/dev/kmsg` before kubelet starts. The unit is a
   no-op on hosts that already have `/dev/kmsg`.
2. The node entrypoint picks `fuse-overlayfs` on a FUSE-backed pen
   rootfs. That snapshotter needs `/dev/fuse`, which the kata guest
   also lacks. The image does not fix that gap either. The pen's
   `pipen-kind` wrapper sets the upstream env override instead (see
   below).

## Versions (keep in lockstep)

| Component           | Version                                                                                                                       |
| ------------------- | ----------------------------------------------------------------------------------------------------------------------------- |
| base `kindest/node` | `v1.32.2`, digest `sha256:142f543559cc55d64e1ab9341df08e5ced84bd2e893736da8f51320f26f5950b` (pinned in the Dockerfile `FROM`) |
| kind                | `0.33.0` (tested with the v1.32.2 node image)                                                                                 |
| kubectl             | `v1.32.2` (the client matches the node's k8s 1.32)                                                                            |

To update: bump the digest in `Dockerfile` (same tag), the kind version,
and the kubectl version together. Bump the same pins in `devenv/Dockerfile`
(kind, kubectl) and the image pin in `devenv/kind.yaml`. Re-run the local
kata validation.

## Tools (baked into the pen image)

kind, kubectl, and the docker compose + buildx CLI plugins are baked into
the pen image at the lockstep versions above (`devenv/Dockerfile`). No
per-boot or per-pen install is needed. A restricted host that still needs
manual installs or extra kind flags: see `docs/kata-pen-limits.md`.

## Use

From inside the pen:

```sh
pipen-kind --name myenv
```

`pipen-kind` (`/usr/local/bin/pipen-kind`) pulls
`ghcr.io/caktus/pipen-kind-node:v1.32.2` when it is absent (checked with
`docker image inspect`; a cold pull is ~35-40 s), then runs
`kind create cluster --config /usr/share/pipen/kind.yaml` with
`KIND_EXPERIMENTAL_CONTAINERD_SNAPSHOTTER=native` set. Extra args pass
through to kind.

kind forwards `KIND_EXPERIMENTAL_CONTAINERD_SNAPSHOTTER` into the node
container. The node entrypoint applies it to the containerd
configuration at boot. The nested containerd then uses the `native`
snapshotter. It is dir-based and makes no mounts. The pen rootfs is
FUSE/virtiofs-backed.

## Publish and build

CI publishes the image to `ghcr.io/caktus/pipen-kind-node` (tag = the
node k8s version) on merge to main, nightly, and manual dispatch
(`.github/workflows/publish-kind-node.yml`). The pen pulls it
anonymously, so the package is public.

Local build:

```sh
docker build -t ghcr.io/caktus/pipen-kind-node:v1.32.2 kind-node/
```

Do not build inside a pen. The FUSE rootfs has no xattr support, so
image build and commit break. If egress from the pen degrades, keep the
manual path as an escape hatch: build elsewhere, then
`docker save` + `docker load` into the pen.
