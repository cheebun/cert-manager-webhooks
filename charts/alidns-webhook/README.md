# alidns-webhook

A [cert-manager](https://cert-manager.io/) DNS01 webhook solver for
[Alibaba Cloud DNS](https://www.alibabacloud.com/product/dns) (Alidns). It answers ACME
DNS01 challenges by creating `_acme-challenge` TXT records through the Alidns API
(version 2015-01-09), so cert-manager can issue certificates, including wildcards, for
zones hosted on Alibaba Cloud DNS.

The contract: `Present` only adds a TXT record (other values on the same name are left
alone), and `CleanUp` deletes only the record whose value is this challenge's value. Both
are idempotent.

Source: <https://github.com/cheebun/cert-manager-webhooks> (`webhooks/alidns/`).

## Prerequisites

- Kubernetes with cert-manager installed. The chart creates cert-manager `Issuer` and
  `Certificate` objects for the webhook's own serving certificate, so cert-manager must be
  running first.
- Helm 3.
- A zone hosted on Alibaba Cloud DNS (public authoritative DNS).
- A `groupName` for the webhook API: any DNS-style name you control, for example
  `acme.example.com`.

## Credentials

Use a RAM user AccessKey, not the root account's. The webhook calls exactly three API
actions:

| API action | Used for | RAM action |
|---|---|---|
| `DescribeDomainRecords` | list TXT records on the challenge name | `alidns:DescribeDomainRecords` |
| `AddDomainRecord` | add the challenge record | `alidns:AddDomainRecord` |
| `DeleteDomainRecord` | delete the challenge record by record ID | `alidns:DeleteDomainRecord` |

All three accept resource-level authorization on a domain, ARN
`acs:alidns::{#accountId}:domain/{#DomainName}`.
Source: Alibaba Cloud DNS, "RAM permission policy actions and resources",
<https://www.alibabacloud.com/help/en/dns/api-alidns-2015-01-09-ram> (checked 2026-12-03).

Minimal custom policy for one zone (replace `<account-id>` with your Alibaba Cloud account
ID and `example.com` with your zone):

```json
{
  "Version": "1",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": [
        "alidns:DescribeDomainRecords",
        "alidns:AddDomainRecord",
        "alidns:DeleteDomainRecord"
      ],
      "Resource": [
        "acs:alidns:*:<account-id>:domain/example.com"
      ]
    }
  ]
}
```

The resource format follows the domain-scoped example in "Reference for Alibaba Cloud DNS
custom policies",
<https://www.alibabacloud.com/help/en/dns/alibaba-cloud-dns-custom-permission-policy-reference-dns>.
Permissions are granted per domain name; list each zone the webhook serves, or use
`"Resource": ["*"]` for every zone in the account. The system policy `AliyunDNSFullAccess`
also works but grants far more than the webhook needs.

## Install

```bash
helm repo add cert-manager-webhooks https://cheebun.github.io/cert-manager-webhooks
helm repo update
helm install alidns-webhook cert-manager-webhooks/alidns-webhook \
  --namespace cert-manager \
  --set groupName=acme.example.com
```

The same chart is also published as an OCI artifact on GHCR (Helm 3.8+), no `helm repo add`
needed:

```bash
helm install alidns-webhook oci://ghcr.io/cheebun/cert-manager-webhooks/charts/alidns-webhook \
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
kubectl create secret generic alidns-credentials \
  --namespace cert-manager \
  --from-literal=access-key-id="<access-key-id>" \
  --from-literal=access-key-secret="<access-key-secret>"
```

For an Issuer in another namespace, here `my-namespace`, also apply this. The subject is
the webhook's ServiceAccount: named after the release (`alidns-webhook` with the install
above, or `fullnameOverride`), in the release namespace.

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: alidns-webhook-secrets
  namespace: my-namespace
rules:
  - apiGroups: [""]
    resources: ["secrets"]
    verbs: ["get"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: alidns-webhook-secrets
  namespace: my-namespace
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: alidns-webhook-secrets
subjects:
  - kind: ServiceAccount
    name: alidns-webhook
    namespace: cert-manager
```

Leading and trailing whitespace in a Secret value is trimmed; a value that still contains
blanks or control characters is rejected.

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
            solverName: alidns
            config:
              accessKeyIdRef:
                name: alidns-credentials
                key: access-key-id
              accessKeySecretRef:
                name: alidns-credentials
                key: access-key-secret
              region: cn-hangzhou
        selector:
          dnsZones:
            - example.com
```

`solverName` must be `alidns`.

### Solver config

| Field | Required | Default | Meaning |
|---|---|---|---|
| `accessKeyIdRef.name` / `.key` | yes | none | Secret name and key holding the AccessKey ID. |
| `accessKeySecretRef.name` / `.key` | yes, unless `secretAccessKeyRef` is set | none | Secret name and key holding the AccessKey secret. |
| `secretAccessKeyRef.name` / `.key` | no | none | Older alias for `accessKeySecretRef`, used only when `accessKeySecretRef.name` is empty. |
| `region` | no | `""` | Region ID (letters, digits, `-`). Empty uses the endpoint `dns.aliyuncs.com`; a value such as `cn-hangzhou` uses `alidns.cn-hangzhou.aliyuncs.com`. |

A ref missing its `name` or `key` fails at config load with the field name. Unknown fields
are ignored. These are fixed in code, not configurable:

| Setting | Value |
|---|---|
| TXT record TTL | 600 s |
| Time budget per `Present` / `CleanUp` | 45 s |
| Per API call timeout | 30 s |
| Retries | 4 attempts with backoff (500 ms base, 8 s max) on HTTP 429, 500, 502, 503 and 504, transport errors and the throttling codes `Throttling`, `Throttling.User`, `Throttling.Api` |

## Chart values

| Key | Default | Meaning |
|---|---|---|
| `groupName` | `acme.example.com` | API group the webhook serves; must equal the Issuer's `webhook.groupName`. Set your own. |
| `logLevel` | `info` | `LOG_LEVEL` for the webhook: `debug`, `info`, `warn` or `error`. |
| `certManager.namespace` | `cert-manager` | Namespace of cert-manager's ServiceAccount, granted permission to call the webhook. |
| `certManager.serviceAccountName` | `cert-manager` | cert-manager's ServiceAccount name. |
| `replicaCount` | `1` | Webhook replicas. |
| `image.repository` | `ghcr.io/cheebun/cert-manager-webhooks/webhooks/alidns-webhook` | Image repository. |
| `image.tag` | the chart's release tag | Image tag. Empty falls back to `v<chart version>`. |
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
kubectl -n cert-manager get pods -l app.kubernetes.io/name=alidns-webhook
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
`fqdn`; never the AccessKey or the TXT value. At `info` you get `created TXT record` /
`deleted TXT record` with the record ID, and `alidns present done` or
`alidns present failed` with the error. `debug` adds one line per API call with `action`,
`requestId` and `attempt`, which Alibaba Cloud support can trace. An invalid `logLevel`
stops the pod at startup.

```bash
helm upgrade alidns-webhook cert-manager-webhooks/alidns-webhook \
  --namespace cert-manager --reuse-values --set logLevel=debug
kubectl -n cert-manager logs deploy/alidns-webhook -f
```

## Troubleshooting

**A wildcard record answers `_acme-challenge`.** If the zone has a `*` record (for example
a `*` CNAME), resolvers can answer `_acme-challenge` queries through it, so cert-manager's
self-check never sees the TXT record even though it exists in Alidns. Remove the wildcard
or narrow it so it does not cover `_acme-challenge` names.

**Wrong `groupName`.** If the Issuer's `webhook.groupName` differs from the chart's
`groupName`, cert-manager cannot reach the webhook and the challenge errors before any
Alidns call. Check that `kubectl get apiservice v1alpha1.<groupName>` exists and is
available, and that both values match exactly.

**Secret errors.** `load secret <namespace>/<name> key "<key>"` in the error means the
Secret could not be read: wrong name or key in the config, Secret in the wrong namespace,
or a namespaced Issuer outside the release namespace without the extra Role (see
[Create the Secret](#create-the-secret)).

**Permission errors.** An Alidns error carries the provider's error code and request ID.
A RAM denial means the RAM user lacks one of the three actions above for this domain:
check the policy's `Resource` names the zone exactly as it appears in Alidns (no trailing
dot).

**Wrong zone.** Without `selector.dnsZones`, cert-manager may resolve a parent zone and
call Alidns with a domain that is not in the account. Add a `dnsZones` selector as in the
example.

**Propagation.** cert-manager polls DNS until the record is visible and may call `Present`
again meanwhile; that is safe (it finds the value and adds nothing). Records are created
with TTL 600, so a resolver that cached an earlier answer for the name can keep it for up
to ten minutes.

## Upgrading from v1.0.0

The solver name, the config fields (including the `secretAccessKeyRef` alias) and the
Secret layout are unchanged; existing Issuers keep working. Behaviour changes:

- **`groupName` default** is now `acme.example.com` (was `acme.mycompany.com`). If you
  relied on the old default, set it explicitly on upgrade or every Issuer breaks.
- **ServiceAccount and Secret access (fixed in v1.1.0).** The v1.0.0 chart did not set
  `serviceAccountName`, so the pod ran as the namespace's `default` ServiceAccount, none of
  the chart's RBAC applied, and Secret reads failed. The pod now runs as the chart's own
  ServiceAccount, which can `get` Secrets only in the release namespace (v1.0.0 declared a
  cluster-wide ClusterRole that the pod never used). Put the Secret in the release
  namespace and use a ClusterIssuer, or add a Role for other namespaces as shown in
  [Create the Secret](#create-the-secret). If you granted the `default` ServiceAccount
  extra permissions as a workaround, remove them.
- **Adds only.** `Present` no longer overwrites the first TXT record on the name when its
  value differs (`UpdateDomainRecord` is gone); it adds a record, so concurrent challenges
  for the same name (for example `example.com` and `*.example.com`) no longer clobber each
  other.
- **Deletes every copy of its own value.** `CleanUp` used to stop after the first matching
  record and leave duplicates behind.
- **All pages read.** Listing used to read only the first page (20 records); it now pages
  through every result (page size 500).
- **Case-insensitive names.** Record names are matched case-insensitively, and the zone
  apex is handled correctly.
- **TTL.** TTL 600 is now sent explicitly; earlier versions sent none (600 is the API's
  default).
- **Validation.** A missing `accessKeyIdRef` or `accessKeySecretRef` now fails at config
  load with the field name, and `region` must be a region ID.
- **Timeouts and retries.** Calls honour a 45 s budget and retry transient failures; v1.0.0
  had neither.
- **New value.** `logLevel` is new.

## License

MIT. See `LICENSE` in the [repository](https://github.com/cheebun/cert-manager-webhooks).
