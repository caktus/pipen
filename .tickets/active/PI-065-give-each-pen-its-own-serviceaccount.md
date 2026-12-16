---
id: PI-065
github_issue: 65
github_url: https://github.com/caktus/pipen/issues/65
last_synced: "2026-12-16T01:32:34.762354+00:00"
synced_hash: 2f786e567380151ec37c4bfb2245ac9d9ab3413e2889433a6eb6d4d9a0785ea1
title: Give each pen its own ServiceAccount
type: Feature
assignee: "@me"
labels:
  - phase/draft
context:
  relates_to: []
---

As a pen user, I want each pen to carry its own cluster identity (a per-pen ServiceAccount with an auto-rotating projected token), so that a pen can authenticate to in-cluster services without a long-lived token sitting on the pen's disk.

Pens run with `automountServiceAccountToken: false` and no ServiceAccount. The operator never sets `spec.serviceAccountName` on the pen pod (`operator/internal/pen/reconcile.go`). Today, a pen's cluster identity arrives as a long-lived SA token in a credentials Secret (mounted at `/run/pipen/credentials`), and that token stays on the home PVC for the life of the pen. A per-pen projected token is short-lived and the kubelet rotates it, so it replaces the static token.

### To Do

- Pick the opt-in shape for per-pen SAs (a namespace label, an operator setting, or a spec field), and on opt-in create the SA at reconcile with a deterministic name (the pen name) and run the pod as that SA with the projected token auto-mounted
- Decide what the operator creates beside the SA (a mint-only Role + RoleBinding that lets the SA mint its own token, GC'd with the pen) and document the naming so external systems can predict it

## AC

- [ ] A new pen in an opted-in namespace gets an SA named after the pen, its pod runs as that SA with the projected token file present, and the SA can mint its own token and nothing else
- [ ] Deleting the pen removes its SA, Role, and RoleBinding from the namespace
- [ ] A pen in a namespace that did not opt in runs exactly as today: no ServiceAccount, no token volume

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
  Lean: namespace opt-in, SA name = pen name in the pen's namespace (deterministic and predictable from the grant file: `env-<dev>/<pen>`; hosted-llm pen names are already dev-prefixed and collision-proof).

Mint-only Role shape (mirrors the proven hosted-llm broker-caller pattern in the dev-vms chart, `multipass.yml -t dev_env`, and the herdr bootstrap): `apiGroups: [""]`, `resources: ["serviceaccounts/token"]`, `verbs: ["create"]`, `resourceNames: [<pen>]`, bound to the pen's SA, namespace-scoped, owner-ref'd to the Pen.

Token flow after this lands: the helper reads the projected token (`/var/run/secrets/kubernetes.io/serviceaccount/token`, kubelet-managed, ~1 h, auto-rotated) as the client assertion for a 10-minute audience-scoped TokenRequest, then exchanges at the broker. No file on the persist PVC ever holds a token. The projected token works in kata sandboxes because it is written into the pod rootfs, not host-mounted.

Stays out of pipen (hosted-llm side, after this lands):

- Broker policies and the grant file (`deployment/group_vars/gh_broker_grants.yaml`).
- The per-pen vs dev-inherited grant question: per-pen entries (`env-tobias/tobias-lby`) in the grant file vs a namespace-level default role with per-pen overrides. The broker's CEL policies match exact subjects, so "inherit the dev role" needs either one policy per pen (admin appends per `pipen up`) or a namespace-wildcard subject pattern in the broker (broker-side change).
- The pen-local glue (symlinks + git config) stays, but the helper reads the projected token path instead of a static kubeconfig token.
- Verification plan (hosted-llm side, from the request): fresh `pipen up` -> `git ls-remote` on a granted repo works with no glue and no static token; two pens of one dev show different SAs in the broker audit; per-pen grants isolate two pens; `pipen down` leaves no SA/Role/RoleBinding; minted tokens are <= 10 min in the audit log.
