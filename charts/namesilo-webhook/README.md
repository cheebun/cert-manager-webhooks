# namesilo-webhook

A [cert-manager](https://cert-manager.io/) DNS01 webhook solver for
[NameSilo](https://www.namesilo.com/) DNS. It answers ACME DNS01 challenges by creating
`_acme-challenge` TXT records through the NameSilo API.

The contract: `Present` only adds a TXT record (other values on the same name are left
alone), and `CleanUp` deletes only the record whose value is this challenge's value. Both
are idempotent.

Source: <https://github.com/cheebun/cert-manager-webhooks> (`webhooks/namesilo/`).

## Prerequisites

- Kubernetes with cert-manager installed. The chart creates cert-manager `Issuer` and
  `Certificate` objects for the webhook's own serving certificate, so cert-manager must be
  running first.
- Helm 3.
- A NameSilo account that holds the domain, using NameSilo's DNS.
- A `groupName` for the webhook API: any DNS-style name you control, for example
  `acme.example.com`.

## Credentials

The webhook needs one NameSilo API key.

1. Sign in to NameSilo and open **API Manager** from the account menu.
2. Select the option to generate a new API key and submit the form. NameSilo shows the key
   only once, after submission; it cannot be retrieved later, and the only recovery is to
   generate a new key.

Source: NameSilo support, "API Manager"
(<https://www.namesilo.com/support/v2/articles/account-options/api-manager>), checked
2026-12-03.

**Scope.** That article describes no per-key permissions: it warns that the API gives
"access to potentially sensitive information as well as modification to domain settings".
Treat the key as an account-wide credential. Whether NameSilo offers any narrower or
read-only key is unconfirmed; do not rely on one.

**IP restriction.** API Manager accepts up to 5 IP addresses; when any are set, only
requests from those addresses can use the API on the account. Leaving all fields blank
allows every address. (Same source.) The webhook calls NameSilo from the pod's egress IP.
If your cluster's egress IP can change (cloud NAT, autoscaled nodes, nodes with their own
public IPs), either keep the list blank or route the webhook through a fixed egress IP and
list that. With a restriction that does not match, every call fails and certificates stop
renewing. The exact reply code NameSilo returns in that case is unconfirmed.

The key travels in the request query string, as the NameSilo API requires. The webhook
strips it from every error it returns and never logs it.

## Install

```bash
helm repo add cert-manager-webhooks https://cheebun.github.io/cert-manager-webhooks
helm repo update
helm install namesilo-webhook cert-manager-webhooks/namesilo-webhook \
  --namespace cert-manager \
  --set groupName=acme.example.com
```

The same chart is also published as an OCI artifact on GHCR (Helm 3.8+), no `helm repo add`
needed:

```bash
helm install namesilo-webhook oci://ghcr.io/cheebun/cert-manager-webhooks/charts/namesilo-webhook \
  --namespace cert-manager \
  --set groupName=acme.example.com
```

`groupName` names the API group the webhook registers (`v1alpha1.<groupName>`).
cert-manager finds the webhook through it, so each Issuer's `webhook.groupName` must be
exactly the same value. Install into the namespace cert-manager runs in (`cert-manager`
above); the Secret below must live there too.

## Create the Secret

The webhook reads the key from a Secret in the challenge's resource namespace:

- for a **ClusterIssuer**, cert-manager's cluster resource namespace (by default the
  namespace cert-manager runs in, `cert-manager`);
- for an **Issuer**, the Issuer's own namespace.

The chart grants the webhook `get` on Secrets **only in the release namespace**, through a
Role. So install the webhook in the `cert-manager` namespace (as above), put the Secret
there, and use a ClusterIssuer or Issuers in that namespace.

For an Issuer in another namespace, grant the webhook's ServiceAccount (`namesilo-webhook`
with the install above; it follows `fullnameOverride`) read access to Secrets there:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: namesilo-webhook:secrets-reader
  namespace: my-app
rules:
  - apiGroups: [""]
    resources: ["secrets"]
    verbs: ["get"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: namesilo-webhook:secrets-reader
  namespace: my-app
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: namesilo-webhook:secrets-reader
subjects:
  - kind: ServiceAccount
    name: namesilo-webhook
    namespace: cert-manager
```

Then create the Secret in that namespace instead of `cert-manager`.

```bash
kubectl create secret generic namesilo-credentials \
  --namespace cert-manager \
  --from-literal=apiKey="<api-key>"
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
            solverName: namesilo
            config:
              apiKey:
                name: namesilo-credentials
                key: apiKey
        selector:
          dnsZones:
            - example.com
```

`solverName` must be `namesilo`.

### Solver config

| Field | Required | Default | Meaning |
|---|---|---|---|
| `apiKey.name` | yes | none | Name of the Secret holding the API key. |
| `apiKey.key` | yes | none | Key inside that Secret whose value is the API key. |

Unknown fields are ignored. These are fixed in code, not configurable:

| Setting | Value |
|---|---|
| TXT record TTL | 3600 s (sent as `rrttl`) |
| Time budget per `Present` / `CleanUp` | 45 s |
| Per API call timeout | 30 s |
| Retries | 4 attempts with backoff (500 ms base, 8 s max) on HTTP 429, 500, 502, 503 and 504, transport errors and NameSilo reply codes 115 and 400 |

## Chart values

| Key | Default | Meaning |
|---|---|---|
| `groupName` | `acme.example.com` | API group the webhook serves; must equal the Issuer's `webhook.groupName`. Set your own. |
| `logLevel` | `info` | `LOG_LEVEL` for the webhook: `debug`, `info`, `warn` or `error`. |
| `certManager.namespace` | `cert-manager` | Namespace of cert-manager's ServiceAccount, granted permission to call the webhook. |
| `certManager.serviceAccountName` | `cert-manager` | cert-manager's ServiceAccount name. |
| `replicaCount` | `1` | Webhook replicas. |
| `image.repository` | `ghcr.io/cheebun/cert-manager-webhooks/webhooks/namesilo-webhook` | Image repository. |
| `image.tag` | the chart's release tag | Image tag. Must not be empty. |
| `image.pullPolicy` | `IfNotPresent` | Image pull policy. |
| `nameOverride` | `""` | Overrides the chart name in resource names and labels. |
| `fullnameOverride` | `""` | Overrides the full resource name (also the ServiceAccount name). |
| `service.type` | `ClusterIP` | Service type. |
| `service.port` | `443` | Service port. |
| `podLabels` | `{}` | Extra labels on the pod. |
| `resources` | `{}` | Container resources. |
| `nodeSelector` | `{}` | Pod node selector. |
| `tolerations` | `[]` | Pod tolerations. |
| `affinity` | `{}` | Pod affinity. |

## Verify

```bash
kubectl -n cert-manager get pods -l app=namesilo-webhook
kubectl get apiservice v1alpha1.acme.example.com   # AVAILABLE should be True
```

Then request a certificate and follow the challenge:

```bash
kubectl get challenges -A
kubectl describe challenge "<name>" -n "<namespace>"
```

Logs are JSON on stdout. Each line carries `action` (`present` or `cleanup`), `zone` and
`fqdn`; never the key or the TXT value. A success logs `done` at `info`. For more detail,
including `start` lines, set `logLevel=debug`:

```bash
helm upgrade namesilo-webhook cert-manager-webhooks/namesilo-webhook \
  --namespace cert-manager --reuse-values --set logLevel=debug
kubectl -n cert-manager logs deploy/namesilo-webhook -f
```

## Troubleshooting

**A wildcard record answers `_acme-challenge`.** If the zone has a `*` record (for example
a `*` CNAME), resolvers can answer `_acme-challenge` queries through it, so cert-manager's
self-check never sees the TXT record even though it exists at NameSilo. Remove the
wildcard or narrow it so it does not cover `_acme-challenge` names.

**Wrong `groupName`.** If the Issuer's `webhook.groupName` differs from the chart's
`groupName`, cert-manager cannot reach the webhook and the challenge errors before any
NameSilo call. Check that `kubectl get apiservice v1alpha1.<groupName>` exists and is
available, and that both values match exactly.

**Secret errors.** `load API key` in the log means the Secret could not be read: wrong
name or key in `apiKey`, Secret in the wrong namespace, or a namespaced Issuer outside the
release namespace (see [Create the Secret](#create-the-secret)).

**Authentication or reply-code errors.** A NameSilo error shows as
`namesilo <operation>: reply code <code>: <detail>`. Check that the key is current (a
newly generated key is the only valid one you hold), that the API Manager IP list is blank
or includes the cluster's egress IP, and that the domain is in this account.

**Wrong zone.** Without `selector.dnsZones`, cert-manager may resolve a parent zone and
call NameSilo with a domain you do not hold. Add a `dnsZones` selector as in the example.

**Propagation.** cert-manager polls DNS until the record is visible and may call `Present`
again meanwhile; that is safe (it finds the value and adds nothing). Records are created
with TTL 3600, so a resolver that cached an earlier answer for the name can keep it for up
to an hour. This webhook does not document or wait for any NameSilo-side publication delay.

## Upgrading from v1.0.0

The solver name, the config fields and the Secret layout are unchanged; existing Issuers
keep working. Behaviour changes:

- **`groupName` default** is now `acme.example.com` (was `acme.mycompany.com`). If you
  relied on the old default, set it explicitly on upgrade or every Issuer breaks.
- **Adds only.** `Present` no longer overwrites an existing TXT value on the name
  (`dnsUpdateRecord` is gone); it adds a record, so concurrent challenges for the same name
  (for example `example.com` and `*.example.com`) no longer clobber each other.
- **Deletes only its own value.** `CleanUp` used to delete every TXT record on the name.
- **Full-host matching.** Records are matched whether NameSilo lists the host relative
  (`_acme-challenge`) or full (`_acme-challenge.example.com`). Earlier versions compared
  the relative form only, which may have left records behind; delete stale
  `_acme-challenge` TXT records by hand once.
- **TTL.** `rrttl=3600` is now sent; earlier versions omitted it and NameSilo applied its
  default of 7207.
- **API key redacted.** Transport errors used to include the full request URL, key
  included, which cert-manager wrote into Challenge status and events. Errors now carry no
  key, and the TXT value is no longer logged. If you ran an earlier version, consider
  generating a new key.
- **Timeouts and retries.** Calls honour a 45 s budget and retry transient failures.
- **New values and pod hardening.** `logLevel` is new; the container now runs non-root
  with all capabilities dropped and the `RuntimeDefault` seccomp profile.

## License

MIT. See `LICENSE` in the [repository](https://github.com/cheebun/cert-manager-webhooks).
