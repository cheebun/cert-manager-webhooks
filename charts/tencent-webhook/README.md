# tencent-webhook

A [cert-manager](https://cert-manager.io/) DNS01 webhook solver for
[Tencent Cloud DNSPod](https://cloud.tencent.com/product/cns). It answers ACME DNS01
challenges by creating `_acme-challenge` TXT records through the DNSPod API (version
2021-03-23, endpoint `dnspod.tencentcloudapi.com`), so cert-manager can issue
certificates, including wildcards, for zones hosted on DNSPod. Its solver name and config
fields match `imroc/cert-manager-webhook-dnspod`, so it can replace that webhook without
editing the solver config (see
[Replacing imroc/cert-manager-webhook-dnspod](#replacing-imroccert-manager-webhook-dnspod)).

The contract: `Present` only adds a TXT record (other values on the same name are left
alone), and `CleanUp` deletes only the record whose value is this challenge's value. Both
are idempotent.

Source: <https://github.com/cheebun/cert-manager-webhooks> (`webhooks/tencent/`).

## Prerequisites

- Kubernetes with cert-manager installed. The chart creates cert-manager `Issuer` and
  `Certificate` objects for the webhook's own serving certificate, so cert-manager must be
  running first.
- Helm 3.
- A zone hosted on DNSPod.
- A `groupName` for the webhook API: any DNS-style name you control, for example
  `acme.example.com`.

## Credentials

Use a CAM sub-user's SecretId/SecretKey, not the root account's. The webhook calls exactly
three API actions:

| API action | Used for | CAM action |
|---|---|---|
| `DescribeRecordList` | list TXT records on the challenge name | `dnspod:DescribeRecordList` |
| `CreateRecord` | add the challenge record | `dnspod:CreateRecord` |
| `DeleteRecord` | delete the challenge record by record ID | `dnspod:DeleteRecord` |

All three support resource-level authorization with the resource
`qcs::dnspod::uin/${uin}:domain/{DomainId}`, where `{DomainId}` is the zone's numeric
domain ID (`*` for every domain).
Source: Tencent Cloud DNS, authorizable resource types,
<https://cloud.tencent.com/document/product/302/105719> (checked 2026-12-03). Policy
syntax (`version` `2.0`, `dnspod:<ApiName>` actions): DNSPod, policy syntax,
<https://docs.dnspod.cn/dns/cam-policy-syntax/>.

Minimal custom policy for one zone (replace `<owner-uin>` with the root account ID and
`<domain-id>` with the zone's domain ID from the DNSPod console):

```json
{
  "version": "2.0",
  "statement": [
    {
      "effect": "allow",
      "action": [
        "dnspod:DescribeRecordList",
        "dnspod:CreateRecord",
        "dnspod:DeleteRecord"
      ],
      "resource": [
        "qcs::dnspod::uin/<owner-uin>:domain/<domain-id>"
      ]
    }
  ]
}
```

The preset policy `QcloudDNSPodFullAccess` also works but covers every DNSPod resource in
the account (<https://cloud.tencent.com/document/product/302/105720>).

## Install

```bash
helm repo add cert-manager-webhooks https://cheebun.github.io/cert-manager-webhooks
helm repo update
helm install tencent-webhook cert-manager-webhooks/tencent-webhook \
  --namespace cert-manager \
  --set groupName=acme.example.com
```

The same chart is also published as an OCI artifact on GHCR (Helm 3.8+), no `helm repo add`
needed:

```bash
helm install tencent-webhook oci://ghcr.io/cheebun/cert-manager-webhooks/charts/tencent-webhook \
  --namespace cert-manager \
  --set groupName=acme.example.com
```

`groupName` names the API group the webhook registers (`v1alpha1.<groupName>`).
cert-manager finds the webhook through it, so each Issuer's `webhook.groupName` must be
exactly the same value. Install into the namespace cert-manager runs in (`cert-manager`
above); the Secret below must live there too.

## Create the Secret

The webhook reads the SecretId and SecretKey from a Secret in the challenge's resource
namespace:

- for a **ClusterIssuer**, cert-manager's cluster resource namespace (by default the
  namespace cert-manager runs in, `cert-manager`);
- for an **Issuer**, the Issuer's own namespace.

The chart grants the webhook `get` on Secrets **only in the release namespace**. With the
install above, use a ClusterIssuer and put the Secret in `cert-manager`. A namespaced
Issuer in another namespace also needs a Role and RoleBinding there (below).

```bash
kubectl create secret generic dnspod-credentials \
  --namespace cert-manager \
  --from-literal=secretId="<secret-id>" \
  --from-literal=secretKey="<secret-key>"
```

For an Issuer in another namespace, here `my-namespace`, also apply this. The subject is
the webhook's ServiceAccount: named after the release (`tencent-webhook` with the install
above, or `fullnameOverride`), in the release namespace.

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: tencent-webhook-secrets
  namespace: my-namespace
rules:
  - apiGroups: [""]
    resources: ["secrets"]
    verbs: ["get"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: tencent-webhook-secrets
  namespace: my-namespace
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: tencent-webhook-secrets
subjects:
  - kind: ServiceAccount
    name: tencent-webhook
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
            solverName: dnspod
            config:
              secretIdRef:
                name: dnspod-credentials
                key: secretId
              secretKeyRef:
                name: dnspod-credentials
                key: secretKey
              recordLine: "默认"
              ttl: 600
        selector:
          dnsZones:
            - example.com
```

`solverName` must be `dnspod`.

### Solver config

| Field | Required | Default | Meaning |
|---|---|---|---|
| `secretIdRef.name` / `.key` | yes | none | Secret name and key holding the SecretId. |
| `secretKeyRef.name` / `.key` | yes | none | Secret name and key holding the SecretKey. |
| `recordLine` | no | `默认` | DNSPod record line for the TXT record. `默认` is DNSPod's literal name for the default line. |
| `ttl` | no | `600` | TXT record TTL in seconds; must be at least 1. DNSPod may reject a TTL below your plan's minimum. |

A ref missing its `name` or `key` fails at config load with the field name. Unknown fields
are ignored. These are fixed in code, not configurable:

| Setting | Value |
|---|---|
| Time budget per `Present` / `CleanUp` | 45 s |
| Per API call timeout | 30 s |
| Retries | 4 attempts with backoff (500 ms base, 8 s max) on HTTP 429, 500, 502, 503 and 504, network errors, `InternalError` and the `RequestLimitExceeded` codes |
| Wait after `CleanUp` | `Present` on a name cleaned up less than `ttl` seconds ago fails with "retry in …" until the TTL has passed; cert-manager retries it |

## Chart values

| Key | Default | Meaning |
|---|---|---|
| `groupName` | `acme.example.com` | API group the webhook serves; must equal the Issuer's `webhook.groupName`. Set your own. |
| `logLevel` | `info` | `LOG_LEVEL` for the webhook: `debug`, `info`, `warn` or `error`. |
| `certManager.namespace` | `cert-manager` | Namespace of cert-manager's ServiceAccount, granted permission to call the webhook. |
| `certManager.serviceAccountName` | `cert-manager` | cert-manager's ServiceAccount name. |
| `replicaCount` | `1` | Webhook replicas. |
| `image.repository` | `ghcr.io/cheebun/cert-manager-webhooks/webhooks/tencent-webhook` | Image repository. |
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
kubectl -n cert-manager get pods -l app=tencent-webhook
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
`fqdn`; never the SecretId, SecretKey or TXT value. At `info` you get
`dnspod present done` or `dnspod present failed` with the error, which includes the
DNSPod error code and request ID. `debug` adds one line per API call with `action` and
`attempt`. An invalid `logLevel` stops the pod at startup.

```bash
helm upgrade tencent-webhook cert-manager-webhooks/tencent-webhook \
  --namespace cert-manager --reuse-values --set logLevel=debug
kubectl -n cert-manager logs deploy/tencent-webhook -f
```

## Troubleshooting

**A wildcard record answers `_acme-challenge`.** If the zone has a `*` record (for example
a `*` CNAME), DNSPod answers `_acme-challenge` queries through it, so cert-manager's
self-check never sees the TXT record even though it exists in DNSPod. Remove the wildcard
or narrow it so it does not cover `_acme-challenge` names.

**Wrong `groupName`.** If the Issuer's `webhook.groupName` differs from the chart's
`groupName`, cert-manager cannot reach the webhook and the challenge errors before any
DNSPod call. Check that `kubectl get apiservice v1alpha1.<groupName>` exists and is
available, and that both values match exactly.

**Secret errors.** `load secret <namespace>/<name> key "<key>"` in the error means the
Secret could not be read: wrong name or key in the config, Secret in the wrong namespace,
or a namespaced Issuer outside the release namespace without the extra Role (see
[Create the Secret](#create-the-secret)).

**Permission errors.** A DNSPod error shows as `dnspod api: <code>: <message> (request
<id>)`. A CAM denial means the sub-user lacks one of the three actions above for this
domain: check the policy's `resource` uses the zone's domain ID.

**Wrong zone.** Without `selector.dnsZones`, cert-manager may resolve a parent zone and
call DNSPod with a domain that is not in the account. Add a `dnsZones` selector as in the
example.

**Propagation.** cert-manager polls DNS until the record is visible and may call `Present`
again meanwhile; that is safe (it finds the value and adds nothing). Records use the
configured `ttl` (600 by default), so a resolver that cached an earlier answer for the name
can keep it that long.

cert-manager solves the challenges for one name one after another, and an apex and its
wildcard share `_acme-challenge.<name>`. If the second value were added right after the
first was deleted, a CA resolver that cached the first answer would fail the second
authorization with `Incorrect TXT record`. So after `CleanUp` the webhook makes `Present`
on the same name wait out the `ttl` (logged as `dnspod present waiting for resolver
caches`): issuing an apex plus its wildcard takes up to one `ttl` longer. The wait is kept
in memory; a webhook restart forgets it.

## Upgrading from v1.0.0

The solver name, the config fields and defaults, and the Secret layout are unchanged;
existing Issuers keep working. Behaviour changes:

- **`groupName` default** is now `acme.example.com` (was `acme.mycompany.com`). If you
  relied on the old default, set it explicitly on upgrade or every Issuer breaks.
- **Adds only.** `Present` no longer overwrites the first TXT record on the name when its
  value differs (`ModifyRecord` is gone); it adds a record, so concurrent challenges for
  the same name (for example `example.com` and `*.example.com`) no longer clobber each
  other.
- **Deletes only its own value.** `CleanUp` used to delete every TXT record on the name
  ("record value does not match, delete anyway").
- **All pages read.** Listing used to read only the first page; it now pages through every
  result (limit 3000).
- **No credential cache.** v1.0.0 kept an API client per SecretId/SecretKey for the life of
  the pod; clients are now built per request and dropped.
- **Timeouts and retries.** Calls honour a 45 s budget (the SDK's 60 s default exceeded
  kube-apiserver's request timeout) and retry transient failures.
- **Logging.** Full requests and responses, including TXT values, are no longer logged.
- **Case-insensitive names.** Record names are matched case-insensitively, and the zone
  apex is handled correctly.
- **Validation.** A missing `secretIdRef` or `secretKeyRef` now fails at config load with
  the field name; `ttl` below 1 is rejected.
- **Pod hardening.** The container now runs non-root with all capabilities dropped and the
  `RuntimeDefault` seccomp profile.

## Replacing imroc/cert-manager-webhook-dnspod

This webhook uses the same solver name (`dnspod`) and the same config fields with the same
defaults (`secretIdRef`, `secretKeyRef`, `recordLine` default `默认`, `ttl` default 600)
as `imroc/cert-manager-webhook-dnspod`, so the `config` block of an existing Issuer can
stay as it is. What differs:

- **`groupName`.** imroc's chart defaults to `acme.dnspod.com`. Two webhooks cannot serve
  the same `groupName` at once, because each registers the APIService
  `v1alpha1.<groupName>`.
- **Secret location.** This chart lets the webhook read Secrets only in its release
  namespace. imroc's README puts the Secret in `cert-manager`; install this chart there too
  and the existing Secret works for a ClusterIssuer. An Issuer in another namespace needs
  the extra Role from [Create the Secret](#create-the-secret).
- **ClusterIssuer ownership.** If imroc's chart created your ClusterIssuer
  (`clusterIssuer.enabled=true`), `helm uninstall` of that release deletes it. Recreate it
  as your own manifest before uninstalling.

Run both side by side first, with a different `groupName`:

1. Install this chart with a new `groupName`, for example `acme.example.com`, in
   `cert-manager` (see [Install](#install)).
2. Create a second ClusterIssuer, for example `letsencrypt-staging-tencent`, with the same
   `config` block as the current one but `groupName: acme.example.com`, and issue a test
   Certificate from it.
3. Once it is `Ready`, change `groupName` in your production Issuers to
   `acme.example.com`. Nothing else in them changes.
4. Uninstall imroc's release after no Issuer uses its `groupName`.

Alternatively, after uninstalling imroc's release, install this chart with
`--set groupName=acme.dnspod.com` (or whatever value your Issuers use) and leave the
Issuers untouched. Challenges started while no webhook serves that `groupName` fail and
are retried by cert-manager.

## License

MIT. See `LICENSE` in the [repository](https://github.com/cheebun/cert-manager-webhooks).
