# spaceship-webhook

A [cert-manager](https://cert-manager.io/) DNS01 webhook solver for
[Spaceship](https://www.spaceship.com/) DNS. It answers ACME DNS01 challenges by creating
`_acme-challenge` TXT records through the Spaceship API.

The contract: `Present` only adds a TXT record (other values on the same name are left
alone), and `CleanUp` deletes only the record whose value is this challenge's value. Both
are idempotent.

Source: <https://github.com/cheebun/cert-manager-webhooks> (`webhooks/spaceship/`).

## Prerequisites

- Kubernetes with cert-manager installed. The chart creates cert-manager `Issuer` and
  `Certificate` objects for the webhook's own serving certificate, so cert-manager must be
  running first.
- Helm 3.
- A Spaceship account that holds the domain, using Spaceship DNS.
- A `groupName` for the webhook API: any DNS-style name you control, for example
  `acme.example.com`.

## Credentials

The webhook needs a Spaceship API key and its API secret, sent as the `X-API-Key` and
`X-API-Secret` headers.

1. Open API Manager (<https://www.spaceship.com/application/api-manager/>) and use
   **New API key**.
2. Grant only these scopes:

   | Scope | Used for |
   |---|---|
   | `dnsrecords:read` | `GET /v1/dns/records/{domain}`: list the zone's records |
   | `dnsrecords:write` | `PUT` (add the TXT record) and `DELETE` (remove it) on the same path |

   The webhook calls no other endpoint, so no `domains:*`, `contacts:*` or other scope is
   needed.

**Rate limits** (per the API reference): listing records 300 requests per user per 300 s;
saving records and deleting records 300 requests each per user, per domain, per 300 s.
Above that the API answers HTTP 429, which the webhook retries (4 attempts with backoff).
A list request returns at most 100 records, so each `Present` or `CleanUp` makes one list
request per 100 records in the zone, plus one write.

Source: Spaceship API documentation (<https://docs.spaceship.dev/>): "API key setup",
"Required Permissions" and "Rate Limits" of the DNS records operations, checked
2026-12-03. Whether a key can be restricted by source IP is not stated there
(unconfirmed).

The webhook never follows redirects, so the credential headers never leave the API host,
and it never logs the credentials or the TXT value.

## Install

```bash
helm repo add cert-manager-webhooks https://cheebun.github.io/cert-manager-webhooks
helm repo update
helm install spaceship-webhook cert-manager-webhooks/spaceship-webhook \
  --namespace cert-manager \
  --set groupName=acme.example.com
```

The same chart is also published as an OCI artifact on GHCR (Helm 3.8+), no `helm repo add`
needed:

```bash
helm install spaceship-webhook oci://ghcr.io/cheebun/cert-manager-webhooks/charts/spaceship-webhook \
  --namespace cert-manager \
  --set groupName=acme.example.com
```

`groupName` names the API group the webhook registers (`v1alpha1.<groupName>`).
cert-manager finds the webhook through it, so each Issuer's `webhook.groupName` must be
exactly the same value. Install into the namespace cert-manager runs in (`cert-manager`
above); the Secret below must live there too.

## Create the Secret

The webhook reads both values from Secrets in the challenge's resource namespace:

- for a **ClusterIssuer**, cert-manager's cluster resource namespace (by default the
  namespace cert-manager runs in, `cert-manager`);
- for an **Issuer**, the Issuer's own namespace.

The chart grants the webhook `get` on Secrets **only in the release namespace**, through a
Role. So install the webhook in the `cert-manager` namespace (as above), put the Secret
there, and use a ClusterIssuer or Issuers in that namespace.

For an Issuer in another namespace, grant the webhook's ServiceAccount (`spaceship-webhook`
with the install above; it follows `fullnameOverride`) read access to Secrets there:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: spaceship-webhook:secrets-reader
  namespace: my-app
rules:
  - apiGroups: [""]
    resources: ["secrets"]
    verbs: ["get"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: spaceship-webhook:secrets-reader
  namespace: my-app
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: spaceship-webhook:secrets-reader
subjects:
  - kind: ServiceAccount
    name: spaceship-webhook
    namespace: cert-manager
```

Then create the Secret in that namespace instead of `cert-manager`.

```bash
kubectl create secret generic spaceship-credentials \
  --namespace cert-manager \
  --from-literal=api-key="<api-key>" \
  --from-literal=api-secret="<api-secret>"
```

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
            solverName: spaceship
            config:
              apiKeyRef:
                name: spaceship-credentials
                key: api-key
              apiSecretRef:
                name: spaceship-credentials
                key: api-secret
        selector:
          dnsZones:
            - example.com
```

`solverName` must be `spaceship`.

### Solver config

| Field | Required | Default | Meaning |
|---|---|---|---|
| `apiKeyRef.name` | yes | none | Name of the Secret holding the API key. |
| `apiKeyRef.key` | yes | none | Key inside that Secret whose value is the API key. |
| `apiSecretRef.name` | yes | none | Name of the Secret holding the API secret (may be the same Secret). |
| `apiSecretRef.key` | yes | none | Key inside that Secret whose value is the API secret. |

Unknown fields are ignored. These are fixed in code, not configurable:

| Setting | Value |
|---|---|
| TXT record TTL | 60 s |
| Time budget per `Present` / `CleanUp` | 45 s |
| Per API call timeout | 30 s |
| Retries | 4 attempts with backoff (500 ms base, 8 s max) on HTTP 429, 500, 502, 503 and 504 and on transport errors |

## Chart values

| Key | Default | Meaning |
|---|---|---|
| `groupName` | `acme.example.com` | API group the webhook serves; must equal the Issuer's `webhook.groupName`. Set your own. |
| `logLevel` | `info` | `LOG_LEVEL` for the webhook: `debug`, `info`, `warn` or `error`. |
| `certManager.namespace` | `cert-manager` | Namespace of cert-manager's ServiceAccount, granted permission to call the webhook. |
| `certManager.serviceAccountName` | `cert-manager` | cert-manager's ServiceAccount name. |
| `replicaCount` | `1` | Webhook replicas. |
| `image.repository` | `ghcr.io/cheebun/cert-manager-webhooks/webhooks/spaceship-webhook` | Image repository. |
| `image.tag` | the chart's release tag | Image tag; if set empty, the chart's `appVersion` is used. |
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
kubectl -n cert-manager get pods -l app=spaceship-webhook
kubectl get apiservice v1alpha1.acme.example.com   # AVAILABLE should be True
```

Then request a certificate and follow the challenge:

```bash
kubectl get challenges -A
kubectl describe challenge "<name>" -n "<namespace>"
```

Logs are JSON on stdout. Each line carries `op` (`present` or `cleanup`), `zone` and
`fqdn`; never a credential or the TXT value. Every call logs `DNS01 challenge` at `info`,
and a failure logs `DNS01 challenge failed` with the error. Set `logLevel=debug` to also
see `DNS01 challenge done`:

```bash
helm upgrade spaceship-webhook cert-manager-webhooks/spaceship-webhook \
  --namespace cert-manager --reuse-values --set logLevel=debug
kubectl -n cert-manager logs deploy/spaceship-webhook -f
```

## Troubleshooting

**A wildcard record answers `_acme-challenge`.** If the zone has a `*` record (for example
a `*` CNAME), resolvers can answer `_acme-challenge` queries through it, so cert-manager's
self-check never sees the TXT record even though it exists at Spaceship. Remove the
wildcard or narrow it so it does not cover `_acme-challenge` names.

**Wrong `groupName`.** If the Issuer's `webhook.groupName` differs from the chart's
`groupName`, cert-manager cannot reach the webhook and the challenge errors before any
Spaceship call. Check that `kubectl get apiservice v1alpha1.<groupName>` exists and is
available, and that both values match exactly.

**Secret errors.** An error starting `spaceship: apiKeyRef:` or `spaceship: apiSecretRef:`
means that Secret could not be read: wrong name or key, Secret in the wrong namespace, or
a namespaced Issuer outside the release namespace (see
[Create the Secret](#create-the-secret)).

**Authentication errors.** API errors show as
`spaceship API: HTTP <status> <error-code> (operation <id>): <detail>`. Per the API
reference, 401 means the request was not authorized (wrong key or secret) and 403 means
the key lacks a scope (`dnsrecords:read` or `dnsrecords:write`). Quote the operation ID if
you contact Spaceship support.

**Zone not in the account.** A list that returns 404 is treated as an empty zone, so
`Present` goes on to the write, which then fails with HTTP 404. Check that the domain is
in this Spaceship account, and add `selector.dnsZones` so cert-manager does not resolve a
parent zone.

**HTTP 429.** The rate limits above were exceeded, typically by many certificates on one
large zone at once. The webhook retries; cert-manager retries the challenge later.

**Propagation.** cert-manager polls DNS until the record is visible and may call `Present`
again meanwhile; that is safe (the API treats an identical record as an update of its TTL,
so nothing is duplicated). Records are created with TTL 60.

## Upgrading from v1.0.0

The solver name, the config fields and the Secret layout are unchanged; existing Issuers
keep working. Behaviour changes:

- **`groupName` default** is now `acme.example.com` (was `acme.mycompany.com`). If you
  relied on the old default, set it explicitly on upgrade or every Issuer breaks.
- **Client-side filtering.** Earlier versions sent `name` and `type` query parameters that
  the API does not document, and no `skip`. The webhook now pages through the whole zone
  with `take` and `skip` and keeps only TXT records at the challenge name itself.
- **Single-record DELETE.** Earlier versions sent every listed record to `DELETE`
  regardless of type or value. If the API ignored the unsupported filters, that could
  delete unrelated records, including A, CNAME or MX records, on CleanUp. Each `DELETE` now
  carries exactly one TXT record: the challenge's name and value. If you ran an earlier
  version against a zone, check it for missing records.
- **`force: false`.** Records are saved with the API's conflict checker on (earlier
  versions sent `force: true`, which turns it off). A write that conflicts with an existing
  record now fails instead of being forced.
- **Apex** names are sent as `@` (were an empty string).
- **Config validated up front.** A missing `apiKeyRef` or `apiSecretRef` name or key now
  fails with a clear config error instead of a later Secret error.
- **Redirects refused**, so the credential headers cannot be sent to another host.
- **Timeouts and retries.** Calls honour a 45 s budget and retry transient failures.
- **New values and pod hardening.** `logLevel` is new; the container now runs non-root
  with all capabilities dropped and the `RuntimeDefault` seccomp profile.

## License

MIT. See `LICENSE` in the [repository](https://github.com/cheebun/cert-manager-webhooks).
