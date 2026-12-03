# Spec: legacy-provider-fixes — rewrite of namesilo, tencent, alidns, spaceship — V1

Status: approved (2026-12-01)
Module id: `legacy-provider-fixes` (see [capability-map.md](capability-map.md))
Depends on: [`txt-contract`](SPEC-txt-contract.md), [`conformance-suite`](SPEC-conformance-suite.md)

## Objective

Rewrite the four existing providers from scratch on `pkg/webhook`, with the same layout as
`volcengine-provider`. The old record, client and test code is deleted, not patched: every
provider has defects in the same places (record matching, deletion, paging, transport), so
patching would touch nearly every line anyway and leave four different structures.

The defect inventory below is what the rewrite must not reproduce. Each defect gets a
regression test written before the new implementation.

Users: operators already running these webhooks. Their `Issuer` / `ClusterIssuer` configs,
Secrets, solver names, chart values and image names must keep working unchanged.

Success means each provider passes the full `webhooktest` suite against a fake of its API,
and no existing configuration needs editing after an upgrade.

## Defect inventory (old code at `4e2f3dd`; the rewrite must not reproduce any)

Severity: **P0** can damage DNS data or leak a credential; **P1** breaks issuance for
multi-value names (`example.com` + `*.example.com`); **P2** robustness.

### spaceship (`webhooks/spaceship/spaceship`)

| # | Sev | Defect | Where |
|---|---|---|---|
| S1 | P0 | `ListTXTRecords` sends `name` and `type` query parameters, which the Spaceship API does not support (documented parameters: `take`, `skip`, `orderBy`). If the API ignores them, the result is the first 100 records of the **whole zone, any type**; `RemoveTXTRecord` then sends all of them to `DELETE`, which can delete unrelated A/CNAME/MX records. | `client.go` `ListTXTRecords`, `RemoveTXTRecord` |
| S2 | P0/P1 | The required `skip` parameter is missing. If the API enforces it, every `Present` fails. Either S1 or S2 is live; the integration run tells which. | `client.go` `ListTXTRecords` |
| S3 | P1 | `CleanUp` deletes every listed record regardless of value. | `client.go` `RemoveTXTRecord` |
| S4 | P2 | First page only (`take=100`, no paging). | `client.go` |
| S5 | P2 | `Present` sends `force: true`, which the docs describe as turning off the conflict checker. | `client.go` `AddTXTRecord` |
| S6 | P2 | Apex name becomes `""`; Spaceship uses `@`. | `solver.go` `recordName` |
| S7 | P2 | Config refs are not validated; a missing `apiKeyRef` fails later with a confusing Secret error. | `solver.go` `loadConfig` |

### namesilo (`webhooks/namesilo/namesilo`)

| # | Sev | Defect | Where |
|---|---|---|---|
| N1 | P0 | The API key travels in the URL query. On a transport error, `http.Client.Do` returns a `*url.Error` that contains the full URL, key included; it is wrapped and returned to cert-manager, which writes it to the Challenge status and events. | `http.go` `Call` |
| N2 | P1 | `Present` overwrites the first TXT record on the name with a different value (`dnsUpdateRecord`). | `record.go` `Present` |
| N3 | P1 | `CleanUp` deletes every TXT record on the name regardless of value. | `record.go` `CleanUp` |
| N4 | P1 (suspected) | Records are matched with `r.Host == RRHost(...)` (relative name), but `dnsListRecords` appears to return the full host name (lego v5.7.0 accepts both forms). If so, `Present` never sees existing records and `CleanUp` never deletes anything, leaving records behind. Confirmed or refuted by the integration run; the fix accepts both forms either way (`webhook.HostMatches`). | `record.go` |
| N5 | P2 | Requests ignore the caller's context (`context.Background()`). | `http.go` |
| N6 | P2 | The TXT value is logged at info level (`"key", ch.Key`). | `solver.go` |

### tencent (`webhooks/tencent/dnspod`)

| # | Sev | Defect | Where |
|---|---|---|---|
| T1 | P1 | `Present` overwrites the first TXT record on the name with a different value (`ModifyRecord`). | `record.go` `createTxtRecord` |
| T2 | P1 | `CleanUp` deletes every TXT record on the name, logging "record value does not match, delete anyway". | `record.go` `ensureTxtRecordsDeleted` |
| T3 | P2 | First page only (`DescribeRecordList` without `Offset`/`Limit`). | `record.go` |
| T4 | P2 | Credential-keyed client cache (`sync.Map` keyed by secretId+secretKey) holds every credential ever seen for the life of the pod. | `client.go` `getConfigAndClient` |
| T5 | P2 | Calls use the non-context SDK methods; the SDK default timeout (60 s) exceeds kube-apiserver's request timeout. | `api.go`, `record.go` |
| T6 | P2 | Full requests and responses, including TXT values, are logged. | `record.go` |
| T7 | P2 | `getRecordName` is case-sensitive and turns the apex into the full zone name. | `record.go` |

### alidns (`webhooks/alidns/alidns`)

| # | Sev | Defect | Where |
|---|---|---|---|
| A1 | P1 | `AddRecord` overwrites `Record[0]` when its value differs (`UpdateDomainRecord`). | `provider.go` `AddRecord` |
| A2 | P2 | `DeleteRecord` returns after the first matching record, leaving duplicates. | `provider.go` `DeleteRecord` |
| A3 | P2 | First page only (`DescribeDomainRecords` default page size 20). | `provider.go` |
| A4 | P2 | `rrhost` is case-sensitive and turns the apex into the full zone name. | `provider.go` |
| A5 | P2 | No retries; no overall request budget. | all |

All four share: no retries on 429/5xx, no per-request budget, and duplicated Secret-loading
code.

## Target design (same for each provider)

Package directories stay where they are (`alidns/alidns`, `namesilo/namesilo`,
`spaceship/spaceship`, `tencent/dnspod`) so `main.go` imports do not move. Inside each,
every existing `.go` file is deleted and replaced by:

```
webhooks/<p>/<pkg>/
  config.go       → parse and validate solver config (compatible field names, see below)
  client.go       → transport to the provider API: base URL / endpoint is an unexported
                    option so tests can point it at an httptest server; typed APIError
                    carrying HTTP status and provider error code; retry classification
  store.go        → webhook.TXTStore over client.go
  solver.go       → loads config + Secrets, builds client and store per request,
                    calls webhook.EnsurePresent / webhook.EnsureAbsent under a 45 s budget
  log.go          → slog setup (kept behaviour: LOG_LEVEL debug|info|warn|error)
  *_test.go       → see Testing Strategy
```

- **Transport.** namesilo and spaceship use `net/http` directly (as today). tencent and
  alidns keep their current SDKs, because they do the request signing (TC3-HMAC-SHA256,
  ACS3): tencent with `profile.HttpProfile.Endpoint`/`Scheme` and the `...WithContext`
  methods; alidns with `openapi.Config.Endpoint`/`Protocol` and per-call runtime timeouts.
  If an SDK cannot be pointed at an httptest server, stop and ask before working around it.
- **Reference.** lego v5.7.0's providers (MIT) are read for API semantics. Code copied from
  them keeps lego's copyright line and is listed in that provider's
  `THIRD_PARTY_NOTICES.md`.

- **Config compatibility.** Field names and defaults stay as they are today:
  namesilo `apiKey`; tencent `secretIdRef`, `secretKeyRef`, `recordLine` (default `默认`),
  `ttl` (default 600); alidns `region`, `accessKeyIdRef`, `accessKeySecretRef` and its
  `secretAccessKeyRef` alias; spaceship `apiKeyRef`, `apiSecretRef`. Unknown fields stay
  accepted (rejecting them would break running Issuers). Missing required refs now fail
  at config load with the field name.
- **Secrets** are read with `webhook.LoadSecretValue`. alidns keeps its control-character
  check on the loaded value.
- **Retries and timeouts** use `webhook.Do` with `webhook.DefaultPolicy` and
  `webhook.WithCallTimeout` per call. SDK-based providers use the SDK's
  `...WithContext` methods (tencent) or pass the call timeout through the SDK's runtime
  options (alidns).
- **Logging** uses the existing `log/slog` setup. Fields: zone, fqdn, record ID, provider
  request ID, attempt. Never a credential, never a TXT value.
- **No cross-request caching** of credential-bearing clients (removes T4).
- `main.go` is kept, with only the SPDX header added where missing (namesilo).
- Per provider:
  - **spaceship:** `List` pages with `take=500` and `skip` until `total` is reached, then
    filters on the client: `type == TXT` and `webhook.HostMatches`. `Delete` sends exactly
    one item `{type: TXT, name, value}`. `Create` sends `force: false` (S5), TTL 60 as today.
    Apex is `@`. A request body sent to `DELETE` is asserted in tests to contain only TXT
    items for the target name.
  - **namesilo:** one `dnsListRecords` call (the API returns the whole zone), client-side
    filter with `webhook.HostMatches` (accepts relative or full host). `Create` =
    `dnsAddRecord`; `Delete` = `dnsDeleteRecord` by `record_id`. `dnsUpdateRecord` is no
    longer used. Every error leaving `Call` has the `key` query parameter redacted (N1);
    requests carry the caller's context.
  - **tencent:** `DescribeRecordListWithContext` with `Subdomain`, `RecordType=TXT`,
    `Limit=3000` and `Offset` paging; the existing "record not found" error on list means
    an empty list. `ModifyRecord` is no longer used.
  - **alidns:** `DescribeDomainRecords` with today's filters (`KeyWord` = RR,
    `SearchMode=EXACT`, `TypeKeyWord=TXT`), plus `PageSize=500` and `PageNumber` paging,
    plus the client-side filter. `UpdateDomainRecord` is no longer used.
  - Page-size maxima (tencent 3000, alidns 500, spaceship 500) are confirmed from each
    provider's API reference during implementation; paging is tested either way.
  - Server-side name filters are never trusted alone: every `List` re-filters on the
    client with `type == TXT` and `webhook.HostMatches`.
- Providers depend on `pkg/webhook` through `replace => ../../pkg/webhook` (Decision 2 in
  SPEC-txt-contract). The first provider to land adds it; the others copy it.

Exact provider error codes for "duplicate record" (→ `webhook.ErrRecordExists`), "record
not found" (→ `nil` on delete) and throttling (→ retry) are taken from each provider's
documentation, pinned as constants, and covered by fake tests. Unknown codes are permanent.

## Tech Stack

No new third-party dependency. Each provider keeps its current SDK and versions; upgrades
belong to `toolchain-upgrade`. New internal dependency:
`github.com/cheebun/cert-manager-webhooks/pkg/webhook v0.0.0` with the relative `replace`.

## Commands

From each `webhooks/<p>`:

```
Build:        go build ./...
Unit test:    go test -race -count=1 -cover ./...
Vet:          go vet ./...
Lint:         golangci-lint run ./...
Tidy:         go mod tidy && git diff --exit-code go.mod go.sum
Integration:  go test -tags integration -count=1 -v ./...   (provider-specific env, see testdata/<p>/README.md)
Chart:        helm lint ../../charts/<p>-webhook
```

## Project Structure

Only these paths change:

```
webhooks/<p>/go.mod, go.sum              → require + replace pkg/webhook
webhooks/<p>/main.go                     → SPDX header only (namesilo)
webhooks/<p>/<pkg>/*.go                  → all old files deleted; files from Target design added
webhooks/<p>/<pkg>/fake_test.go          → httptest fake of the provider's HTTP API (all four)
webhooks/<p>/<pkg>/regression_test.go    → one TestRegression_<id> per defect id
webhooks/<p>/<pkg>/store_test.go         → webhooktest.Run against the fake
webhooks/<p>/<pkg>/config_test.go        → config compatibility
webhooks/<p>/THIRD_PARTY_NOTICES.md      → only if lego code is copied
webhooks/<p>/testdata/<p>/README.md      → how to run the real-API integration
```

The existing integration test (`namesilo/main_test.go`, acmetest) is kept.

Charts, Dockerfiles, `.goreleaser.yml`, CI and release config are not touched.

## Code Style

```go
// SPDX-License-Identifier: MIT

// TestRegression_N3_CleanUpKeepsOtherValues reproduces defect N3: CleanUp deleted every
// TXT record on the name instead of only the one whose value matched.
func TestRegression_N3_CleanUpKeepsOtherValues(t *testing.T) {
	t.Parallel()
	api := newFakeAPI(t)
	api.seedTXT("example.com", "_acme-challenge", "value-a", "value-b")

	err := solverFor(api).CleanUp(challenge("_acme-challenge.example.com.", "example.com.", "value-a"))

	require.NoError(t, err)
	assert.Equal(t, []string{"value-b"}, api.txtValues("example.com", "_acme-challenge"))
}
```

Regression tests are named `TestRegression_<defect id>_<what>` so each defect in the
inventory maps to exactly one test. They drive the public `Solver` (cert-manager's
interface) against the HTTP fake, so they do not depend on internal names.

## Testing Strategy

Per provider, in this order (one provider at a time):

1. **Fake first.** Write `fake_test.go`: an httptest server implementing the provider
   actions the store needs, with configurable page size, error injection (provider error
   code, HTTP status, hang) and request recording. It checks that auth is present (header,
   signature header or `key` parameter) but does not verify signatures.
2. **Red.** Write `regression_test.go`, `store_test.go` (`webhooktest.Run`) and
   `config_test.go` against a new `Solver` skeleton whose `Present`/`CleanUp` return
   "not implemented". Confirm they fail; record the output in the task report.
   Suspected items (N4 host format, S1/S2 which behaviour is live) are tested for both API
   behaviours by configuring the fake both ways.
3. **Green.** Delete the old files, implement `config.go`, `client.go`, `store.go`,
   `solver.go` until everything passes. Conformance uses page size 2 and `PageProbe: 5`
   for the providers that page (spaceship, tencent, alidns).
4. **Old tests.** They test internals that no longer exist and are deleted with the old
   code. Before deleting, list every behaviour they cover; each one that is still wanted
   (config validation, alidns's control-character check, record-name cases) must have a
   new test. The list goes in the task report.
5. Coverage of each provider package is at least 80%.
6. **Integration (manual, maintainer, from a server).** Conformance suite with
   `Consistency: 30s` plus cert-manager acmetest, for each provider the maintainer has a
   test zone on. Real credentials only in environment variables or git-ignored
   `testdata/*.local/`.

## Boundaries

- **Always:**
  - write the fake and the failing tests before the new implementation, one provider at a
    time;
  - keep config field names, solver names and defaults compatible;
  - run the Commands before declaring a task done.
- **Ask first:**
  - any change to config fields, chart values or image names;
  - adding a dependency or changing an SDK version;
  - changing `pkg/webhook` or `webhooktest` (route it to those modules' specs);
  - running anything against a real zone.
- **Never:**
  - send a non-TXT record, or a record for another name, to any delete call;
  - log or return a credential or TXT value;
  - delete a test to get green (old tests go only together with the code they test, after
    their behaviours are listed and re-covered);
  - touch the volcengine module or another provider within one provider's task;
  - commit or push without the maintainer asking.

## Success Criteria

1. In each of the four modules: `go build`, `go vet`, `golangci-lint run` and
   `go test -race -count=1 -cover ./...` pass; coverage ≥ 80%.
2. Every defect id in the inventory has a `TestRegression_<id>_…` test that failed against
   the skeleton and passes against the rewrite (red output recorded in the task report).
   Suspected items are tested for both possible API behaviours.
3. `webhooktest.Run` passes every case for every provider against its fake.
4. spaceship: a test proves the `DELETE` body contains exactly one TXT item for the target
   name and value, even when the fake zone also holds A, CNAME, MX and other TXT records.
5. namesilo: a test with a transport error proves the returned error and all log output
   contain no API key.
6. No file from the old implementation remains in the four packages (only `main.go` and
   the module files carry over), and no `UpdateDomainRecord`, `ModifyRecord` or
   `dnsUpdateRecord` call exists in non-test code.
6a. Every behaviour listed from the deleted tests (step 4 of Testing Strategy) is covered by
   a named new test.
7. A config-compatibility test per provider decodes today's documented config JSON
   (including alidns's `secretAccessKeyRef` alias) and gets the same values as before.
8. `helm lint` still passes for all four charts (they are not modified).
9. tencent: the integration run (conformance suite and acmetest) passes against the
   maintainer's DNSPod account. namesilo, alidns and spaceship ship on fake tests only;
   their suspected items (N4, S1/S2) stay open, and the rewrites are written so they are safe
   under either API behaviour (client-side filter, single-item delete, `skip` always sent,
   both host forms accepted).

## Out of Scope (Deferred)

- Renaming config fields or harmonising them across providers: breaks existing Issuers.
- Strict (unknown-field-rejecting) config parsing: same reason.
- New features (STS, private zones, record lines beyond tencent's existing `recordLine`).
- SDK and toolchain upgrades: `toolchain-upgrade`.
- CI matrix changes: `repo-wiring`.

## Resolved Questions (2026-11-27)

1. **Real accounts.** The maintainer has a DNSPod (Tencent) zone in use; no test zone on
   NameSilo, Alibaba Cloud DNS or Spaceship. Only tencent gets a real-API integration run.
2. **Spaceship in production.** Never used for issuance, so no zone needs auditing for S1.
3. **tencent is a drop-in for `imroc/cert-manager-webhook-dnspod`.** The maintainer's
   cluster issues with imroc's webhook. Its solver name (`dnspod`) and config fields
   (`secretIdRef`, `secretKeyRef`, `recordLine`, `ttl`) are identical to this repository's
   tencent provider, so that config shape is part of the compatibility contract
   (Success Criterion 7).

## Integration notes for tencent

- The integration run uses a dedicated record name under a zone the maintainer chooses and
  a DNSPod sub-account key with DNS permissions only. Values come from environment
  variables, never from the cluster's existing issuer Secret.
- The test zone must not have a `*` CNAME (or any wildcard covering the test names):
  DNSPod answers `_acme-challenge` queries through the wildcard, so acmetest's DNS checks
  would fail even when the store is correct. The API-level conformance suite is unaffected.
- Deploying the repository's tencent image into a cluster, even beside the existing imroc
  webhook with a different `groupName`, is an Ask-first action and is planned separately.

## Implementation notes (2026-12-03)

- **spaceship:** a GET page returns at most 100 items, so `List` advances `skip` by the
  items returned. PUT never reports duplicates. Records have no ID; `TXTRecord.ID` holds
  the name. Redirects are refused so credentials never leave the API host.
- **namesilo:** reply codes from namesilo.com/api-reference/response-codes: 300 success,
  280 generic DNS error (resolved by re-listing: value present → `ErrRecordExists`,
  record_id gone → `nil`), 115 and 400 retried. The list doc shows full hosts, so N4 is
  likely real. Records are created with `rrttl=3600` (lego's minimum; omitting it gave
  NameSilo's 7207). Apex is sent as an empty `rrhost` (unverified). Integration env var:
  `NAMESILO_API_KEY`. The old `record_test.go` carried a `unit` build tag and never ran.

- **tencent:** the SDK targets an httptest server through `HttpProfile.Endpoint` and
  `Scheme` without patches. The SDK parses the body before checking the status, so a
  transport wrapper (`WithHttpTransport`) turns 429/5xx into retryable transport errors.
  Codes pinned from cloud.tencent.com/document/api/1427: `ResourceNotFound.NoDataOfRecord`
  (empty list), `InvalidParameter.DomainRecordExist` (duplicate),
  `InvalidParameter.RecordIdInvalid` (gone on delete, to confirm in the real run),
  `RequestLimitExceeded*` and `InternalError` (retried); page limit 3000. SDK client-error
  messages are dropped because they can carry TXT values. acmetest runs from
  `main_test.go` with manifests in `testdata/tencent` (copy to `testdata/tencent.local`).

- **alidns:** the SDK targets httptest with `Endpoint` + `Protocol: http`, no patches.
  Codes from api.aliyun.com Alidns 2015-01-09 metadata: `DomainRecordDuplicate`,
  `DomainRecordNotBelongToUser`, `Throttling`, `Throttling.User` (plus `Throttling.Api`,
  which the SDK itself treats as throttling); PageSize max 500. `-race` found two data
  races inside the SDK client, so each store serialises calls on its client and uses a
  plain shared `http.Client`. The SDK puts the TXT value in the URL query, so transport
  errors have the query stripped. TTL 600 is now sent explicitly (was the API default).

## Decisions (2026-12-01)

- **Rewrite, not patch** (maintainer's call). Behaviour visible to users stays compatible:
  solver names, config fields and defaults, Secret layout, chart values, image names.
- **SDKs kept** for tencent and alidns (signing); no new third-party dependency.
- **Planning note.** One provider's rewrite exceeds the 5-files-per-task limit, so the plan
  splits each provider into two tasks: (a) fake + failing tests + skeleton, (b) rewrite.

## Open Questions

None.
