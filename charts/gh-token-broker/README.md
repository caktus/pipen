# gh-token-broker

Installs [gh-token-broker](https://github.com/abinnovision/gh-token-broker)
in the cluster: the RFC 8693 token-exchange service that swaps cluster
ServiceAccount tokens for scoped GitHub App installation tokens, gated by
CEL policies. The chart installs the broker Deployment, its Service,
ServiceAccount, and config. It also installs the cluster CA the broker
uses for TLS and the RBAC that lets the broker read the cluster OIDC
discovery paths.

The broker verifies caller tokens against the cluster issuer
(`https://kubernetes.default.svc` by default). It reads the discovery
document and JWKS from the cluster API. It holds no credential of its own.

## Cluster prerequisite (not set by this chart)

The API server must accept anonymous reads of the two discovery paths:

1. RBAC authorization on (microk8s: `microk8s enable rbac`).
2. `--anonymous-auth=true` on the API server. On microk8s, add one line to
   `/var/snap/microk8s/current/args/kube-apiserver`. Then restart the API
   server. This flag is a cluster-level operator decision. The chart never
   touches API server args.

The chart ships ClusterRole and ClusterRoleBinding
`gh-token-broker-issuer-discovery`, which grant `system:unauthenticated`
GET on exactly `/.well-known/openid-configuration` and `/openid/v1/jwks`.
Nothing else is opened to anonymous callers (everything else stays 403).
The exposed material is the issuer metadata and the public signing keys.
Keep the API reachable only from your private network, as with any other
cluster API exposure.

## Install

Create the GitHub App key Secret first (the chart references it, it does
not create it):

```sh
kubectl create secret generic gh-app -n <namespace> \
  --from-file=app.pem=<path to the App private key>
```

Then, with the cluster CA in a file:

```sh
helm install broker charts/gh-token-broker \
  --namespace broker --create-namespace \
  --set-file clusterCA=<path to the cluster CA pem> \
  --set githubApp.appId=<numeric App id> \
  --set server.issuer=<stable url> \
  --set 'oidc.issuers[0].audience=<unique audience>' \
  --set image=<staged broker image>
```

Tag each new build with a unique reference, not the default `:latest`.
That tag is mutable. The IfNotPresent pull policy will not re-pull it on
nodes that already have it. The staged image must also ship the public
roots it needs for github.com. The mounted bundle file does not replace
the image's /etc/ssl/certs directory store.

Chart defaults carry the caktus config: issuer
`https://kubernetes.default.svc`, one policy for
`system:serviceaccount:broker:broker-test` to read `caktus/pipen`. The
policy's `require`/`condition` name the caller ServiceAccount. Make sure
that SA exists in the cluster. Mint caller tokens with the configured
audience (`kubectl create token <sa> -n <ns> --audience <audience>`).
The defaults are the caktus spike config. Other fleets must override
`policies` and each issuer's `require` block before installing.

Run the test hook after deploying:

```sh
helm test broker -n broker
```

## Objects

- Every object lands in the `namespace` value (default `broker`), not in
  the Helm release namespace. Set `--namespace` and the `namespace` value
  to the same name, or use both defaults. The chart does not manage the
  namespace
- ServiceAccount `gh-token-broker`
- ClusterRole/ClusterRoleBinding `gh-token-broker-issuer-discovery`
  (anonymous GET on the two discovery paths)
- ConfigMap `gh-token-broker-config` (key `config.yaml`)
- Secret `gh-token-broker-cluster-ca` (key `ca.crt`, from value
  `clusterCA`)
- Deployment `gh-token-broker` (one replica)
- Service `gh-token-broker` (port from `server.bind`, 8080 by default)
- Test hook pod `helm test`

The ClusterRole and ClusterRoleBinding are cluster-scoped with fixed
names. Install exactly one release of this chart per cluster. A second
release collides on the cluster-scoped RBAC objects.

Every pod in the cluster can reach `POST /token`. The CEL policy is the
gate. The exposure is accepted per PI-027. The chart ships no
NetworkPolicy.

## Values

| Name                       | Type   | Description                                                                                          |
| -------------------------- | ------ | ---------------------------------------------------------------------------------------------------- |
| `image`                    | string | Broker image (full reference). The upstream publishes no image. Stage one and pin it.                |
| `imagePullPolicy`          | string | Pod image pull policy.                                                                               |
| `namespace`                | string | Namespace the broker runs in.                                                                        |
| `githubApp.appId`          | int    | Numeric GitHub App id.                                                                               |
| `githubApp.existingSecret` | string | Secret holding the App private key (create it before installing).                                    |
| `githubApp.secretKey`      | string | Key inside that Secret with the PEM key.                                                             |
| `clusterCA`                | string | Cluster CA (PEM text) the broker uses to trust the API server. Required.                             |
| `server.bind`              | string | Broker listen address in the form `:<port>`. The container, Service, and test ports derive from it.  |
| `server.issuer`            | string | Stable URL identifying this broker in its OAuth metadata.                                            |
| `oidc.clockSkewSeconds`    | int    | Clock skew allowed on token time checks.                                                             |
| `oidc.issuers`             | list   | Broker issuer entries, passed through to the config (see the broker's config.schema.json).           |
| `policies`                 | list   | CEL policies, passed through to the config.                                                          |
| `resources`                | object | Pod cpu/memory request and limit.                                                                    |
| `podAnnotations`           | map    | Extra annotations for the broker pod. Bump one after rotating the App-key Secret to force a rollout. |

## Rolling the broker pod

The broker reads its config and the mounted App key only at startup. A
`checksum/config` annotation on the pod template holds a hash over the
rendered config (the `gh-token-broker-config` ConfigMap). A `helm upgrade`
that changes any config value rolls the Deployment to a new pod with no
manual restart. The rendered config comes from `server`, `oidc`,
`githubApp.appId`, and `policies`. A values change that
leaves the config untouched (for example `resources` or `imagePullPolicy`)
leaves the hash untouched. A rollout from such a values change is the
ordinary pod-template spec change, not the checksum.

The App key lives in an external Secret the chart mounts, so a config hash
never sees it. To force a rollout when you rotate that Secret, bump a value
under `podAnnotations` and `helm upgrade` again, for example:

```sh
helm upgrade broker charts/gh-token-broker -n broker \
  --set-file clusterCA=<path to the cluster CA pem> \
  --set "podAnnotations.gh-token-broker/app-key=<rotation date or note>"
```

Note the precedence: `podAnnotations` is rendered after the computed
`checksum/config`. A `checksum/config` key you supply under it overrides
the hash and disables the config roll.

## Exchanging a token

The default policy names the caller ServiceAccount `broker-test` in
namespace `broker`. Create it once. You need it only for the caktus
default policy:

```sh
kubectl create serviceaccount broker-test -n broker
```

Then mint a caller token and exchange it:

```sh
TOK=$(kubectl create token broker-test -n broker \
  --audience <configured audience> --duration 10m)

curl -X POST http://gh-token-broker.<namespace>.svc:8080/token \
  --data-urlencode grant_type=urn:ietf:params:oauth:grant-type:token-exchange \
  --data-urlencode resource=repo:caktus/pipen \
  --data-urlencode scope=contents:read \
  --data-urlencode subject_token="$TOK" \
  --data-urlencode subject_token_type=urn:ietf:params:oauth:token-type:id_token
```

The response is a GitHub App installation token scoped to the requested
resource and the policy's grant. It stays valid until it expires.
`maxTokenLifetimeSeconds` caps the age of the caller token, the cluster
ServiceAccount token you mint. Keep it low.

## Verifying a deploy

`helm test` only proves that the broker is alive. Its test pod does a GET
on `/healthz`. It does not test the token exchange or the policy.

After installing, make sure that the exchange works. Run the two checks
from the PI-027 runbook:

1. In-policy check. Run the exchange from the
   [Exchanging a token](#exchanging-a-token) section against a repository
   the policy names. The broker answers with a GitHub App installation
   token (PI-027 AC2).
2. Out-of-policy check. Run the same command with a repository the policy
   does not name:

   ```sh
   curl -X POST http://gh-token-broker.<namespace>.svc:8080/token \
     --data-urlencode grant_type=urn:ietf:params:oauth:grant-type:token-exchange \
     --data-urlencode resource=repo:acme/other \
     --data-urlencode scope=contents:read \
     --data-urlencode subject_token="$TOK" \
     --data-urlencode subject_token_type=urn:ietf:params:oauth:token-type:id_token
   ```

   The broker answers `400` with
   `{"error":"invalid_grant","error_description":"forbidden by policy"}`
   (PI-027 AC3).

CI runs lint and template only. The broker verifies its GitHub App at
startup and it will not start without a real App key. So CI cannot run
the broker and it cannot run a real exchange.
