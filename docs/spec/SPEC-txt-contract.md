# Spec: txt-contract (`pkg/webhook`) — V1

Status: approved (2026-11-27)
Module id: `txt-contract` (see [capability-map.md](capability-map.md))

## Objective

Provide one shared, tested implementation of the cert-manager DNS-01 webhook TXT contract,
so each provider only has to translate three primitive calls (list, create, delete) to its
DNS API.

Consumers are the provider modules under `webhooks/` (volcengine first, then namesilo,
tencent, alidns, spaceship). End users never import this package directly.

Why: all four existing providers violate the contract. When two challenges share one name
(for example `example.com` and `*.example.com` on one certificate), one provider overwrites
the other value, and `CleanUp` can delete a value it does not own. Issuance then fails
intermittently.

### Contract (normative)

For a given `(zone, name)`:

1. `EnsurePresent(value)` creates a TXT record with `value` unless one with an equal value
   already exists. It never updates or deletes any record.
2. `EnsureAbsent(value)` deletes every record whose value equals `value`, and nothing else.
   If none match, it returns `nil`.
3. Values are compared after `NormalizeTXTValue` on both sides.
4. Both functions are idempotent and safe to call repeatedly.

## Tech Stack

Versions match what the provider modules already use, so MVS does not drift. Upgrades
belong to `toolchain-upgrade`.

| Item | Version | Source |
|---|---|---|
| Go | 1.26.5 | `go.work`, `webhooks/*/go.mod` |
| `github.com/cert-manager/cert-manager` | v1.19.4 | `webhooks/alidns/go.mod` |
| `k8s.io/client-go`, `k8s.io/apimachinery` | v0.35.2 | `webhooks/alidns/go.mod` |

No other third-party dependency. Randomness uses `math/rand/v2`. Tests use the standard
`testing` package and `k8s.io/client-go/kubernetes/fake`.

Module path: `github.com/cheebun/cert-manager-webhooks/pkg/webhook` (its own `go.mod`),
added to the root `go.work`.

## Public API

```go
package webhook

// TXTRecord is one TXT record as the provider reports it.
// ID is opaque to this package; stores use it for Delete.
type TXTRecord struct{ ID, Name, Value string }

// TXTStore is the only thing a provider implements.
// zone and name are absolute FQDNs with a trailing dot, exactly as
// cert-manager passes ResolvedZone and ResolvedFQDN. A store converts them to its
// API's host form itself (usually with RecordName) and compares names
// case-insensitively.
type TXTStore interface {
	// List returns every TXT record at name in zone, across all pages.
	List(ctx context.Context, zone, name string) ([]TXTRecord, error)
	// Create adds one TXT record. It must not modify existing records.
	// A provider-side "duplicate record" error should be returned as ErrRecordExists.
	Create(ctx context.Context, zone, name, value string, ttl int) error
	// Delete removes exactly rec. A record that is already gone returns nil.
	Delete(ctx context.Context, zone string, rec TXTRecord) error
}

var ErrRecordExists = errors.New("webhook: TXT record already exists")

func EnsurePresent(ctx context.Context, s TXTStore, zone, name, value string, ttl int) error
func EnsureAbsent(ctx context.Context, s TXTStore, zone, name, value string) error

func RecordName(fqdn, zone string) (string, error)
func HostMatches(host, fqdn, zone string) bool
func NormalizeTXTValue(v string) string

type Policy struct {
	Attempts  int           // total tries, including the first
	Base, Max time.Duration // backoff bounds
}

var DefaultPolicy = Policy{Attempts: 4, Base: 500 * time.Millisecond, Max: 8 * time.Second}

func Do(ctx context.Context, p Policy, fn func(ctx context.Context) error) error
func Retryable(err error) error
func IsRetryableStatus(code int) bool

const CallTimeout = 30 * time.Second

func WithCallTimeout(ctx context.Context) (context.Context, context.CancelFunc)

func LoadSecretValue(ctx context.Context, kube kubernetes.Interface, ns string,
	ref cmmeta.SecretKeySelector) (string, error)
```

### Behaviour details

**`EnsurePresent`**
- Calls `List` once. If any record's normalized value equals the normalized `value`, returns
  `nil` without calling `Create`.
- Otherwise calls `Create`. `errors.Is(err, ErrRecordExists)` is treated as success.
- Never calls `Delete`.
- Rejects empty `zone`, `name` or `value` before any store call.

**`EnsureAbsent`**
- Calls `List` once, then `Delete` for every matching record (duplicates included).
- Continues past a failed `Delete` and returns all failures joined with `errors.Join`.
- Never deletes a record whose value does not match.

**`RecordName(fqdn, zone)`**
- Case-insensitive. Trailing dots on either argument are ignored.
- Returns the part of `fqdn` left of `zone`, e.g.
  `("_acme-challenge.a.example.com.", "example.com.")` → `"_acme-challenge.a"`.
- Returns `"@"` when `fqdn` equals `zone`. Providers that need `""` for the apex convert it.
- Returns an error if `fqdn` is not `zone` or a subdomain of it on a label boundary
  (`a.badexample.com` is not under `example.com`), or if either argument is empty.

- Returns the result lower-cased. Only one trailing dot is dropped; `"."` alone counts as
  empty, so the root zone is not supported. (Resolved in A2.)

**`HostMatches(host, fqdn, zone)`**
- True when the host, read as a name relative to `zone`, equals `fqdn`, or the host, read as
  an absolute name, equals `fqdn`. A host ending in `.` is read only as absolute. An empty
  host or `fqdn` never matches. (Resolved in A2.)
- True when `host`, as a provider reports it, names the same record as `fqdn`.
- Accepts `host` as a relative name, `"@"`, or an absolute name with or without a trailing
  dot. Case-insensitive.

**`NormalizeTXTValue(v)`**
- Trims surrounding ASCII whitespace, then removes one pair of surrounding double quotes.
- Multi-string TXT values (`"a" "b"`) are out of scope; ACME values are 43 characters.
- Only ASCII whitespace is trimmed (U+00A0 is kept); whitespace inside the quotes is kept.

**`Do` / `Retryable` / `IsRetryableStatus`**
- `Do` retries only errors that were marked by `Retryable` (checked with `errors.As`). Any
  other error returns immediately.
- Backoff is full jitter: the wait before retry *n* (n = 1 is the first retry, i.e. before
  the second try) is uniform in `[0, min(Max, Base·2^(n-1))]`.
- `Attempts < 1` is treated as 1. Zero or negative `Base` or `Max` falls back to
  `DefaultPolicy`'s.
- Errors not marked by `Retryable` are returned unchanged (no attempt count added).
- Stops as soon as `ctx` is done and returns an error that wraps `ctx.Err()` and the last
  attempt's error.
- The final error says how many attempts were made and wraps the last error.
- `Retryable(nil)` returns `nil`.
- `IsRetryableStatus` is true for 429, 500, 502, 503, 504 only.

**`WithCallTimeout`**
- Returns `context.WithTimeout(ctx, CallTimeout)`. A parent deadline that is sooner wins.
- Stores wrap each API call in it; `Do` wraps the whole sequence.

**`LoadSecretValue`**
- Rejects empty `ns`, `ref.Name` or `ref.Key`.
- Reads Secret `ref.Name` in `ns` and returns `data[ref.Key]`. A missing Secret, a missing
  key, and a value that is empty after `strings.TrimSpace` are errors.
- Returns the value with surrounding whitespace trimmed (Secrets created with `echo` end in
  a newline).
- Error messages name the namespace, Secret and key. They never contain the value.

### Concurrency

The package holds no shared mutable state. All functions are safe for concurrent use.

Two concurrent `EnsurePresent` calls for the same value can both pass the `List` check and
create a duplicate. That is acceptable: `EnsureAbsent` deletes every match, and the
conformance suite (next module) checks that. No locking is added.

## Commands

Run from the repository root, with `go.work` active:

```
Test:   go test -race -count=1 -cover ./pkg/webhook/...
Vet:    go vet ./pkg/webhook/...
Lint:   golangci-lint run ./pkg/webhook/...
Tidy:   (cd pkg/webhook && go mod tidy && git diff --exit-code go.mod go.sum)
```

## Project Structure

```
pkg/webhook/
  go.mod
  doc.go          → package doc, states the contract
  txt.go          → TXTRecord, TXTStore, ErrRecordExists, EnsurePresent, EnsureAbsent
  names.go        → RecordName, HostMatches, NormalizeTXTValue
  retry.go        → Policy, DefaultPolicy, Do, Retryable, IsRetryableStatus
  timeout.go      → CallTimeout, WithCallTimeout
  secret.go       → LoadSecretValue
  txt_test.go, names_test.go, retry_test.go, secret_test.go
go.work           → add ./pkg/webhook
LICENSE           → replaced with the MIT text (see Decisions)
README.md         → License section points to MIT
```

`webhooks/*` is not touched by this module. Each new `.go` file starts with
`// SPDX-License-Identifier: MIT`.

## Code Style

```go
// SPDX-License-Identifier: MIT

func EnsureAbsent(ctx context.Context, s TXTStore, zone, name, value string) error {
	if err := validate(zone, name, value); err != nil {
		return fmt.Errorf("ensure absent: %w", err)
	}
	recs, err := s.List(ctx, zone, name)
	if err != nil {
		return fmt.Errorf("list TXT %s in %s: %w", name, zone, err)
	}
	want := NormalizeTXTValue(value)
	var errs []error
	for _, r := range recs {
		if NormalizeTXTValue(r.Value) != want {
			continue
		}
		if err := s.Delete(ctx, zone, r); err != nil {
			errs = append(errs, fmt.Errorf("delete TXT %s (id %s): %w", name, r.ID, err))
		}
	}
	return errors.Join(errs...)
}
```

- Wrap every error with `fmt.Errorf("...: %w", err)`.
- No `panic`, no logging inside the library. Callers log.
- `ctx` is always the first parameter.
- Error text never contains credentials or Secret values.

## Testing Strategy

- Standard `testing`, table-driven, `t.Parallel()` where tests share nothing.
- Tests use an unexported recording fake store defined in `_test.go`. It records every call so
  tests can assert that `EnsurePresent` never deletes and `EnsureAbsent` never touches
  non-matching records. The exported in-memory store belongs to `conformance-suite`.
- Retry tests use millisecond `Base`/`Max` so the suite runs in well under a second.
- `LoadSecretValue` tests use `kubernetes/fake`.
- Every test runs with `-race`.
- Statement coverage for `pkg/webhook` is at least 90%, measured with `-cover`.

## Boundaries

- **Always:** start each behaviour with a failing test; run the Commands above before
  declaring a task done; keep error text free of Secret values.
- **Ask first:** adding any dependency outside the Tech Stack table; changing the exported
  API after this spec is approved; editing anything outside `pkg/webhook/`, `go.work`, `LICENSE` and the README License
  section.
- **Never:** delete or modify a TXT record whose value does not match; log or return a Secret
  value; commit or push without the maintainer asking; touch `webhooks/*` in this module.

## Success Criteria

1. `go test -race -count=1 -cover ./pkg/webhook/...` passes with coverage ≥ 90%.
2. `go vet` and `golangci-lint run` report nothing for `./pkg/webhook/...`.
3. Tests prove each of the following:
   - `EnsurePresent` with value B on a name already holding A creates B and leaves A intact.
   - `EnsurePresent` called twice with the same value calls `Create` once.
   - `EnsurePresent` treats `ErrRecordExists` from `Create` as success.
   - `EnsurePresent` never calls `Delete`.
   - `EnsureAbsent(A)` on a name holding A and B deletes only A.
   - `EnsureAbsent(A)` with two records holding A deletes both.
   - `EnsureAbsent` with no match returns `nil` and calls `Delete` zero times.
   - A quoted stored value `"abc"` matches `abc` in both functions.
   - One failed `Delete` does not stop the others, and the error reports it.
   - `RecordName` cases: subdomain, apex → `"@"`, mixed case, trailing dots, label-boundary
     rejection, empty input.
   - `Do`: success on attempt 3 of 4; non-retryable error makes exactly one call; four
     retryable failures make exactly four calls; a cancelled context stops further attempts.
   - `IsRetryableStatus` for 429, 500, 502, 503, 504 true; 400, 401, 403, 404 false.
   - `LoadSecretValue`: trims trailing newline; missing Secret, missing key, empty value are
     errors; no error string contains the Secret value.
4. `go.work` lists `./pkg/webhook`, and `go build ./...` still succeeds for every existing
   provider module.
5. `LICENSE` holds the MIT text and the README License section links to it.

## Out of Scope (Deferred)

- Webhook server bootstrap wrapper around `cmd.RunWebhookServer`: providers keep their own
  `main` for now; revisit after `legacy-provider-fixes`.
- In-memory exported store and conformance tests: module `conformance-suite`.
- Multi-string TXT values: never produced by ACME.
- Client-side rate limiting and metrics: no current need.
- DNS propagation checks: cert-manager already does this.

## Decisions

1. **License: MIT for the whole repository.**
   Every existing `.go` file with a header already says `SPDX-License-Identifier: MIT`, while
   `LICENSE` and the README say Apache-2.0. The repository contradicts itself today. The
   maintainer is the only human author, so relicensing needs nobody else's consent. lego,
   the main source of borrowed code, is MIT too, so borrowed files only keep lego's copyright
   line. `LICENSE` is replaced with the MIT text (copyright holder: the repository owner) as
   the first commit of this module. Files copied from lego keep their original copyright
   notice; `volcengine-provider` lists them in a `THIRD_PARTY_NOTICES.md`.

2. **Providers consume `pkg/webhook` through a relative `replace`.**
   Each provider `go.mod` gets
   `replace github.com/cheebun/cert-manager-webhooks/pkg/webhook => ../../pkg/webhook`
   together with a `require` of the placeholder version `v0.0.0`. Reasons:
   - The shipped artifact is the container image built from a full checkout; nothing
     consumes provider modules through the Go proxy. The existing tags (`alidns/v1.0.0`) are
     not valid Go module tags for `webhooks/alidns` anyway.
   - A library fix and the provider fixes that need it land in one PR, with one CI run.
     Version tags would need three steps per fix: library PR, library release, provider bump.
   - `go mod tidy` and `go build` work inside a provider directory without `go.work`.
   Costs, handled in `repo-wiring`: CI must rebuild every provider when `pkg/webhook/**`
   changes, and release-please only bumps a provider when a commit touches that provider's
   path, so a library-only fix needs a provider-scoped commit (or a `Release-As` footer) to
   ship. Implemented by the first provider module, not by this one.
