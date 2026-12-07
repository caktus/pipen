---
id: PI-029
github_issue: 29
github_url: https://github.com/caktus/pipen/issues/29
last_synced: "2026-12-07T18:35:46.416165+00:00"
synced_hash: fa22908c6c67dda3ee6c89e4175a27731c901683bdf0fc4d4bf24be1bc5792a0
title: Cap pen ephemeral storage to stop node evictions
type: Bug
assignee: "@me"
labels:
  - phase/plan-ready
context:
  relates_to: []
---

As a pen operator, I want each pen's writable disk use capped, so that one runaway pen cannot fill the node and evict its neighbors.

On 2026-12-07 a node hit ephemeral-storage pressure and evicted the pens on it; one pen had written ~64Gi into its container writable layer. Pens get cpu and memory limits, but no ephemeral-storage limit, so nothing stops a pen from filling the node disk.

### To Do

- Add an ephemeral-storage limit to pens mirroring the existing cpu/memory pattern: operator config default, `spec.ephemeralStorage` override, the container resources in the Sandbox podTemplate, the chart value, and a `pipen up` flag
- Pick the default limit from the node disk size

## AC

- [ ] A new pen carries an ephemeral-storage limit on its env container (the operator default unless `spec.ephemeralStorage` overrides it)
- [ ] A pen that writes past the limit gets its own container killed and restarted; sibling pens on the node are not evicted
- [ ] Changing the operator's `ephemeralStorage` default converges existing pens on the next reconcile

<!-- tickets:research -->

## Incident (2026-12-07, verified live on the cluster)

- Two pens on one node ended `Status: Failed`, `Reason: Evicted`.
- Eviction message (pod status): "The node was low on resource: ephemeral-storage. Threshold quantity: 1Gi, available: below the threshold. Container env was using 67350216Ki (~64Gi) / 7118572Ki, request is 0, has larger consumption of ephemeral-storage."
- The node `DiskPressure` condition returned to `NoDiskPressure` minutes after the evictions: the node disk recovered through the evictions.
- Exit codes 137/9 are a consequence of the eviction, not app crashes. A `ContainerStatusUnknown` container means the kata sandbox was already gone when the kubelet recorded status.
- `request is 0` in the message: the pen containers have no ephemeral-storage request or limit.

## Where the gap is in the code

- `operator/internal/config/config.go:22-25,54-55` — `Config` has CPU (`4`) and Memory (`8Gi`) defaults from the `pipen-operator-config` keys `cpu`/`memory`. No ephemeral-storage key.
- `operator/api/v1alpha1/pen_types.go:31-38` — `PenSpec` has `HomeSize`, `CPU`, `Memory` overrides. No ephemeral-storage field.
- `operator/internal/pen/reconcile.go:121-146` — the `res` ResourceList is built from cpu + memory only; it feeds both sandbox creation and convergence.
- `operator/internal/pen/reconcile.go:870-877` — `resourcesDiverge` compares cpu and memory only, so a sandbox without an ephemeral-storage limit never converges.
- `charts/pipen-operator/values.yaml:21-25`, `templates/configmap.yaml:16-18` — the chart exposes `config.homeSize/cpu/memory`.
- `cli/pipen.py:206,569-571` — `pipen up` writes `homeSize/cpu/memory` with defaults 10Gi/4/8Gi.
- e2e (`.github/workflows/verify.yml:519-525`) already shrinks the kind shape to `config.cpu=100m memory=128Mi homeSize=1Gi`; the new key needs a small kind value too, or the default reservation will not fit a kind node.

<!-- tickets:plan -->

# Plan: pen ephemeral-storage limit

**Decision.** Set request and limit to the same value, mirroring the existing
cpu/memory pattern (one `res` list, `Requests: res, Limits: res`). The request
makes the scheduler account for the disk and makes kubelet eviction order favor
pens over their request. Limit-only is the fallback if the reservation becomes a
problem on small nodes: drop the key from `Requests` at the two assignment sites.
Default: `20Gi`.

**Expected effect on upgrade.** Existing pens restart once: their stored
podTemplate has no ephemeral-storage entry, so the first reconcile after the
operator upgrade diverges, takes the pen through the Suspended cycle, and
restarts the pod with the limit.

### Task 1: config default — `operator/internal/config/config.go`

- Add field to `Config`: `EphemeralStorage string` (doc: "EphemeralStorage is
  the default pod ephemeral-storage request and limit.").
- `FromData`: default `EphemeralStorage: "20Gi"`; case `"ephemeralStorage"`:
  `cfg.EphemeralStorage = v`.
- Test (`config_test.go`): the key is parsed; default applies when absent.
- Commit: `feat: default pen ephemeral-storage to 20Gi`

### Task 2: Pen spec field — `operator/api/v1alpha1/pen_types.go`

- Add `EphemeralStorage string \`json:"ephemeralStorage,omitempty"\``to`PenSpec` with doc "EphemeralStorage is the pod ephemeral-storage request and
  limit (default 20Gi)."
- Run `operator/hack/generate.sh` (deepcopy + `charts/pipen-operator/templates/crd.yaml`);
  confirm the field appears in the CRD diff.
- Commit: `feat: add Pen spec.ephemeralStorage`

### Task 3: set the limit — `operator/internal/pen/reconcile.go`

- After line 122: `ephemeral := orDefault(pen.Spec.EphemeralStorage, cfg.EphemeralStorage)`;
  `ephemQty, err := resource.ParseQuantity(ephemeral)`; on error
  `r.fail(ctx, pen, fmt.Sprintf("invalid ephemeralStorage %q: %v", ephemeral, err))`.
- Add `corev1.ResourceEphemeralStorage: ephemQty` to the `res` ResourceList
  (line ~143). Creation (line ~534) and convergence (line ~479) pick it up
  because both use `res` for requests and limits.
- Extend `resourcesDiverge` (line ~870): compare ephemeral-storage limits as
  well, and treat a stored value that is absent as diverged. Note: client-go's
  `Limits.EphemeralStorage()` returns nil when absent, so test for nil before
  `Cmp`. This comparison runs even when `pen.Spec.CPU`/`Memory` are empty, so a
  changed operator default converges every pen (AC 3).
- Tests (`reconcile_test.go`): the created sandbox carries the limit;
  `spec.ephemeralStorage` overrides the operator default; a stored sandbox
  without the limit triggers the convergence update (and the nil path does not
  panic); an invalid value fails the pen.
- Commit: `feat: cap pen container ephemeral-storage`

### Task 4: chart value — `charts/pipen-operator`

- `values.yaml`: `ephemeralStorage: "20Gi"` with comment "Pod
  ephemeral-storage request/limit."
- `templates/configmap.yaml`:
  `ephemeralStorage: {{ .Values.config.ephemeralStorage | quote }}`.
- Add the row to the values table in `README.md`.
- Commit: `feat: expose ephemeralStorage in operator chart`

### Task 5: CLI flag — `cli/pipen.py`

- `p_up.add_argument("--ephemeral-storage", default="20Gi", help="ephemeral-storage request/limit (default: 20Gi)")`
  (mirrors `--size/--cpu/--memory`).
- `pen_spec` (line 202): add parameter `ephemeral_storage: str = "20Gi"` and
  write `spec["ephemeralStorage"]`; update the `cmd_up` call (line ~318) and
  the `up` verb line in the module docstring.
- Test (`cli/tests/test_pipen.py`): the spec carries the flag value.
- Commit: `feat: pipen up --ephemeral-storage`

### Task 6: kind e2e — `.github/workflows/verify.yml`

- Add `--set config.ephemeralStorage=1Gi` to the kind `helm install`
  (line ~525, next to `config.cpu=100m`).
- Commit: `ci: size e2e ephemeral-storage for kind nodes`

## Review focus

- A pre-feature sandbox (no ephemeral-storage in `Limits`) must not panic in
  `resourcesDiverge` and must converge exactly once — pinned by the Task 3
  divergence test.
- A kind node with little free disk must still schedule the e2e pen — pinned
  by the Task 6 value.
- `pipen resize` stays cpu/memory/size only; a pen whose spec omits
  `ephemeralStorage` always follows the operator default, and a config change
  restarts it once — pinned by Task 3 tests.
