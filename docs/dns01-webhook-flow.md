# cert-manager DNS01 Webhook Flow

How cert-manager drives a DNS-01 webhook, and what every webhook in this repository does
when it is called. The shared logic lives in [`pkg/webhook`](../pkg/webhook/txt.go); each
provider only implements `List`, `Create` and `Delete` in its `store.go`.

## Overview

```
Certificate          (user declares desired certificate)
    ↓
CertificateRequest   (cert-manager creates internally)
    ↓
Order                (ACME order placed with CA)
    ↓
Challenge × N        (one per domain name)
```

A `Certificate` resource with `dnsNames: [example.com, *.example.com]` produces
**two** Challenges, one for each name. Both use the same record name,
`_acme-challenge.example.com`, with **different** values (see [Why](#why-add-only-and-delete-by-value)).

---

## Challenge Lifecycle

```
pending → processing → valid
                    ↘ invalid
```

| State | Meaning |
|-------|---------|
| `pending` | Waiting to be processed |
| `processing` | Present called, self-check in progress |
| `valid` | ACME server confirmed the TXT record |
| `invalid` | Verification failed (expired or error) |

---

## Step-by-Step Flow

### 1. Present

cert-manager calls the webhook's `Present` method.

```
cert-manager → webhook Present()
    → webhook.EnsurePresent
        → store.List   (TXT records at _acme-challenge.<domain>)
        → value already there? → return nil
        → otherwise store.Create (_acme-challenge.<domain>  TXT  <key>)
```

- May be called **multiple times** for the same Challenge
- Every failed self-check can trigger another `Present` call
- Present is idempotent: a repeat call finds the value and creates nothing

### 2. Self-Check (propagation check)

cert-manager polls DNS until the TXT record propagates.

```
cert-manager → recursive DNS query
    → _acme-challenge.<domain> TXT ?
        ├── found & value matches → pass → notify ACME server
        └── not found / mismatch  → wait → retry (may call Present again)
```

Polling interval increases with each retry (backoff).
DNS propagation can take seconds to minutes depending on the provider's TTL and
nameserver caching.

### 3. ACME Verification

Once self-check passes, cert-manager notifies the ACME server to verify.

```
cert-manager → ACME server: please verify _acme-challenge.<domain>
    → ACME server queries DNS authoritatively
        ├── TXT found & matches → Challenge valid ✓
        └── not found           → Challenge invalid ✗
```

### 4. CleanUp

After the Challenge reaches `valid` or `invalid`, cert-manager calls `CleanUp`.

```
cert-manager → webhook CleanUp()
    → webhook.EnsureAbsent
        → store.List   (TXT records at _acme-challenge.<domain>)
        → store.Delete for every record whose value equals <key>
```

- **CleanUp is only called after the Challenge is resolved**
- If a Challenge stays `pending`/`processing` indefinitely, CleanUp is never
  called, and its TXT record stays on the DNS provider

### 5. Certificate Issuance

Once all Challenges are `valid`, the Order completes and the signed certificate
is stored in the Secret named by `spec.secretName`.

---

## The Contract

Every provider calls [`EnsurePresent` and `EnsureAbsent`](../pkg/webhook/txt.go). For one
`(zone, name)` they guarantee:

| | `Present` → `EnsurePresent` | `CleanUp` → `EnsureAbsent` |
|---|---|---|
| Effect | Adds one TXT record with the value | Deletes every TXT record whose value matches |
| Value already there | Creates nothing, returns `nil` | n/a |
| No match | Calls `Create` | Deletes nothing, returns `nil` |
| Other values on the name | Never touched (no update, no delete) | Never touched |
| Provider says "duplicate" | `ErrRecordExists`, counted as success | n/a |
| Provider says "not found" | n/a | Counted as success |
| Idempotent | Yes | Yes |

- Values are compared after `NormalizeTXTValue` on both sides (surrounding whitespace and
  one pair of surrounding quotes removed).
- `EnsureAbsent` keeps going after a failed delete and returns all failures together.
- Record names are matched with `HostMatches`, which accepts a relative host, `@`, or an
  absolute name, case-insensitively.

### Retries and timeouts

| Limit | Value | Where |
|---|---|---|
| Attempts per API call | 4 in total (`DefaultPolicy`) | [`retry.go`](../pkg/webhook/retry.go) |
| Backoff | Full jitter: wait before retry *n* is uniform in `[0, min(8 s, 0.5 s·2^(n-1))]` | [`retry.go`](../pkg/webhook/retry.go) |
| Retried | HTTP 429, 500, 502, 503, 504 (`IsRetryableStatus`), transport errors, provider throttling codes | each provider's `client.go` / `caller.go` |
| Per call | 30 s (`CallTimeout`, `WithCallTimeout`) | [`timeout.go`](../pkg/webhook/timeout.go) |
| Per Present / CleanUp | 45 s, including all retries | each provider's `solver.go` |

Any other error (bad credentials, invalid parameters) is returned at once without a retry.

---

## Why add-only and delete-by-value

A certificate for `example.com` and `*.example.com` creates two Challenges. Both need a
TXT record at the **same** name, `_acme-challenge.example.com`, each with its own value:

```
_acme-challenge.example.com  TXT  "value-for-example.com"
_acme-challenge.example.com  TXT  "value-for-*.example.com"
```

cert-manager presents and cleans them up independently and in any order.

- **Update by name** (overwrite the existing record): the second `Present` replaces the
  first value, and the first Challenge fails verification.
- **Delete by name** (delete every record on the name): whichever Challenge finishes first
  removes the other's record while it is still being verified.

Adding only, and deleting only the matching value, keeps both orders working.

---

## Provider Comparison

From each provider's `store.go`. "Re-filter" means every record returned by the server is
checked again on the client: type `TXT` and `HostMatches`. A server-side name filter is
never trusted alone.

| Provider | List (server filter → client) | Paging | Create: duplicate | Delete: already gone |
|---|---|---|---|---|
| **alidns** ([store.go](../webhooks/alidns/alidns/store.go)) | `DescribeDomainRecords` with `KeyWord` = RR, `SearchMode=EXACT`, `TypeKeyWord=TXT` (ignored by the API in EXACT mode) → re-filter | `PageSize` 500, `PageNumber` until `TotalCount` | `AddDomainRecord` → `DomainRecordDuplicate` → `ErrRecordExists` | `DeleteDomainRecord` by record ID → `DomainRecordNotBelongToUser` → `nil` |
| **namesilo** ([store.go](../webhooks/namesilo/namesilo/store.go)) | `dnsListRecords` (whole zone, no server filter) → re-filter; host may be relative or absolute | None: one call returns the whole zone | `dnsAddRecord` → reply 280 → re-list; value present → `ErrRecordExists` | `dnsDeleteRecord` by `rrid` → reply 280 → re-list; ID gone → `nil` |
| **spaceship** ([store.go](../webhooks/spaceship/spaceship/store.go)) | GET records (no type or name filter) → re-filter; zone 404 → empty list | `take` 500, `skip` advanced by items returned, until `total` | PUT with `force: false`; an identical record only gets its TTL updated, so no duplicate error exists | DELETE with exactly one item `{TXT, name, value}` → 404 → `nil` |
| **tencent** ([store.go](../webhooks/tencent/dnspod/store.go)) | `DescribeRecordList` with `Subdomain`, `RecordType=TXT` → re-filter; `ResourceNotFound.NoDataOfRecord` → empty list | `Limit` 3000, `Offset` until `TotalCount` | `CreateRecord` → `InvalidParameter.DomainRecordExist` → `ErrRecordExists` | `DeleteRecord` by record ID → `InvalidParameter.RecordIdInvalid` or `ResourceNotFound.NoDataOfRecord` → `nil` |
| **volcengine** ([store.go](../webhooks/volcengine/volcengine/store.go)) | `ListZones` (exact name) once for the zone ID, then `ListRecords` with `Host`, `Type=TXT`, `SearchMode=exact` → re-filter | `PageSize` 100, `PageNumber` until `TotalCount` | `CreateRecord` → `ErrDBDuplicated` → `ErrRecordExists` | `DeleteRecord` by record ID → `ErrDBNotFound` → `nil` |

### Before v1.1.0

alidns, namesilo, spaceship and tencent up to v1.0.0 broke the contract: `Present`
overwrote the first TXT record on the name when its value differed (`UpdateDomainRecord`,
`dnsUpdateRecord`, `ModifyRecord`, spaceship `force: true`), and `CleanUp` deleted every
TXT record on the name regardless of value (alidns stopped after the first match). Most
also read only the first page of records. The full list is in
[SPEC-legacy-provider-fixes.md](spec/SPEC-legacy-provider-fixes.md).

---

## Common Failure Scenarios

### "already exists" loop

**Cause**: a Present that fails when the record already exists.
**Effect**: Challenge stays `processing`, CleanUp never called, records pile up.
**Now**: `EnsurePresent` lists first and returns `nil` when the value is there; a
provider-side duplicate error maps to `ErrRecordExists`, which counts as success.

### "record not found" in CleanUp

**Cause**: the provider API lags; a record listed a moment ago is already gone when
`Delete` runs, or a repeated CleanUp finds nothing.
**Now**: each store maps the provider's "not found" answer to `nil`, and `EnsureAbsent`
returns `nil` when no value matches. CleanUp is idempotent.

### Another certificate's record disappears

**Cause**: a webhook that updates or deletes by name (see [Why](#why-add-only-and-delete-by-value)).
**Now**: only a record with the exact value is ever deleted. If this still happens, check
for another solver (or a manual script) writing the same name.

### Provider errors after retries

**Cause**: the provider API is throttling or failing, and four attempts with backoff did not
succeed, or the 45 s budget ran out first.
**Effect**: Present or CleanUp returns an error; cert-manager retries later.
**Check**: the webhook log at `LOG_LEVEL=debug` shows each attempt and its error.

### DNS propagation timeout

**Cause**: DNS TTL is too high or nameservers are slow to update.
**Effect**: Self-check keeps failing, Present is called repeatedly.
**Fix**: Use a low TTL on `_acme-challenge` records; ensure the webhook
uses the correct zone (not `com.` but `example.com.`).

### Wildcard record answers `_acme-challenge`

**Cause**: the zone has a `*` CNAME (or another wildcard record) that covers
`_acme-challenge.<domain>`. Some DNS providers answer `_acme-challenge` queries through
the wildcard, and resolvers can cache that answer, so the record the webhook created is
not seen.
**Effect**: propagation checks fail even though the TXT record exists at the provider.
**Fix**: remove the wildcard, or narrow it so it does not cover `_acme-challenge` names.

### Wrong zone in webhook config

**Cause**: ClusterIssuer `solverConfig` does not specify `selector.dnsZones`,
cert-manager resolves to a parent zone (e.g. `com.`).
**Effect**: Webhook calls the API with the wrong domain, which the provider rejects.
**Fix**: Add an explicit `dnsZones` selector in the ClusterIssuer.

```yaml
solvers:
  - dns01:
      webhook:
        groupName: acme.example.com
        solverName: namesilo
        config:
          apiKey:
            name: namesilo-secret
            key: apiKey
    selector:
      dnsZones:
        - example.com
```
