# volcengine-webhook

A [cert-manager](https://cert-manager.io/) DNS01 webhook solver for
[Volcengine DNS](https://www.volcengine.com/product/TrafficRoute) (TrafficRoute DNS). It
answers ACME DNS01 challenges by creating `_acme-challenge` TXT records through the
Volcengine DNS OpenAPI (version 2018-08-01), so cert-manager can issue certificates,
including wildcards, for zones hosted on Volcengine DNS.

The contract: `Present` only adds a TXT record (other values on the same name are left
alone), and `CleanUp` deletes only the record whose value is this challenge's value. Both
are idempotent.

Source: <https://github.com/cheebun/cert-manager-webhooks> (`webhooks/volcengine/`).

> **Status: validated against the live Volcengine API (2026-12-04).** v1.0.0 passed the
> shared conformance suite on a real zone and issued Let's Encrypt staging and production
> certificates for a name plus its wildcard, with the default `host`
> (`open.volcengineapi.com`) and `region` (`cn-beijing`). The API returned the pinned codes
> for duplicate (`ErrDBDuplicated`) and missing (`ErrDBNotFound`) records. Throttling
> (`FlowLimitExceeded`) was not hit, so its handling is tested against a fake only.

## Prerequisites

- Kubernetes with cert-manager installed. The chart creates cert-manager `Issuer` and
  `Certificate` objects for the webhook's own serving certificate, so cert-manager must be
  running first.
- Helm 3.
- A zone hosted on Volcengine DNS (public DNS, not PrivateZone).
- A `groupName` for the webhook API: any DNS-style name you control, for example
  `acme.example.com`.

## Credentials

Use an IAM sub-user's AccessKey, not the root account's. The webhook calls exactly four
API actions of the DNS service (service code `dns`):

| API action | Used for |
|---|---|
| `ListZones` | look up the zone's ID by exact name, once per request |
| `ListRecords` | list TXT records on the challenge name |
| `CreateRecord` | add the challenge record |
| `DeleteRecord` | delete the challenge record by record ID |

Volcengine documents two system policies for DNS, `DNSReadOnlyAccess` and `DNSFullAccess`,
and allows custom policies
(<https://docs.volcengine.com/docs/TrafficRouteDNSSuite/Accesscontrolandresourcemanagement?lang=zh>,
checked 2026-12-03). `DNSReadOnlyAccess` cannot create or delete records, so with system
policies alone the sub-user needs `DNSFullAccess`.

**Unconfirmed:** the IAM action names for a custom policy limited to the four actions
above. The public docs list the API actions but not their IAM action strings or resource
format, so no policy JSON is given here. To narrow access, create a custom policy in the
IAM console (<https://docs.volcengine.com/docs/iam/create-custom-policy?lang=zh>) that
allows only these four actions for Cloud DNS, and test it with a staging certificate
before relying on it.

## Install

```bash
helm repo add cert-manager-webhooks https://cheebun.github.io/cert-manager-webhooks
helm repo update
helm install volcengine-webhook cert-manager-webhooks/volcengine-webhook \
  --namespace cert-manager \
  --set groupName=acme.example.com
```

The same chart is also published as an OCI artifact on GHCR (Helm 3.8+), no `helm repo add`
needed:

```bash
helm install volcengine-webhook oci://ghcr.io/cheebun/cert-manager-webhooks/charts/volcengine-webhook \
  --namespace cert-manager \
  --set groupName=acme.example.com
```

`groupName` names the API group the webhook registers (`v1alpha1.<groupName>`).
cert-manager finds the webhook through it, so each Issuer's `webhook.groupName` must be
exactly the same value. Install into the namespace cert-manager runs in (`cert-manager`
above); the Secret below must live there too.

## Create the Secret

The webhook reads the AccessKey from a Secret in the challenge's resource namespace:

- for a **ClusterIssuer**, cert-manager's cluster resource namespace (by default the
  namespace cert-manager runs in, `cert-manager`);
- for an **Issuer**, the Issuer's own namespace.

The chart grants the webhook `get` on Secrets **only in the release namespace**. With the
install above, use a ClusterIssuer and put the Secret in `cert-manager`. A namespaced
Issuer in another namespace also needs a Role and RoleBinding there (below).

```bash
kubectl create secret generic volcengine-dns \
  --namespace cert-manager \
  --from-literal=access-key-id="<access-key-id>" \
  --from-literal=secret-access-key="<secret-access-key>"
```

For an Issuer in another namespace, here `my-namespace`, also apply this. The subject is
the webhook's ServiceAccount: named after the release (`volcengine-webhook` with the install
above, or `fullnameOverride`), in the release namespace.

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: volcengine-webhook-secrets
  namespace: my-namespace
rules:
  - apiGroups: [""]
    resources: ["secrets"]
    verbs: ["get"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: volcengine-webhook-secrets
  namespace: my-namespace
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: volcengine-webhook-secrets
subjects:
  - kind: ServiceAccount
    name: volcengine-webhook
    namespace: cert-manager
```

Leading and trailing whitespace in a Secret value is trimmed.

## ClusterIssuer

This example uses the Let's Encrypt staging endpoint; switch to
`https://acme-v02.api.letsencrypt.org/directory` once it works.

```yaml
apiVersion: cert-manager.io/v1
kind: ClusterIssuer
metadata:
  name: letsencrypt-staging
spec:
  acme:
    server: https://acme-staging-v02.api.letsencrypt.org/directory
    email: admin@example.com
    privateKeySecretRef:
      name: letsencrypt-staging-account-key
    solvers:
      - dns01:
          webhook:
            groupName: acme.example.com
            solverName: volcengine
            config:
              accessKeyIdRef:
                name: volcengine-dns
                key: access-key-id
              secretAccessKeyRef:
                name: volcengine-dns
                key: secret-access-key
              region: cn-beijing
              host: open.volcengineapi.com
              ttl: 600
        selector:
          dnsZones:
            - example.com
```

`solverName` must be `volcengine`.

### Solver config

| Field | Required | Default | Meaning |
|---|---|---|---|
| `accessKeyIdRef.name` / `.key` | yes | none | Secret name and key holding the AccessKey ID. |
| `secretAccessKeyRef.name` / `.key` | yes | none | Secret name and key holding the secret access key. |
| `region` | no | `cn-beijing` | Volcengine OpenAPI region ID used to sign requests (an API setting, not where your cluster runs). Must not be empty when set. |
| `host` | no | `open.volcengineapi.com` | OpenAPI host. A bare hostname: no scheme, path or port; requests always use HTTPS. |
| `ttl` | no | `600` | TXT record TTL in seconds, 1 to 86400. Volcengine enforces its own per-plan minimum (600 on the free plan) and rejects lower values. |

The config is strict, unlike the other providers in this repository: unknown fields
(for example a typo such as `accessKeyRef`) are rejected, and a field that is present
with an empty or zero value is an error rather than falling back to the default. A ref
missing its `name` or `key` fails at config load with the field name. These are fixed in
code, not configurable:

| Setting | Value |
|---|---|
| Time budget per `Present` / `CleanUp` | 45 s |
| Per API call timeout | 30 s |
| Retries | 4 attempts with backoff (500 ms base, 8 s max) on HTTP 429, 500, 502, 503 and 504, transport errors and the codes `FlowLimitExceeded`, `ErrInternalServer`, `InternalError`, `InternalServiceTimeout`, `ServiceUnavailableTemp`, `InternalServiceError` |

## Chart values

| Key | Default | Meaning |
|---|---|---|
| `groupName` | `acme.example.com` | API group the webhook serves; must equal the Issuer's `webhook.groupName`. Set your own. |
| `logLevel` | `info` | `LOG_LEVEL` for the webhook: `debug`, `info`, `warn` or `error`. |
| `certManager.namespace` | `cert-manager` | Namespace of cert-manager's ServiceAccount, granted permission to call the webhook. |
| `certManager.serviceAccountName` | `cert-manager` | cert-manager's ServiceAccount name. |
| `replicaCount` | `1` | Webhook replicas. |
| `image.repository` | `ghcr.io/cheebun/cert-manager-webhooks/webhooks/volcengine-webhook` | Image repository. |
| `image.tag` | the chart's release tag | Image tag. Empty falls back to the chart's `appVersion`, which has no `v` prefix and does not match the published tags, so keep it set. |
| `image.pullPolicy` | `IfNotPresent` | Image pull policy. |
| `nameOverride` | `""` | Overrides the chart name in resource names and labels. |
| `fullnameOverride` | `""` | Overrides the full resource name (also the ServiceAccount name). |
| `service.type` | `ClusterIP` | Service type. |
| `service.port` | `443` | Service port. |
| `resources` | `{}` | Container resources. |
| `nodeSelector` | `{}` | Pod node selector. |
| `tolerations` | `[]` | Pod tolerations. |
| `affinity` | `{}` | Pod affinity. |

## Verify

```bash
kubectl -n cert-manager get pods -l app=volcengine-webhook
kubectl get apiservice v1alpha1.acme.example.com   # AVAILABLE should be True
```

Then request a certificate and follow the challenge:

```yaml
apiVersion: cert-manager.io/v1
kind: Certificate
metadata:
  name: example-com
  namespace: default
spec:
  secretName: example-com-tls
  issuerRef:
    name: letsencrypt-staging
    kind: ClusterIssuer
  dnsNames:
    - example.com
    - "*.example.com"
```

```bash
kubectl get certificate -n default
kubectl get challenges -n default
kubectl describe challenges -n default
```

Logs are JSON on stdout. Each line carries `op` (`present` or `cleanup`), `zone` and
`fqdn`; never the AccessKey or the TXT value. At `info` you get `DNS01 challenge` when a
call starts and `DNS01 challenge failed` with the error, which includes the HTTP status,
Volcengine error code and request ID. `debug` adds `DNS01 challenge done` and one line per
API call with `action`, `status`, `request_id` and `code`. An invalid `logLevel` stops the
pod at startup.

```bash
helm upgrade volcengine-webhook cert-manager-webhooks/volcengine-webhook \
  --namespace cert-manager --reuse-values --set logLevel=debug
kubectl -n cert-manager logs deploy/volcengine-webhook -f
```

## Troubleshooting

**A wildcard record answers `_acme-challenge`.** If the zone has a `*` record (for example
a `*` CNAME), resolvers can answer `_acme-challenge` queries through it, so cert-manager's
self-check never sees the TXT record even though it exists in Volcengine DNS. Remove the
wildcard or narrow it so it does not cover `_acme-challenge` names.

**Wrong `groupName`.** If the Issuer's `webhook.groupName` differs from the chart's
`groupName`, cert-manager cannot reach the webhook and the challenge errors before any
Volcengine call. Check that `kubectl get apiservice v1alpha1.<groupName>` exists and is
available, and that both values match exactly.

**Config errors.** `volcengine: decode config` with `unknown field` means a misspelt or
unsupported field in `config`; the error names it.

**Secret errors.** `load secret <namespace>/<name> key "<key>"` in the error means the
Secret could not be read: wrong name or key in the config, Secret in the wrong namespace,
or a namespaced Issuer outside the release namespace without the extra Role (see
[Create the Secret](#create-the-secret)).

**Zone not found.** `zone example.com. not found in this account` means `ListZones` found
no zone with that exact name for this AccessKey: the zone is in another account, or the
sub-user cannot see it.

**Permission errors.** A Volcengine error shows as
`volcengine api: http <status>, code "<code>" (<n>), request id "<id>": <message>`. An
authorization failure means the sub-user's policy lacks one of the four actions above.

**Wrong zone.** Without `selector.dnsZones`, cert-manager may resolve a parent zone and
call Volcengine with a domain that is not in the account. Add a `dnsZones` selector as in
the example.

**Propagation.** cert-manager polls DNS until the record is visible and may call `Present`
again meanwhile; that is safe (it finds the value and adds nothing). Records use the
configured `ttl` (600 by default), so a resolver that cached an earlier answer for the name
can keep it that long.

## Upgrading

New in v1.0.0; there is no earlier release to upgrade from.

## License

MIT. See `LICENSE` in the [repository](https://github.com/cheebun/cert-manager-webhooks).
