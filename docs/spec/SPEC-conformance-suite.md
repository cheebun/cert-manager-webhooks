# Spec: conformance-suite (`pkg/webhook/webhooktest`) — V1

Status: approved (2026-11-27)
Module id: `conformance-suite` (see [capability-map.md](capability-map.md))
Depends on: [`txt-contract`](SPEC-txt-contract.md)

## Objective

One reusable test suite that proves a `webhook.TXTStore` implementation honours the
contract, plus an in-memory store for unit tests that do not need a real API.

Consumers:

- Each provider's unit tests. They run the suite against the provider's real store code,
  pointed at an `httptest` fake of that provider's HTTP API.
- Each provider's integration tests (build tag `integration`). They run the same suite
  against the real DNS API on a test zone.
- Tests anywhere in the repo that need a `TXTStore` and do not care about a provider
  (`MemStore`).

Why: the bugs found in all four existing providers (overwrite on Present, delete-by-name on
CleanUp, first page only) are store-level bugs. A shared suite catches them once for every
provider, and a new provider is "done" only when it passes.

## Tech Stack

Same module as `txt-contract` (`github.com/cheebun/cert-manager-webhooks/pkg/webhook`), new
subpackage `webhooktest`. No new `go.mod`, no new dependency: standard library only
(`testing`, `context`, `crypto/rand`, `encoding/base64`, `sync`, `time`).

## Public API

```go
package webhooktest

// Options adapts the suite to one store. The zero value suits an in-memory or
// httptest-backed store.
type Options struct {
	// Zone is the absolute zone, with trailing dot. Default "example.com.".
	Zone string
	// TTL passed to Create. Default 600.
	TTL int
	// NewName returns a fresh absolute record name under Zone for one case.
	// Default: "_acme-challenge.cmwtest-<8 random hex>." + Zone, so the parent
	// name is never the zone apex.
	NewName func() string
	// Consistency is how long a check polls List for a write to show up.
	// 0 (default) checks once. Integration runs against real APIs set it, e.g. 30s.
	Consistency time.Duration
	// PageProbe, when > 0, makes the "list-paginates" case create this many records on
	// one name. Set it above the page size of the store's API (or of the fake server).
	// 0 skips that case.
	PageProbe int
}

// Case is one named contract check. Check returns an error instead of failing a
// *testing.T, so the suite can be tested against deliberately broken stores.
type Case struct {
	Name  string
	Check func(ctx context.Context, s webhook.TXTStore, env Env) error
}

// Env is what a Check gets besides the store: the resolved options and a name and
// value source. Every record a Check creates is tracked so Run can remove it.
type Env struct { /* unexported fields */ }

func (e Env) Zone() string
func (e Env) TTL() int
func (e Env) NewName() string
func (e Env) NewValue() string // 43-char base64url, like an ACME key authorization digest

func Cases(opts Options) []Case

// Run runs every case as a subtest with a fresh store from newStore, then deletes
// every record the case created (best effort, reported with t.Errorf on failure).
func Run(t *testing.T, newStore func(t *testing.T) webhook.TXTStore, opts Options)

// MemStore is a concurrency-safe in-memory TXTStore.
type MemStore struct { /* unexported fields */ }

type MemOption func(*MemStore)

func WithRejectDuplicates() MemOption // Create of an existing value returns webhook.ErrRecordExists
func NewMemStore(opts ...MemOption) *MemStore

func (m *MemStore) List(ctx context.Context, zone, name string) ([]webhook.TXTRecord, error)
func (m *MemStore) Create(ctx context.Context, zone, name, value string, ttl int) error
func (m *MemStore) Delete(ctx context.Context, zone string, rec webhook.TXTRecord) error

// Test helpers.
func (m *MemStore) Records() []webhook.TXTRecord // snapshot of every record, sorted by ID
func (m *MemStore) Calls() []Call                // every call in order
func (m *MemStore) FailNext(op Op, err error, n int) // next n calls of op return err

type Op string

const (
	OpList   Op = "list"
	OpCreate Op = "create"
	OpDelete Op = "delete"
)

type Call struct {
	Op               Op
	Zone, Name, Value string // Value empty for list; Name from the record for delete
	ID               string // delete only
}
```

### Cases (normative)

Case names are stable identifiers; provider specs and CI output refer to them.

| Name | Steps | Pass condition |
|---|---|---|
| `list-empty` | List a fresh name | Empty slice, nil error |
| `create-then-list` | Create A, List | Exactly one record; normalized value A; non-empty ID; `HostMatches(rec.Name, name, zone)` |
| `create-keeps-others` | Create A, Create B, List | Both A and B present |
| `create-duplicate` | Create A twice | Second call returns nil or `ErrRecordExists`; List holds ≥ 1 record with A and nothing else |
| `delete-only-target` | Create A, B; Delete the A record | List holds only B |
| `delete-gone-is-nil` | Create A; Delete it twice | Second Delete returns nil |
| `list-isolated` | Create A on name N, B on `x.N`, C on the parent of N | List(N) returns only A |
| `list-paginates` | Create `PageProbe` distinct values on N | List returns all of them, no duplicates |
| `list-cancelled-ctx` | List with an already-cancelled context | Non-nil error, no panic |
| `ensure-present-adds` | `EnsurePresent` A, then B | Both present |
| `ensure-present-idempotent` | `EnsurePresent` A twice | Exactly one record with A |
| `ensure-absent-only-matching` | Records A, B; `EnsureAbsent` A | Only B remains |
| `ensure-absent-no-match` | Record B; `EnsureAbsent` A | Nil error; B remains |
| `ensure-absent-idempotent` | Record A; `EnsureAbsent` A twice | Both nil; name empty |
| `wildcard-and-apex` | Simulates `example.com` + `*.example.com`: `EnsurePresent` A and B on one name, then `EnsureAbsent` B, then A | After the first cleanup only A remains; after the second the name is empty |
| `concurrent-present` | 4 goroutines each `EnsurePresent` a distinct value on one name | All 4 values present |

"Present"/"remains" checks poll `List` up to `Options.Consistency` before failing.

Resolved in B2:

- `ensure-absent-idempotent` runs the second `EnsureAbsent` against a stale `List`
  snapshot (as a CleanUp retry sees a slow API), so the second call really deletes a gone
  record and must get `nil`.
- `list-isolated` uses the parent of `NewName()` (first label removed) and fails if that
  parent is the zone apex.
- Cases wait for their own writes to show before the next contract call, so slow APIs are
  not blamed for contract violations.
- Cleanup compares normalized values; a `Zone` without trailing dot gets one; negative
  `Consistency` / `PageProbe` count as 0.
- Known limit (`shortcut:` in `suite.go`): cleanup lists each name once, so with
  `Consistency > 0` a write the API has not shown yet can leak a test record.

### Behaviour details

- **Isolation between runs.** Default names carry random hex, values are random, so two CI
  jobs against one real zone never see each other's records.
- **Cleanup.** `Env` records every value a case creates. After the case, `Run` lists each
  name it touched and deletes records whose value it created, and only those. Cleanup runs
  even when the case fails (`t.Cleanup`).
- **Failure messages** name the case, the zone, the record name, and expected versus actual
  normalized values, so a failing provider test is diagnosable from CI output alone.
- **Timeouts.** Each case runs under its own context of `2*Consistency + 30s`, so a hung
  store fails the case instead of the whole test binary.
- **`MemStore`** keys records by `(lower(zone), lower(name))`, assigns IDs `"1"`, `"2"`, …
  from an atomic counter, honours a cancelled context with `ctx.Err()` on every method, and
  guards state with one `sync.Mutex`. `Delete` of an unknown ID returns nil. `FailNext`
  failures are consumed before the call touches state.
- Resolved in B1: `Calls()` records every call when it starts, including failed and
  cancelled ones; a cancelled context wins over `FailNext` and does not consume it;
  `FailNext` with `n <= 0` or a nil error clears that op; `Delete` looks up the ID within
  the record's zone only; duplicate checks are per `(zone, name)`; a zero-value `MemStore`
  is usable.

## Commands

From the repository root, with `go.work` active:

```
Test:   go test -race -count=1 -cover ./pkg/webhook/...
Vet:    go vet ./pkg/webhook/...
Lint:   golangci-lint run ./pkg/webhook/...
Tidy:   (cd pkg/webhook && go mod tidy && git diff --exit-code go.mod go.sum)
```

## Project Structure

```
pkg/webhook/webhooktest/
  doc.go          → how providers wire the suite (unit with httptest, integration with real API)
  suite.go        → Options, Env, Case, Cases, Run, cleanup, polling
  cases.go        → one function per case in the table above
  memstore.go     → MemStore, MemOption, Op, Call, FailNext
  memstore_test.go
  suite_test.go   → MemStore passes; broken stores fail the expected cases
  broken_test.go  → deliberately broken stores used by suite_test.go
```

Nothing outside `pkg/webhook/webhooktest/` changes.

## Code Style

```go
// SPDX-License-Identifier: MIT

func checkDeleteOnlyTarget(ctx context.Context, s webhook.TXTStore, env Env) error {
	name, a, b := env.NewName(), env.NewValue(), env.NewValue()
	if err := env.create(ctx, s, name, a); err != nil {
		return err
	}
	if err := env.create(ctx, s, name, b); err != nil {
		return err
	}
	recA, err := env.find(ctx, s, name, a)
	if err != nil {
		return err
	}
	if err := s.Delete(ctx, env.Zone(), recA); err != nil {
		return fmt.Errorf("delete %s value %s: %w", name, short(a), err)
	}
	return env.expectValues(ctx, s, name, b)
}
```

Conventions from `txt-contract` apply: wrapped errors, no panics, no logging, `ctx` first.

## Testing Strategy

The suite is itself tested in two directions:

1. **Positive:** `Run` passes against `NewMemStore()` and `NewMemStore(WithRejectDuplicates())`,
   with `PageProbe` exercised through a paging wrapper around `MemStore` (page size 3,
   `PageProbe` 7). After `Run`, `MemStore.Records()` is empty.
2. **Negative:** each broken store in `broken_test.go` is checked against `Cases()` by calling
   `Check` directly, and must fail at least the listed case:

| Broken store | Defect | Must fail |
|---|---|---|
| `overwriteStore` | Create replaces existing values on the name | `create-keeps-others`, `ensure-present-adds` |
| `deleteByNameStore` | Delete removes every record on the name | `delete-only-target`, `ensure-absent-only-matching` |
| `firstPageStore` | List returns only the first page | `list-paginates` |
| `strictDeleteStore` | Delete of a gone record returns not-found | `delete-gone-is-nil`, `ensure-absent-idempotent` |
| `leakyListStore` | List matches by suffix, returning child names | `list-isolated` |
| `ignoreCtxStore` | Ignores context cancellation | `list-cancelled-ctx` |

`MemStore` unit tests cover `FailNext`, `Calls`, case-insensitive keys, and concurrent use
under `-race`. Coverage of `webhooktest` is at least 85%.

## Boundaries

- **Always:** write each case's negative test (its broken store) before the case; run the
  Commands before declaring a task done.
- **Ask first:** adding, removing or renaming a case after approval (case names are an
  interface); changing `txt-contract`'s exported API; any new dependency.
- **Never:** have the suite delete a record whose value it did not create (it runs against
  real zones); hard-code a real zone or credential; touch `webhooks/*` in this module;
  commit or push without the maintainer asking.

## Success Criteria

1. `go test -race -count=1 -cover ./pkg/webhook/...` passes; `webhooktest` coverage ≥ 85%;
   `pkg/webhook` coverage stays ≥ 90%.
2. `go vet` and `golangci-lint run` report nothing for `./pkg/webhook/...`.
3. `Run` passes against both `MemStore` modes and the paging wrapper, and leaves the store
   empty.
4. Every row of the broken-store table fails its listed cases.
5. A cleanup test proves that pre-existing records not created by the suite survive `Run`
   (a `MemStore` seeded with a foreign value on the same zone still holds it afterwards).
6. The full suite against `MemStore` finishes in under 2 seconds.

## Out of Scope (Deferred)

- Multi-string TXT values and TTL verification: ACME does not need them; not every API
  reports TTL.
- Rate-limit simulation in `MemStore` beyond `FailNext`: providers test retries in their own
  fakes.
- An integration runner (CI job with real credentials): `repo-wiring` decides whether CI
  ever holds real keys; for now integration runs are manual.
- Running cert-manager's `acmetest` (full webhook server): stays in each provider module.

## Open Questions

None. One clarification was made to `txt-contract` while writing this spec: `zone` and
`name` passed to a `TXTStore` are absolute FQDNs with a trailing dot (cert-manager's
`ResolvedZone` / `ResolvedFQDN`), compared case-insensitively. The suite depends on that.
