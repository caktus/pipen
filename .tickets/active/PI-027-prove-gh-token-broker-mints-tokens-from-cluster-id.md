---
id: PI-027
github_issue: 27
github_url: https://github.com/caktus/pipen/issues/27
last_synced: "2026-12-07T18:35:45.364887+00:00"
synced_hash: 8aadd0010655aab73d3d5bd842b25b74490e127570c4a9329858b4bf063bdb43
title: Prove gh-token-broker mints tokens from cluster identity
type: Task
assignee: "@me"
labels:
  - phase/in-progress
context:
  relates_to: []
---

As an operator, I want to prove that gh-token-broker can mint GitHub tokens from our cluster ServiceAccount tokens, so that we know the critical path works before we build and document the full setup.

gh-token-broker exchanges an OIDC token for a GitHub App installation token, scoped by policy to named repositories and permissions. Our reference cluster is a two-node microk8s cluster that is reachable only on a private tailnet. The highest risk is that the broker cannot fetch the discovery document and JWKS of the private cluster issuer.

### To Do

- Explore how the broker can trust and read the private cluster issuer, first from inside the cluster, then through a public issuer URL if needed
- Run the spike by hand with a token from `kubectl create token`, with no operator, chart, or CLI change
- Write a Helm chart in this repo (`charts/gh-token-broker`) that installs the broker with our config, since no chart exists upstream

## AC

- [ ] The broker runs with the cluster issuer configured and starts without a discovery error
- [ ] A ServiceAccount token minted by hand exchanges for a GitHub token that clones the private repository named in the policy
- [ ] The broker refuses a repository that the policy does not name
- [ ] The findings record which option works and the cluster changes it needs
- [ ] A Helm chart in this repo installs the broker with our config, and a `helm install` on the local cluster passes the checks above

<!-- tickets:research -->

Findings from a read of the gh-token-broker source (main branch) and this repo.

- Discovery: the broker calls `oidc.NewProvider(issuerURL)` (go-oidc) at startup and does not start if it fails (`internal/auth/discovery.go`). It sends no `Authorization` header and allows only https. The `jwks_uri` in the discovery document must also be https. The issuer in the document must equal the configured issuer exactly.
- TLS trust: the broker uses `http.DefaultTransport` with the system roots. Go on Linux reads `SSL_CERT_FILE`, so a bundle with the private cluster CA is a likely way to trust the cluster API. This is not tested.
- Anonymous access: because the broker sends no credential, the cluster API must serve `/.well-known/openid-configuration` and `/openid/v1/jwks` to anonymous callers. Kubernetes binds the `system:service-account-issuer-discovery` ClusterRole to authenticated service accounts by default, not to anonymous users. The microk8s defaults for anonymous auth and the issuer URL are not confirmed.
- Claims: only flat string and boolean claims are usable. The nested `kubernetes.io` claim (pod, namespace) is not usable. `sub` (`system:serviceaccount:<ns>:<sa>`) is usable. A token must have exactly one audience equal to the configured audience.
- Replay: the broker keeps no state, so a token can be exchanged again until it expires. Keep `maxTokenLifetimeSeconds` low.
- Multiple orgs: one broker holds one GitHub App. It finds the installation per request from the resource owner, so it serves repositories in several orgs. All resources in one request must share one owner, so one token covers one org.
- Pens: the operator sets `AutomountServiceAccountToken: false` on the pen pod (`operator/internal/pen/reconcile.go`). A pen has no ServiceAccount token today. A projected token with a dedicated audience needs an operator change.
- Egress: the dev-namespace network policy allows the public internet and the listed `podAllows`. An in-cluster broker needs a `podAllows` entry. A broker on a public URL needs none.

Spike findings (2026-12-07, by hand, local single-node microk8s 1.35.6, option 1):

Option 1 works. The broker ran in the local cluster, started with no discovery error, and exchanged a hand-minted ServiceAccount token for a real GitHub App installation token that cloned caktus/pipen. It refused a repository the policy does not name.

Cluster changes the local microk8s needed for anonymous discovery:

- microk8s ships the API server with the rbac addon disabled (authorization-mode=AlwaysAllow) and anonymous auth off, so both discovery paths returned 401 to every caller. The built-in `system:service-account-issuer-discovery` binding this research assumed is not present in this build: the object does not exist and the kubelite binary contains no such built-in role.
- The minimal change that works: (1) `microk8s enable rbac` (sets `--authorization-mode=RBAC,Node`), (2) add `--anonymous-auth=true` to `/var/snap/microk8s/current/args/kube-apiserver` and restart, (3) a ClusterRole plus ClusterRoleBinding granting `system:unauthenticated` GET on exactly `/.well-known/openid-configuration` and `/openid/v1/jwks`.
- After that both paths return 200 with no credentials and only the cluster CA as `--cacert`, from the host and from a tokenless pod. All other API paths stay 403 for anonymous (tested nodes, pods, secrets, deployments).
- Exposure: two read-only paths serving issuer metadata and public signing keys. No secrets, no writes. The operator accepted this for the real two-node tailnet-only cluster. The API-server flag flip stays a separate operator step at broker deploy time, out of scope for this ticket.

TLS trust:

- The broker pod sets `SSL_CERT_FILE` to the cluster CA mounted read-only. The API server cert carries SANs for `kubernetes.default.svc` and the node IPs and is signed by the cluster CA, so `https://kubernetes.default.svc` verifies in-cluster. The discovery document names issuer `https://kubernetes.default.svc` and `jwks_uri` `https://<node-ip>:16443/openid/v1/jwks`, both covered by those SANs.

AC results (hand run: namespace `spike`, caller SA `spike/broker-test`, audience `https://gh-token-broker.spike.local/broker`, app id 6092305):

- AC1 pass. Broker logs show `loading config`, `app permission validation` (app `pipen-broker-spike`, contents:read) and `listening` with `policies: 1`. No discovery error.
- AC2 pass. RFC 8693 form POST (`grant_type=urn:ietf:params:oauth:grant-type:token-exchange`, `subject_token_type=urn:ietf:params:oauth:token-type:id_token`, `resource=repo:caktus/pipen`, `scope=contents:read`) returned 200 with a bearer token (`expires_in: 3599`, app `pipen-broker-spike[bot]`). `git clone --depth 1 https://x-access-token:<token>@github.com/caktus/pipen.git` succeeded. The same token gets `Repository not found` on `github.com/acme/other`.
- AC3 pass. The same exchange for `repo:acme/other` returned `400 {"error":"invalid_grant","error_description":"forbidden by policy"}`. The broker audit log records the deny with no matched policy.
- Caller note: the broker rejects `subject_token_type ...:jwt`; it wants `...:id_token`.

Helm chart (`charts/gh-token-broker`), built and validated in this spike:

- The chart ships the validated pieces: Deployment, Service, ServiceAccount, the broker config as a ConfigMap, the cluster CA as a Secret for `SSL_CERT_FILE`, and the ClusterRole/ClusterRoleBinding for issuer discovery. The GitHub App key comes from a pre-created Secret (`githubApp.existingSecret`), never from values. The chart does not touch API-server args; its README states the `--anonymous-auth=true` prerequisite.
- Validated with `helm install` into the local cluster (namespace `broker`, policy pinned to `broker/broker-test`): the chart broker starts with no discovery error (AC1), refuses `repo:acme/other` with the same 400 (AC3), mints a caktus/pipen token (AC2), and `helm test` passes.

Open: nothing blocks the critical path. The App key exists (id 6092305, key at `/home/tobias/pipen/.gh-app/app.pem`). The real cluster still needs the rbac addon, the `--anonymous-auth` flag, and a staged broker image at deploy time.

<!-- tickets:approaches -->

Verdict: the approach is feasible. The highest risk is that the broker must fetch the discovery document and JWKS of a private cluster issuer. Prove that first, by hand, before any operator, chart, or CLI work.

Options:

1. gh-token-broker in the cluster, private issuer. Run the broker as a Deployment. Set the issuer to the cluster issuer and trust the cluster CA through `SSL_CERT_FILE`. Allow anonymous reads of the two discovery paths. Pro: no change to the API server flags. Con: the broker depends on the cluster API, and anonymous discovery opens two read-only paths to any caller that can reach the API.
2. gh-token-broker anywhere, public issuer. Publish the discovery document and JWKS as static files on a public https URL. Set that URL as the first `--service-account-issuer` flag and keep the old issuer as a second flag, so that existing tokens stay valid. Set `--service-account-jwks-uri` to the public JWKS. Pro: no anonymous access to the cluster API, and the broker can run outside the cluster. Con: an API server flag change, and a manual JWKS republish after a signing key rotation.
3. External Secrets Operator, `GithubAccessToken` generator. The generator mints a scoped installation token on a refresh interval into a Secret in the namespace. A pen reads it through the Secret-backed credentials of #21. Pro: no OIDC and almost no new code. Con: the token sits in a Secret, and the pen must read the live mount, because `pen-setup` copies credentials only at boot.
4. Vault with Kubernetes auth and a GitHub secrets plugin. Vault checks the token with the TokenReview API, so no issuer is exposed, and a revoked pod-bound token fails at once. Con: Vault is a large new service to run.
5. A small custom broker that calls TokenReview and then mints the installation token. Pro: no issuer exposure, and a design that fits pens. Con: new code to own. Keep this as the fallback if options 1 and 2 fail.

Recommendation: spike option 1. If anonymous discovery or TLS trust blocks it, spike option 2. Keep option 3 as the fast fallback if a pen only needs a token and the broker is not required.

Spike steps (critical path, no code changes):

1. Read the issuer and the `jwks_uri` with `kubectl get --raw /.well-known/openid-configuration`.
2. From a pod with no token, fetch both URLs with `curl --cacert <cluster CA>`. If the API refuses anonymous access, note the change it needs.
3. Run the broker image in the cluster with the cluster CA in `SSL_CERT_FILE`, one issuer, and one policy for one ServiceAccount and one repository. Make sure that it starts.
4. Mint a token by hand: `kubectl create token default -n <dev namespace> --audience <broker audience> --duration 10m`.
5. Exchange the token at the broker with a form POST (RFC 8693) and clone the private repository with the returned token.
6. Request a repository that the policy does not name, and make sure that the broker refuses it.

Out of scope for the spike: the projected token in the pen pod, the git and `gh` credential helper, the `podAllows` entry, and the docs.
