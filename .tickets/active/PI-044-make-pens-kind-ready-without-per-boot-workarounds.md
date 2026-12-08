---
id: PI-044
github_issue: 44
github_url: https://github.com/caktus/pipen/issues/44
last_synced: "2026-12-08T04:06:54.334920+00:00"
synced_hash: fa1807f929d28e3470dcced4ed4edf61f2ac792e7dc0492fba7e0d054ce54c79
title: Make pens kind-ready without per-boot workarounds
type: Feature
assignee: "@me"
labels:
  - phase/draft
context:
  relates_to:
    - PI-023
---

As a developer running a kata pen, I want kind and docker to work out of the box after every pen start, so that I can bring up a local Kubernetes cluster and build images without manual per-boot or per-setup steps.

PI-023 fixed kind-in-kata boot (systemd pen + thin node image), but manual work remains: user linger resets on every pod recreation, kind/kubectl must be reinstalled by hand, and a working cluster needs a hand-written kind config (snapshotter, cgroup patches, pinned node image) plus a locally built, save/loaded node image. A field session on a kata/virtiofs pen measured the environment limits and produced a config that works; it is condensed in this ticket's `research` section.

### To Do

- Design the pen image changes: boot-time linger for the dev user, baked kind/kubectl and the docker compose + buildx plugins, and a shipped default kind config for kata pens
- Decide how the published `pipen-kind-node` image reaches the pen (pull on first use vs node-side import) given the rootfs resets on every pod recreation

## AC

- [ ] A fresh pen boot has linger on for the dev user (a user systemd service survives an SSH disconnect) with no manual step
- [ ] `kind create cluster` with the shipped config and node image completes in a kata pen; kind, kubectl, and `docker buildx` work without in-pen installs
- [ ] A pen-limits doc covers the virtiofs xattr and file-handle caps with detection commands, and records the platform asks (block device for docker storage, expose /dev/fuse and /dev/kmsg, CPU mask)

## Related tickets

- caktus/hosted-llm#52 — the kind-in-kata boot fix this ticket builds on

<!-- tickets:research -->

## Research (field session on a kata/virtiofs pen, 2026-12; every item observed, with detection commands)

Environment fingerprint (the pen matches all of these; PI-016 already
established the pen rootfs is FUSE/virtiofs-backed):

- `findmnt -no SOURCE,FSTYPE /` → virtiofs; `mount | grep -i kata` → kataShared
- xattrs unsupported (`os.setxattr` fails) — the containerd image store
  cannot export layers: legacy `docker build` dies with
  `failed to get xattr ...: operation not supported` (known since PI-023)
- `/dev/kmsg` and `/dev/fuse` absent from the guest
- cgroup v2; the docker daemon cgroup can lack the cpuset controller
- CPU mask can be sparse with IDs ≥ 64 (e.g. `0,76-79`) — the MS SQL Server
  container crash-loops (`remainingProcessors == 0`) unless pinned with a
  compose `cpuset: "0"`

Measured virtiofs file-handle cap (NEW finding, not documented anywhere):

- Churn is fine: open+close the same file 200k times works
- Creating ~40–60k NEW files leaks open-file state on the share; afterwards
  _any_ `open()` on the share fails with `EMFILE` (Error 24), even for
  unrelated processes (shell, python imports)
- Deleting the files releases the handles; the system recovers
- Raising `LimitNOFILE` does not help — it is not an RLIMIT
- Consequences:
  - a build stage that creates >~40k files in-image (a `node_modules` tree
    is 100k+) fails in buildkit's snapshot commit with
    `failed to open target ...: too many open files`
  - a FAILED build leaks snapshot trees under
    `/var/lib/containerd/io.containerd.snapshotter.v1.native/snapshots/`
    that hold the cap; `docker system df` fails with `too many open files`
    until they are pruned (`docker builder prune -af`)
  - preferred workarounds: build big file trees on the host and `COPY` the
    output; vendor network-fragile packages as local files (observed
    `packages.microsoft.com` egress resets mid-transfer); keep single-stage
    file creation under ~35k files

Kind — the config that works (tested: kind 0.33, node v1.31.12):

- `containerdConfigPatchesJSON6902` (kind ≥ 0.33 field name; a list of
  strings, each a FULL JSON patch array; JSON-pointer dots are literal):
  CRI `runtimes/runc/options/SystemdCgroup` → `false` (in-node CRI passes
  fs-style cgroup paths; runc in systemd mode rejects them) and
  `snapshotter` → `native` (the node entrypoint auto-selects fuse-overlayfs,
  which needs `/dev/fuse`)
- pinned node image: a newer kubelet (default 1.37) dies in cAdvisor
  rootfs detection on virtiofs (`cannot find filesystem info for device
"none"`)
- `/dev/kmsg`: the field config bind-mounts a stand-in regular file
  (`extraMounts`; host needs `sudo touch /dev/kmsg`). In pipen this is
  redundant: `pipen-kind-node` already `mknod`s it in the node via the
  kmsg-fix unit, so the shipped config can drop the extraMount
- kubeadm node registration: `cgroups-per-qos: "false"` +
  `enforce-node-allocatable: ""` (the daemon cgroup cannot get the cpuset
  controller — cgroup v2 no-internal-process rule — so QoS cgroup creation
  fails)
- `KIND_EXPERIMENTAL_CONTAINERD_SNAPSHOTTER=<name>` env var is an upstream
  alternative to the snapshotter patch
- CPU/RAM starvation during control-plane bootstrap surfaces as
  `wait-control-plane: rate limiter Wait would exceed context deadline` —
  stop co-located services first

Docker builds:

- buildx (BuildKit) is required; the legacy builder is broken on this host
  class (xattr). `docker compose` and `docker buildx` are separate CLI
  plugins, absent from a stock `docker.io` install
- long builds: pipe output to a file and poll; interactive output drops

Current pipen gaps (source: this repo, checked 2026-12-08):

- `devenv/entrypoint.sh` (pen-setup) creates the dev user at every boot but
  never enables linger; the pen rootfs resets on every pod recreation, so
  linger state in `/var/lib/systemd/linger` does not persist — the dev must
  `loginctl enable-linger` after every start
- kind/kubectl are not baked in: kind-node/README documents a two-curl
  install, re-run after every pod recreation (tools live on the temporary
  rootfs)
- `pipen-kind-node` is unpublished: "The `ghcr.io/caktus/pipen-kind-node`
  name is reserved for future publication. Nothing is published yet."
  Workflow today: local `docker build` + `docker save`/`docker load`
- no shipped kind config: the snapshotter env var, cgroup flags, and pinned
  image are all hand-written per setup
- the dev image has no docker compose/buildx CLI plugins
- the xattr build break is documented (PI-023); the file-handle cap is not
  documented anywhere

Platform asks (not addressable in this repo; record in the pen-limits doc):

- P0: a real block device (ext4/xfs) for `/var/lib/docker` +
  `/var/lib/containerd`, or a non-kata VM — fixes xattrs, the file-handle
  cap, overlayfs, and most build issues at once
- P0: expose `/dev/fuse` and `/dev/kmsg` in the pod
- P1: contiguous CPU mask with IDs < 64 and ≥ 6 CPUs; cpuset controller in
  the docker daemon cgroup
- P2: ≥ 12 GB RAM so services, a kind node, and a build coexist

## Validation (2026-12-08, live cluster; pen `tobias-hmbx`, image

`ghcr.io/caktus/pipen:20261208-pi1.8.0`, node amused-mule; all items
executed and observed)

Pen environment (for the record):

- `memory.max` 8 GiB, `cpu.max` 4, `Cpus_allowed_list: 0,76-79` — the
  sparse CPU mask with IDs >= 64 from the field guide applies to this pen
  too (the MSSQL `cpuset` hazard is live here)
- no `/dev/kmsg`, no `/dev/fuse`; docker 29.1.3 with the native storage
  driver, systemd cgroup driver, containerd snapshotter feature

C1 linger mechanism — VALIDATED:

- `sudo install -d /var/lib/systemd/linger && sudo touch
/var/lib/systemd/linger/tobias` → `loginctl show-user` flips to
  `Linger=yes` within ~2 s (logind watches the directory; no restart)
- a user systemd service kept running after the SSH session ended
- the entrypoint one-liner (C1) is the only untested residue: it is the
  same two commands at boot

C4 minimal kind config — VALIDATED (test T1):

- kind 0.33.0 + kubectl 1.32.2 installed in the pen
- `pipen-kind-node` built from the current `kind-node/` Dockerfile
  (base kindest/node v1.32.2), loaded via `docker save`/`docker load`
- config contained ONLY the node image pin; the snapshotter came from
  `KIND_EXPERIMENTAL_CONTAINERD_SNAPSHOTTER=native`
- `kind create cluster` completed; node Ready (v1.32.2) in ~2.5 min; a
  busybox smoke pod reached Running
- the field guide's extra flags were NOT needed here: no
  `SystemdCgroup: false` patch, no `cgroups-per-qos: "false"` /
  `enforce-node-allocatable: ""`, no `/dev/kmsg` `extraMounts`. They were
  specific to that restricted host. The PI-023 pen cgroup fix + the
  kmsg-fix unit in the node image cover the pen case
- the cAdvisor/virtiofs rootfs-detection risk at node v1.32.2 did NOT
  materialize

C3 pull cost — VALIDATED:

- true cold `docker pull kindest/node:v1.32.2` (436 MB content, after
  `docker rmi` + `docker system prune`) took 32.4 s (~135 MB/s egress)
- a per-boot pull of the ~same-size `pipen-kind-node` image costs ~35-40 s
  → pull-on-first-use in the wrapper is acceptable; the node-side import
  fallback is not needed (keep it only as a documented escape hatch)
- trap: `docker pull` returns in <1 s when the layer content is still in
  the store (shared layers survive `rmi`). The wrapper's "pull if absent"
  check must use `docker image inspect`, never pull timing

C2 tools — VALIDATED, with two corrections:

- the buildx release asset is VERSIONED:
  `buildx-vX.Y.Z.linux-amd64`. The unversioned
  `buildx-linux-x86_64` under `/latest/download/` 404s (the field guide's
  "from their GitHub releases" line needs the resolved version). The
  compose asset `docker-compose-linux-x86_64` works under `/latest/`
- compose v5.8.1 + buildx v0.39.1 as user CLI plugins both work in the
  pen; `docker compose up` with a `cpuset: "0"` pin starts fine
- a buildx build with an EMPTY diff succeeds; a build with a non-empty
  diff fails exactly as the field guide says:
  `failed to get xattr for /var/lib/containerd/tmpmounts/.../bin:
operation not supported` → in-pen image builds remain broken on this
  pen class (the PI-023 "build outside the pen" doc stands)

Detection-probe correction (fixes the field guide's section 0):

- `os.setxattr` on `/tmp` SUCCEEDS in the pen — `/tmp` is a tmpfs inside
  the guest, so the field guide's xattr probe tests the wrong filesystem
- `setxattr` on rootfs paths (`/root`, `/usr`,
  `/var/lib/containerd/tmpmounts`, as root) → `Operation not supported`
- the correct probe targets the rootfs, e.g.:
  `sudo python3 -c "import os;p='/root/.xattr-t';open(p,'w').close();os.setxattr(p,'user.t',b'1');os.remove(p)"`
- the xattr breakage itself is the same on this pen as on the field
  guide's host; only the probe was misleading

Operator test path (found in `operator/internal/pen` tests):

- the Pen spec supports a per-Pen `image` override in addition to the
  operator-config default → a scratch Pen with a candidate image can be
  created WITHOUT touching the global operator config (no blast radius on
  other developers' pens). Use this for the pre-merge fresh-boot E2E

<!-- tickets:approaches -->

## Approaches

Linger:

- Chosen: pen-setup enables linger at boot by writing the linger marker
  directly (`install -d /var/lib/systemd/linger && touch
/var/lib/systemd/linger/${DEV_USER}`). No dbus/loginctl dependency, works
  under systemd PID 1, idempotent. The pod recreation is the reset boundary,
  so enabling at every boot is the correct semantics.
- Rejected: a user-level systemd unit to "keep the session" — running it
  needs linger (circular). Persisting `/var` on a PVC — the image owns the
  rootfs lifecycle; moving system state out of it is a much bigger change.

Tools (kind, kubectl, docker compose, buildx):

- Chosen: bake into the dev image at pinned versions. kind + kubectl follow
  the kind-node lockstep table (node base image and kind version bump
  together). Build-time `--version` checks fail the build if a pin breaks.
  Baking at build time also avoids the measured virtiofs boot slowness
  (the /opt/pi comment in the Dockerfile: even `find` times out on the
  virtiofs rootfs — any per-boot install work re-pays that cost every
  pod recreation).
- Rejected: keep the two-curl install doc (that is the pain this ticket
  removes). Per-boot download in pen-setup (re-downloads every recreation,
  slow on virtiofs, adds a network dependency to boot).

Kind config:

- Chosen: ship ONE kata default config in the image
  (`/usr/share/pipen/kind.yaml`): pinned `pipen-kind-node` image,
  snapshotter `native` + `SystemdCgroup: false` containerd patches,
  `cgroups-per-qos: "false"` + `enforce-node-allocatable: ""`. Plus a small
  `/usr/local/bin/pipen-kind` wrapper that `docker pull`s the node image
  when absent and runs `kind create cluster --config /usr/share/pipen/kind.yaml`
  (rest of the args pass through). This makes "out of the box" true without
  a new CLI subcommand.
- Rejected: a `pipen kind` CLI subcommand — new CLI surface for a one-liner;
  defer until the wrapper proves the shape. Portable base config +
  machine-specific overlay — the pen is one environment; an overlay adds a
  variable without a second value.
- The field guide's `/dev/kmsg` `extraMounts` entry is deliberately NOT in
  the shipped config: the node image's kmsg-fix unit already covers it.

Node image distribution:

- Chosen (default, measure first): publish `pipen-kind-node` to ghcr in CI
  (the name is already reserved; mirror the publish workflow pattern). The
  `pipen-kind` wrapper pulls it on first use.
- Open cost: the rootfs resets on every pod recreation, so the ~GB pull
  happens per recreation until a node-side cache exists. Measure on a real
  pen. Fallback if the per-boot cost is unacceptable: move the import to
  the node side (an operator-side job imports the image once per node) —
  tracked as a follow-up, not this PR. `docker save`/`docker load` stays as
  the documented manual path.

Docs:

- `docs/kata-pen-limits.md` from the field guide: detection commands, the
  symptom→cause table, the xattr + file-handle caps with the recovery
  procedure, and the platform asks (P0–P2).
- kind-node/README: the two-curl install and save/load sections are replaced
  by the baked tools + published image + shipped config. The lockstep table
  stays.

## Approaches — validated corrections (2026-12-08, live pen)

Kind config — SIMPLIFIED (T1 validation):

- The shipped config carries ONLY the pinned `pipen-kind-node` image.
  The snapshotter comes from the wrapper setting
  `KIND_EXPERIMENTAL_CONTAINERD_SNAPSHOTTER=native` (the exact T1 form).
  No `containerdConfigPatchesJSON6902`, no `kubeadmConfigPatches`: every
  one of those flags was tested unnecessary in a live pen. Fewer magic
  flags, smaller surface to re-validate on pin bumps.
- The field guide's restricted-host flags (SystemdCgroup false,
  cgroups-per-qos false, kmsg extraMount) stay in the pen-limits doc as
  "some hosts need these" examples, not in the shipped config.

Node image distribution — CONFIRMED:

- Measured cold pull: 32.4 s for 436 MB (~135 MB/s). Pull-on-first-use in
  the wrapper is the design; the node-side import job is dropped from the
  plan and kept only as a documented escape hatch if egress degrades.
- The wrapper checks image presence with `docker image inspect` (a
  content-present store answers `docker pull` in <1 s, so pull timing is
  not a presence signal).

C2 tool pins — CORRECTED:

- buildx must be pinned by VERSION (asset
  `buildx-vX.Y.Z.linux-amd64`; the unversioned name 404s). compose can
  track `/latest/` (asset `docker-compose-linux-x86_64`) but a pin is
  preferred for reproducibility.
- In-pen builds remain xattr-broken on the pen class (re-verified with a
  non-empty diff). The buildx bake-in's value is the current interface
  and readiness for a host that fixes xattrs — not in-pen builds today.

Pre-merge E2E — NEW (operator override found):

- The Pen spec accepts a per-Pen `image` override (operator test
  `TestStatusRecordsOverrideImage`). The fresh-boot test creates a
  scratch Pen with the candidate image — no global operator-config
  change, no effect on other developers' pens.

<!-- tickets:plan -->

## Plan (for the implementer)

C1 — pen image: linger at boot

- `devenv/entrypoint.sh` (pen-setup): after the dev user is created and the
  home is seeded, `install -d /var/lib/systemd/linger && touch
/var/lib/systemd/linger/${DEV_USER}`
- Verify: fresh pen (pod recreation), `loginctl show-user ${DEV_USER}`
  shows `Linger=yes`, and a user systemd service (e.g. `systemctl --user
start` a dummy unit) keeps running after the SSH session ends

C2 — pen image: baked tools

- `devenv/Dockerfile`: add kind + kubectl at the kind-node lockstep versions
  (pinned download + install to `/usr/local/bin`); add the docker compose +
  buildx CLI plugins to `/usr/libexec/docker/cli-plugins/` (the stock
  `docker.io` package ships neither)
- Bump kind to 0.33.x so the shipped config can use the
  `containerdConfigPatchesJSON6902` field; update the kind-node lockstep
  table in the same commit (node base + kind + kubectl bump together)
- Build-time checks in the Dockerfile: `kind --version`,
  `kubectl version --client`, `docker buildx version`,
  `docker compose version`

C3 — kind-node: publish to ghcr

- CI: build + push `ghcr.io/caktus/pipen-kind-node` (mirror
  `.github/workflows/publish.yml`); tag = node k8s version, digest-pinned
  base unchanged
- `verify.yml` already builds the image for the kind e2e — reuse the same
  build path for the push

C4 — pen image: shipped kind config + wrapper

- `/usr/share/pipen/kind.yaml`: pinned `pipen-kind-node` image;
  `containerdConfigPatchesJSON6902` with the two patches (SystemdCgroup
  false, snapshotter native); `kubeadmConfigPatches` with
  `cgroups-per-qos: "false"` + `enforce-node-allocatable: ""`
- `/usr/local/bin/pipen-kind`: pull the node image when
  `docker image inspect` fails, then `exec kind create cluster
--config /usr/share/pipen/kind.yaml "$@"`
- Validate in a live kata pen: `pipen-kind` → node Ready, smoke pod
  Running; re-run after a pod recreation (exercises the pull path)

C5 — docs

- `docs/kata-pen-limits.md`: the condensed field guide (detection commands,
  symptom→cause table, xattr + file-handle caps + recovery, platform asks)
- `kind-node/README.md`: replace the two-curl install and save/load use
  with the baked tools, the published image, and the shipped config; keep
  the lockstep table and the "no publication" line removed once C3 lands

C6 — CI probes

- `verify.yml`: version probes for the baked tools (fail on missing); the
  existing kind e2e switches to the wrapper + shipped config; add a linger
  check to the pen e2e (marker file present, `Linger=yes`)

Hosted-llm side (no separate ticket):

- After merge, bump the dev image pin in `herdr/devenvs.yml` per the
  documented bump procedure; the README kata section gains a pointer to the
  pen-limits doc

Risks:

- Node-image pull per pod recreation (rootfs reset): measure the wall time
  on a real pen in C4; if unacceptable, park C3b (node-side import job) as
  a follow-up
- cAdvisor rootfs detection on virtiofs: the field session pinned node
  v1.31.12 because a newer kubelet (1.37) died. The current pipen base is
  v1.32.2 — the C4 live validation decides; if 1.32.2 is broken, the
  lockstep table pins v1.31.12
- The `SystemdCgroup: false` patch reflects in-node CRI cgroup-path
  behavior — re-validate it on every kind/node pin bump

## Plan — validated corrections (2026-12-08, live pen)

C2 (baked tools) — corrections:

- Pin buildx by VERSION: download
  `https://github.com/docker/buildx/releases/download/vX.Y.Z/buildx-vX.Y.Z.linux-amd64`
  (the unversioned `buildx-linux-x86_64` 404s). Pin compose to a release
  too, from `docker-compose-linux-x86_64`
- Comment in the Dockerfile: in-pen builds of non-empty diffs are still
  xattr-broken on the pen class (re-verified 2026-12-08); build outside
  the pen and `docker load` (the PI-023 doc stands)

C4 (shipped config + wrapper) — SIMPLIFIED (T1-validated form):

- `/usr/share/pipen/kind.yaml`: `nodes[0].image: pipen-kind-node:<tag>`
  ONLY. No containerd patches, no kubeadm patches — every one was tested
  unnecessary in a live pen
- `/usr/local/bin/pipen-kind`:
  1. `docker image inspect` the pinned node image; on failure
     `docker pull` it (measured ~35-40 s cold)
  2. `exec env KIND_EXPERIMENTAL_CONTAINERD_SNAPSHOTTER=native kind
create cluster --config /usr/share/pipen/kind.yaml "$@"`

C5 (docs) — additions:

- The pen-limits xattr probe must target the rootfs, not `/tmp`
  (`/tmp` is a tmpfs in the guest and supports xattrs — the field
  guide's original probe is misleading). Use the sudo rootfs one-liner
  from the research section
- Keep the field guide's restricted-host kind flags (SystemdCgroup
  false, cgroups-per-qos false, kmsg extraMount, pinned older node) as a
  "some hosts need these" subsection, with the note that pens validated
  on 2026-12-08 did NOT need them

C6 (CI + pre-merge E2E) — addition:

- Fresh-boot E2E without touching the global operator config: create a
  scratch Pen in a scratch namespace with `spec.image: <candidate>`
  (per-Pen image override, proven in the operator tests), then check:
  boot services active, `Linger=yes` with no manual step, baked tool
  probes, `pipen-kind` to a Ready node + smoke pod. Delete the scratch
  Pen + namespace afterwards

Risks — updated:

- REMOVED: cAdvisor/virtiofs at node v1.32.2 (validated: node Ready,
  smoke pod Running in a live pen, 2026-12-08)
- REMOVED: `SystemdCgroup` patch re-validation (the flag is no longer in
  the shipped config)
- ADDED: `KIND_EXPERIMENTAL_CONTAINERD_SNAPSHOTTER` is an experimental
  upstream interface — re-run the T1 validation on every kind or node
  image bump (it is what the shipped path relies on)
- KEPT: node-image pull per pod recreation — measured 32.4 s cold,
  acceptable; revisit only if egress degrades
