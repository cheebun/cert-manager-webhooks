# Spec: volcengine-provider (`webhooks/volcengine`) — V1

Status: approved (2026-11-27)
Module id: `volcengine-provider` (see [capability-map.md](capability-map.md))
Depends on: [`txt-contract`](SPEC-txt-contract.md), [`conformance-suite`](SPEC-conformance-suite.md)

## Objective

A cert-manager DNS-01 webhook for zones hosted on Volcengine DNS (TrafficRoute DNS), built
on `pkg/webhook`. It is the first provider written against the shared contract and the
first to prove it on a real API.

User: a cluster operator with a Volcengine-hosted zone who wants wildcard certificates
from an ACME CA. They install the Helm chart, create a Secret with a DNS-only sub-account
AccessKey, and reference the solver from an `Issuer` or `ClusterIssuer`.

Success means a certificate for both `example.com` and `*.example.com` (two challenge
values on one TXT name) is issued, and no `_acme-challenge` record is left afterwards.

## Tech Stack

| Item | Version | Source |
|---|---|---|
| Go | 1.26.5 | `go.work` (same as every module) |
| `github.com/cert-manager/cert-manager` | v1.19.6 | v1.19.4 had reachable vulnerabilities via the webhook server (govulncheck, C4, 2026-12-03); also bumped x/net v0.60.0, x/text v0.42.0, grpc v1.83.2, otel v1.47.0 |
| `k8s.io/client-go`, `k8s.io/apimachinery`, `k8s.io/apiextensions-apiserver` | v0.35.2 | same as other providers |
| `github.com/volcengine/volc-sdk-golang` | v1.0.260 (released 2026-11-26) | https://github.com/volcengine/volc-sdk-golang/releases |
| `github.com/cheebun/cert-manager-webhooks/pkg/webhook` | `v0.0.0` + `replace => ../../pkg/webhook` | Decision 2 in SPEC-txt-contract |

Reference implementation: lego v5.7.0 `providers/dns/volcengine` (MIT, released
2026-11-21). lego only creates and deletes by remembered record ID, so it does not list
records and does not satisfy the contract on its own; only its zone lookup and client
construction are borrowed.

### How the SDK is used (decision)

Only two parts of the SDK are used: the request/response models and generated calls in
`service/dns`, and request signing (`base.Credentials.Sign`). The SDK's own `VolcCaller`
is **not** used, because it:

- defaults to `http`, not `https`;
- drops the HTTP status code when the body carries an error, so 429/5xx cannot be told
  apart from a permanent error;
- applies its own fixed timeout over ours.

Instead the module implements the SDK's one-method `dns.Caller` interface (about 60 lines):
force `https`, sign with `base.Credentials`, honour the request context, and return a typed
`*APIError{HTTPStatus int; Code string; CodeN int64; RequestID, Message string}`.

Writing our own signer would remove the dependency, but hand-rolled request signing is the
riskiest code in the module. The SDK is a `go 1.14` module, so its whole requirement list
joins our module graph. Minimal version selection keeps our newer versions; `govulncheck`
gates that nothing vulnerable is reachable (Success Criterion 9).

## Behaviour

### Solver configuration (`config` in the issuer)

```yaml
webhook:
  groupName: acme.example.com
  solverName: volcengine
  config:
    accessKeyIdRef:     { name: volcengine-dns, key: access-key-id }
    secretAccessKeyRef: { name: volcengine-dns, key: secret-access-key }
    region: cn-beijing             # optional, default cn-beijing
    host: open.volcengineapi.com   # optional, default open.volcengineapi.com
    ttl: 600                       # optional, default 600
```

- Both Secret refs are required, each with a non-empty `name` and `key`.
- `ttl` must be between 1 and 86400. Volcengine enforces its own per-plan minimum (600 on
  the free plan); an API rejection is reported as is.
- `host` must be a bare hostname: no scheme, path or port. The scheme is always `https`.
  Tests point the client at an `httptest` server through an unexported option, never
  through config.
- Unknown JSON fields are rejected, so a typo like `accessKeyRef` fails loudly instead of
  silently using defaults.
- Secrets are read from `ChallengeRequest.ResourceNamespace` with `webhook.LoadSecretValue`.
  For a `ClusterIssuer` that is cert-manager's cluster resource namespace.

### Store (`webhook.TXTStore`)

- **Zone lookup.** `ListZones` with `Key = zone without trailing dot` and
  `SearchMode = exact`. Exactly one match is required: zero is "zone not found in this
  account", more than one is an error. The store caches the ZID for its own lifetime, which
  is one `Present` or `CleanUp`.
- **List.** `ListRecords` with `ZID`, `Host = RecordName(name, zone)`, `Type = TXT`,
  `SearchMode = exact`, `PageSize = 100`. It follows `PageNumber` until it has
  `TotalCount` records or a page comes back empty. Results are filtered again on the client
  (`Type == TXT` and `HostMatches`), because the server-side filter semantics are not
  documented precisely. Each record maps to `TXTRecord{ID: RecordID, Name: Host, Value}`.
- **Create.** `CreateRecord` with `ZID`, `Host`, `Type = TXT`, `Value`, `TTL`. Volcengine's
  duplicate-record error maps to `webhook.ErrRecordExists`.
- **Delete.** `DeleteRecord` by `RecordID`. Volcengine's record-not-found error maps to
  `nil`.
- **Error codes.** The exact duplicate, not-found, throttling and internal-error codes are
  taken from Volcengine's DNS error-code documentation during implementation and confirmed
  against the real API in the integration task. They are pinned as constants and covered by
  fake-server tests. An unknown code is permanent, never retried.
- **Retries.** Every API call goes through `webhook.Do(ctx, webhook.DefaultPolicy, …)` with
  `webhook.WithCallTimeout` per attempt. Retried: HTTP 429/500/502/503/504 (via
  `webhook.IsRetryableStatus`), network errors, and the throttling and internal-error
  codes. Not retried: authentication, permission, validation, not-found.

### Solver

- `Name()` returns `"volcengine"`.
- `Initialize(*rest.Config, <-chan struct{})` builds the Kubernetes client. This is the
  signature in cert-manager v1.19.4.
- `Present` and `CleanUp` each run under a 45-second budget, below kube-apiserver's
  default 60-second request timeout. They load config, read both Secrets, build a client
  and store, then call `webhook.EnsurePresent` / `webhook.EnsureAbsent` with
  `ch.ResolvedZone` and `ch.ResolvedFQDN`.
- A new client is built per request. Nothing that holds credentials is cached between
  requests.
- Logging uses `log/slog`, like the other providers. Fields: zone, fqdn, record ID,
  Volcengine request ID, attempt number. The AccessKey ID, secret and TXT value are never
  logged.
- `main.go` follows the existing providers: `GROUP_NAME` required, `LOG_LEVEL` optional,
  `cmd.RunWebhookServer(GroupName, solver)`.

## Commands

From `webhooks/volcengine` (the `replace` makes these work without `go.work`):

```
Build:        go build ./...
Unit test:    go test -race -count=1 -cover ./...
Vet:          go vet ./...
Lint:         golangci-lint run ./...
Vuln:         govulncheck ./...
Tidy:         go mod tidy && git diff --exit-code go.mod go.sum
Integration:  VOLC_ACCESSKEY=… VOLC_SECRETKEY=… TEST_ZONE_NAME=example.com. \
              TEST_MANIFEST_PATH=testdata/volcengine.local \
              go test -tags integration -count=1 -v ./...
Image:        docker buildx build --platform linux/amd64,linux/arm64 .   (needs the goreleaser-built binary)
Chart:        helm lint ../../charts/volcengine-webhook && helm template t ../../charts/volcengine-webhook
```

`TEST_ZONE_NAME` matches the existing namesilo integration test. `VOLC_ACCESSKEY` and
`VOLC_SECRETKEY` are the SDK's and lego's own names. `TEST_MANIFEST_PATH` is new.

## Project Structure

```
webhooks/volcengine/
  go.mod                      → module …/webhooks/volcengine; require + replace pkg/webhook
  main.go
  main_test.go                → //go:build integration — cert-manager acmetest (RunBasic, RunExtended)
  Dockerfile                  → same as alidns: distroless static nonroot, COPY webhook
  .goreleaser.yml             → same as alidns, project volcengine-webhook
  THIRD_PARTY_NOTICES.md      → lego MIT notice for borrowed code
  volcengine/
    config.go   config_test.go     → parse and validate solver config
    caller.go   caller_test.go     → dns.Caller: https, signing, APIError, retry classification
    store.go    store_test.go      → TXTStore; store_test runs webhooktest.Run against the fake
    solver.go   solver_test.go     → Solver, budget, Secret loading, logging
    log.go
    fake_test.go                   → httptest fake of ListZones/ListRecords/CreateRecord/DeleteRecord
    store_integration_test.go      → //go:build integration — webhooktest.Run against the real API
  testdata/volcengine/
    config.json                    → secret refs for acmetest
    credentials.yaml               → Secret with placeholder values (committed)
    README.md                      → how to create testdata/volcengine.local/ with real values
charts/volcengine-webhook/          → copy of charts/tencent-webhook with names and image changed
.gitignore                          → add testdata/*.local/
go.work                             → add ./webhooks/volcengine
```

Charts follow the repository's actual layout (`charts/<provider>-webhook/`), not the
`deploy/chart/` path in `AGENTS.md`. `docs-alignment` fixes that text.

CI matrix, release-please, and the README provider table are **not** part of this module;
they belong to `repo-wiring`.

## Code Style

```go
// SPDX-License-Identifier: MIT

func (s *store) Delete(ctx context.Context, zone string, rec webhook.TXTRecord) error {
	err := webhook.Do(ctx, webhook.DefaultPolicy, func(ctx context.Context) error {
		ctx, cancel := webhook.WithCallTimeout(ctx)
		defer cancel()
		return classify(s.api.DeleteRecord(ctx, &volc.DeleteRecordRequest{RecordID: &rec.ID}))
	})
	if isNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("volcengine: delete TXT record %s in %s: %w", rec.ID, zone, err)
	}
	return nil
}
```

`classify` wraps retryable `*APIError`s and network errors with `webhook.Retryable` and
returns everything else unchanged.

## Testing Strategy

- **Fake API (`fake_test.go`).** An `httptest.Server` holding zones and records in memory.
  It implements the four actions with configurable page size, error injection
  (per action: Volcengine error code, HTTP status, or a hang), and records each request. It
  rejects requests that lack the `Authorization` and `X-Date` headers or the
  `Version=2018-08-01` query parameter, so signing and SDK wiring are actually exercised.
  It does not verify the signature itself; the real-API run does.
- **Conformance.** `store_test.go` runs `webhooktest.Run` against the real store pointed at
  the fake, with page size 2 and `PageProbe: 5`.
- **Unit tests** cover config validation, error classification (each pinned code and each
  HTTP status), the not-found and duplicate mappings, the 45-second budget (shortened in
  tests through an unexported field), and the absence of credentials in logs.
- **Integration (manual, build tag `integration`).** The maintainer runs both the
  conformance suite (`Consistency: 30s`) and cert-manager's acmetest against a
  Volcengine-hosted zone with a sub-account AccessKey limited to DNS. These tests make
  real DNS queries, so they run on a server, not on a workstation whose DNS goes through a
  proxy. Real values live only in the git-ignored `testdata/volcengine.local/` and in
  environment variables.
- Coverage of `webhooks/volcengine/volcengine` is at least 80% from unit tests alone.

## Boundaries

- **Always:** start each store and caller behaviour from a failing test against the fake;
  keep scheme `https` in every non-test path; run the Commands before declaring a task done.
- **Ask first:**
  - pushing images or charts to any registry, or deploying to a cluster;
  - copying the repository or binaries to a remote host;
  - adding a dependency outside the Tech Stack table;
  - widening RBAC beyond the tencent chart's rules;
  - changing `pkg/webhook` or `webhooktest`.
- **Never:**
  - commit a real AccessKey, a real zone name, or cluster details;
  - log a credential or a TXT value;
  - cache credential-bearing clients across requests;
  - delete a record whose value does not match;
  - touch other providers;
  - commit or push without the maintainer asking.

## Success Criteria

1. `go build`, `go vet`, `golangci-lint run` and `go test -race -count=1 -cover ./...` pass
   in `webhooks/volcengine`; package coverage ≥ 80%.
2. `webhooktest.Run` passes every case against the fake, including `list-paginates`.
3. Error classification tests prove:
   - 429/500/502/503/504 and the throttling code are retried up to 4 attempts;
   - authentication and permission errors are tried once;
   - not-found on Delete returns `nil`;
   - duplicate on Create returns `webhook.ErrRecordExists`.
4. A test proves the default client config uses `https` and the configured host, and that
   config rejects `host` values with a scheme, path or port.
5. With the fake hanging, `Present` returns an error within its budget.
6. A test captures log output from a full Present/CleanUp and finds neither credential nor
   the TXT value in it.
7. Integration, run by the maintainer, on the real API:
   - (a) conformance suite passes;
   - (b) acmetest `RunBasic` and `RunExtended` pass;
   - (c) the duplicate, not-found and throttling codes are confirmed or corrected and
     pinned.
8. End to end, in a test cluster:
   - a staging ACME certificate for `<name>` and `*.<name>` under the test zone reaches
     `Ready=True`;
   - afterwards an authoritative query for `_acme-challenge.<name>` returns no TXT record.
     The query runs from a server.
9. `govulncheck ./...` reports no reachable vulnerability.
10. `helm lint` passes; `helm template` renders a Deployment running as non-root with a
    Secrets `get` Role limited to the release namespace; `docker buildx build` succeeds for
    amd64 and arm64.

## Out of Scope (Deferred)

- STS / AssumeRole and ambient credentials: Secret-held AccessKeys only in V1.
- Private (VPC) zones: different API surface; no current need.
- Caching ZIDs or clients across requests: one extra `ListZones` per call is cheap at ACME
  volumes.
- CI with real credentials: `repo-wiring` decides; integration stays manual.
- CI matrix, release-please package, README table: `repo-wiring`.

## Pinned from documentation (C3, 2026-12-03; duplicate and not-found confirmed in C-real 2026-12-04)

| Meaning | Code / CodeN | HTTP | Source |
|---|---|---|---|
| Duplicate on Create → `ErrRecordExists` | `ErrDBDuplicated` / 400103 | 409 | volcengine.com/docs/6758/155089, /155104 |
| Not found on Delete → `nil` | `ErrDBNotFound` / 400104 | 400 | /6758/155089, /155105 |
| Throttling → retry | `FlowLimitExceeded` / 100018 | 429 | volcengine.com/docs/6369/68677 |
| Internal → retry | `ErrInternalServer` 500100; gateway `InternalError` 100014, `InternalServiceTimeout` 100016, `ServiceUnavailableTemp` 100019, `InternalServiceError` 100023 | 5xx | /6758/155089, /6369/68677 |

`ListRecords` accepts up to 500 per page (/6758/155109); the store uses 100. Tests run
against an httptest TLS server, so no scheme override exists. `Create` strips the TXT value
from provider error messages. Explicitly empty optional config fields and `ttl: 0` are
rejected; absent ones get defaults.

## C-real results (2026-12-04)

Run by the maintainer's session against a real Volcengine-hosted zone with a sub-account
AccessKey (revoked afterwards):

- **Conformance** (`TestIntegration_Conformance`, `Consistency: 30s`): 15 cases passed,
  `list-paginates` skipped (no `PageProbe`). No credential or TXT value in the debug log.
- **Endpoint and signing region:** the defaults `open.volcengineapi.com` + `cn-beijing`
  work. The DNS docs' `dns.volcengineapi.com` / `cn-north-1` was not needed; both stay
  configurable through `host` and `region`.
- **Error codes:** the API returned `ErrDBDuplicated` for a duplicate `CreateRecord` and
  `ErrDBNotFound` for `DeleteRecord` of a gone record, as pinned. `FlowLimitExceeded`
  was not hit; its retry handling is covered only by fake-server tests.
- **End to end** (webhook 1.0.0 in a cluster): Let's Encrypt staging and production
  certificates for a name and its wildcard (one shared `_acme-challenge` name) issued in
  233 s and 243 s; TXT records were removed from both authoritative servers afterwards.
  The two Volcengine NS briefly disagreed for tens of seconds after each write; cert-manager's
  self-check waited it out.
- **Still open:** IAM action names for a least-privilege custom policy (docs confirm only
  the system policies `DNSFullAccess` / `DNSReadOnlyAccess`). acmetest (`main_test.go`)
  was not run.

## Open Questions

None blocking. Two facts are confirmed only during implementation and recorded back into
this spec:

- the exact Volcengine error codes for duplicate, not-found and throttling;
- the maximum `PageSize` that `ListRecords` accepts. The spec uses 100, and pagination is
  tested either way.
