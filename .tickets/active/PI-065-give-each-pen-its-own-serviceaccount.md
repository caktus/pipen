---
id: PI-065
github_issue: 65
github_url: https://github.com/caktus/pipen/issues/65
last_synced: "2026-12-17T02:47:20.568889+00:00"
synced_hash: 023fea1e76ed0350e2f67a2de4c3614cef3ee1e262f0036161a5c40e19eeb65e
title: Give each pen its own ServiceAccount
type: Feature
assignee: "@me"
labels:
  - phase/in-progress
context:
  relates_to: []
---

As a pen user, I want each pen to carry its own cluster identity (a per-pen ServiceAccount with an auto-rotating projected token), so that a pen can authenticate to in-cluster services without a long-lived token sitting on the pen's disk.

Pens run with `automountServiceAccountToken: false` and no ServiceAccount. The operator never sets `spec.serviceAccountName` on the pen pod (`operator/internal/pen/reconcile.go`). Today, a pen's cluster identity arrives as a long-lived SA token in a credentials Secret (mounted at `/run/pipen/credentials`), and that token stays on the home PVC for the life of the pen. A per-pen projected token is short-lived and the kubelet rotates it, so it replaces the static token.

### To Do

- On opt-in, create the identity objects at reconcile, in this order: ServiceAccount named after the pen, mint-only Role (create on `serviceaccounts/token`, `resourceNames` pinned to the pen name), RoleBinding. The Pen owns them via owner references, so pen deletion removes them. The SA must exist before the sandbox is created or updated, or the pod's token volume mount fails
- Opt-in is the namespace label `pipen.dev/serviceaccount: "true"`, matched on the exact value, set by the `dev-namespace` chart from a values flag (default off). The chart ships the label and the operator's RBAC together
- Run the pen pod as the SA: set `serviceAccountName` to the pen name and `automountServiceAccountToken: true`. The kubelet mounts and rotates the projected token
- Refuse a pen that carries the `pens.pipen.dev/credentials` annotation in an opted-in namespace: fail the pen with a clear error
- Opt-out convergence: when the label is removed, delete the SA, Role, and RoleBinding, and revert the pod template to no SA and `automountServiceAccountToken: false`
- Extend the per-namespace Role in the `dev-namespace` chart: create/delete on `serviceaccounts`, `roles`, and `rolebindings`, plus `create` on `serviceaccounts/token`. The operator must hold the mint right to create the mint-only Role
- Unit tests for every AC, plus one kind e2e scenario: install the `dev-namespace` chart with `perPenServiceAccount=true`, apply the Pen with kubectl, the SA exists under the pen name, the pod spec carries the projected `serviceAccountToken` volume and the pod runs as the SA, a live TokenRequest from the pen succeeds, and a negative `can-i` shows the mint-only boundary

### Constraints and non-goals

- Setting the label is an admin right: it needs `update` on Namespaces, and developer roles must not include namespace edit
- The SA name is the pen name in the pen's namespace, so external systems can predict it
- Non-goal: automated migration of existing pens off the credentials annotation. Unopted-in namespaces stay on the credentials Secret path. Enabling the flag on a namespace fails any pen that still carries pens.pipen.dev/credentials until the annotation is removed, and rolls other running pens onto per-pen ServiceAccounts.
- Non-goal: retiring the static credentials Secret. That is hosted-llm side (caktus/hosted-llm#126)

## AC

- [ ] A new pen in an opted-in namespace gets an SA named after the pen, its pod runs as that SA and the pod spec carries the projected `serviceAccountToken` volume, and the SA can mint its own token and nothing else (kind e2e)
- [ ] Deleting the pen removes its SA, Role, and RoleBinding from the namespace (owner-reference GC)
- [ ] A pen in a namespace that did not opt in runs exactly as today: no ServiceAccount, no token volume
- [ ] A pen with the credentials annotation in an opted-in namespace fails with a clear error
- [ ] Removing the namespace label converges: the SA, Role, and RoleBinding are deleted and the pod reverts to no token volume

## Related tickets

- caktus/hosted-llm#126

<!-- tickets:research -->

Origin: caktus/hosted-llm's pen broker access (caktus/hosted-llm#126). Today one SA per developer (`env-<dev>/<dev>-pens`) carries a long-lived token delivered to pens through a credentials Secret (`gh-broker-<dev>`: scoped kubeconfig + cluster CA + git credential helper, mounted at `/run/pipen/credentials`). The static token sits on the home PVC forever, and every pen of a dev shares one identity, so broker audit logs cannot attribute a mint to a pen.

Code map (operator 0.5.x, image 20261209):

- Pod spec is built in `operator/internal/pen/reconcile.go` (create path around line 560, convergence path around line 535). `automountToken := false` is hardcoded and the spec never sets `ServiceAccountName`.
- Pen CRD (`operator/api/v1alpha1/pen_types.go`) has no identity fields: Image, DiskSize, CPU, Memory, EphemeralStorage, Paused, TTL, Egress.
- The operator already manages per-pen objects (PVC `<pen>-persist`, the agent-sandbox, the tailnet Service), so a per-pen SA follows the existing pattern. GC differs by object: the PVC survives pen deletion by design (data), the Service and sandbox go with the pen. Identity objects (SA, Role, RoleBinding) should go with the pen. Owner references to the Pen give that for free.

Opt-in shape, options considered:

- `spec.serviceAccountName` on the Pen CR (the caller supplies the SA): minimal code, but the SA must exist before the pen reconciles, so every `pipen up` needs an admin step first. That breaks "fresh pen just works", which is the point of the request.
- Operator-created per-pen SA, gated by a per-namespace opt-in (namespace label/annotation, e.g. `pens.pipen.dev/serviceaccount: "true"`): the namespace is the blast radius, an admin labels it once, and every pen in it gets its identity at reconcile. Fits the operator's existing per-namespace inputs (`pipen-dev-<ns>` Secret/ConfigMap) and keeps default pens identity-free, matching today's posture.
- A cluster-wide operator setting: wrong blast radius, one cluster usually hosts both opted-in and plain namespaces.
  Lean: namespace opt-in, SA name = pen name in the pen's namespace (deterministic and predictable from the grant file: `env-<dev>/<pen>`). Hosted-llm pen names are already dev-prefixed and collision-proof.

Mint-only Role shape (mirrors the proven hosted-llm broker-caller pattern in the dev-vms chart, `multipass.yml -t dev_env`, and the herdr bootstrap): `apiGroups: [""]`, `resources: ["serviceaccounts/token"]`, `verbs: ["create"]`, `resourceNames: [<pen>]`, bound to the pen's SA, namespace-scoped, owner-ref'd to the Pen.

Token flow after this lands: the helper reads the projected token (`/var/run/secrets/kubernetes.io/serviceaccount/token`, kubelet-managed, ~1 h, auto-rotated) as the client assertion for a 10-minute audience-scoped TokenRequest, then exchanges at the broker. No file on the persist PVC ever holds a token. The projected token works in kata sandboxes because it is written into the pod rootfs, not host-mounted.

Stays out of pipen (hosted-llm side, after this lands):

- Broker policies and the grant file (`deployment/group_vars/gh_broker_grants.yaml`).
- The per-pen vs dev-inherited grant question: per-pen entries (`env-tobias/tobias-lby`) in the grant file vs a namespace-level default role with per-pen overrides. The broker's CEL policies match exact subjects, so "inherit the dev role" needs either one policy per pen (admin appends per `pipen up`) or a namespace-wildcard subject pattern in the broker (broker-side change).
- The pen-local glue (symlinks + git config) stays, but the helper reads the projected token path instead of a static kubeconfig token.
- Verification plan (hosted-llm side, from the request): fresh `pipen up` -> `git ls-remote` on a granted repo works with no glue and no static token. Two pens of one dev show different SAs in the broker audit. Per-pen grants isolate two pens. `pipen down` leaves no SA/Role/RoleBinding. Minted tokens are <= 10 min in the audit log.

<!-- tickets:approaches -->

Decided 2026-12-17 with the owner, after scouting the k8s docs and consulting the oracle.

Options considered for the opt-in shape:

- Per-pen `spec` field: lets the pen creator (any developer) switch on identity minting. The operator will mint RBAC objects, so this is a privilege decision, and a self-service flag hands it to the wrong person. Also loses "fresh `pipen up` just works".
- Cluster-wide operator setting: one cluster hosts both opted-in and plain namespaces. Wrong blast radius.
- Namespace label: set by whoever provisions the namespace, so the admin decides where pens may get identities. Matches the existing per-namespace trust signal (`pipen.dev/owner`) and the documented ecosystem pattern (Kueue opt-in namespace management, ECK dynamic namespace handling, Kollect ADR-0205, WebLogic LabelSelector strategy).

Decision: namespace label `pipen.dev/serviceaccount: "true"`, exact-value match, set by the `dev-namespace` chart from a values flag (default off) so the label and the operator's RBAC grant ship together. The `pipen.dev/` prefix matches the existing namespace label group. The `pens.pipen.dev/` prefix stays reserved for pen annotations.

Decisions on the open items:

- Coexistence with the credentials annotation: refuse. The operator fails a pen that carries the annotation in an opted-in namespace, so an opted-in namespace never carries a static token.
- Opt-out: converge away. The next reconcile deletes the SA, Role, and RoleBinding and reverts the pod template. The pod rolls.
- Verification: unit tests for every AC plus one kind e2e scenario (live TokenRequest, negative `can-i`).
- RBAC: the operator's Role must also gain `create` on `serviceaccounts/token`. Kubernetes blocks a subject from granting a mint right it does not hold.
