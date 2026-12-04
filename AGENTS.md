# AGENTS.md

Instructions for AI-assisted development on this repository. This file is the single
source of truth for commands and conventions.

## Project Overview

Monorepo of cert-manager DNS01 webhook solvers. Each provider is an independent Go module
under `webhooks/`. `pkg/webhook` is the shared TXT contract library: the `TXTStore`
interface, `EnsurePresent` / `EnsureAbsent`, record-name helpers, retry with per-call
timeout, and Secret loading. `pkg/webhook/webhooktest` holds the conformance suite every
`TXTStore` must pass, plus an in-memory store.

The contract every provider satisfies:

- `Present` only adds. Other TXT values on the same name are left untouched.
- `CleanUp` deletes only the record whose value equals the challenge key.
- Both are idempotent: repeating either call is a no-op that returns `nil`.

Module specs live in [`docs/spec/`](docs/spec/) (start with
[`capability-map.md`](docs/spec/capability-map.md)); the implementation plan is in
[`docs/tasks/`](docs/tasks/). Read the relevant spec before changing a module.

## Repository Structure

```
pkg/webhook/                  → TXT contract library (Go module, never released on its own)
└── webhooktest/              → Conformance suite (Run, Cases) and MemStore
webhooks/<p>/                 → One Go module per provider: alidns, namesilo, spaceship, tencent, volcengine
├── main.go                   → Entrypoint: reads GROUP_NAME, LOG_LEVEL; calls cmd.RunWebhookServer
├── <pkg>/                    → Provider package: alidns, namesilo, spaceship, dnspod (tencent), volcengine
│   ├── config.go             → Solver config decoding and validation
│   ├── client.go             → DNS API transport (volcengine: caller.go)
│   ├── store.go              → webhook.TXTStore implementation
│   ├── solver.go             → Present / CleanUp / Initialize
│   └── log.go                → log/slog JSON logger
├── testdata/                 → acmetest fixtures
├── Dockerfile                → Copies the goreleaser binary into distroless
├── .goreleaser.yml
└── CHANGELOG.md              → Written by release-please (after the first release)
charts/<p>-webhook/           → Helm chart per provider
docs/spec/                    → Module specs
docs/tasks/                   → Plan and task list
```

## Go Module Layout

- Each directory with a `go.mod` is an independent module. Add a dependency to the module
  that uses it.
- Providers use `pkg/webhook` through
  `replace github.com/cheebun/cert-manager-webhooks/pkg/webhook => ../../pkg/webhook`;
  there are no library tags.
- The root `go.work` is for local cross-module editing only. CI and releases run with
  `GOWORK=off`, so every module must build from its own `go.mod` / `go.sum`. Run the
  commands below with `GOWORK=off`.
- Never import one provider from another.

## Coding Conventions

### Language

- All code, comments, identifiers, commit messages and documentation: **English only**.

### License

- MIT. Every `.go` file starts with `// SPDX-License-Identifier: MIT` as its first line.
  Files derived from lego keep lego's copyright line after it.

### Go Standards

- Follow [Effective Go](https://go.dev/doc/effective_go) and
  [Go Code Review Comments](https://go.dev/wiki/CodeReviewComments).
- Wrap errors with context: `fmt.Errorf("<p>: context: %w", err)`.
- No `panic` in `pkg/webhook` or provider packages. `main.go` may panic on an invalid
  startup environment (`GROUP_NAME`, `LOG_LEVEL`).
- Logging: `log/slog` with a JSON handler (see `<pkg>/log.go`).

### Solver Implementation

cert-manager v1.21.3 `webhook.Solver`:

```go
type Solver interface {
    Name() string
    Present(ch *v1alpha1.ChallengeRequest) error
    CleanUp(ch *v1alpha1.ChallengeRequest) error
    Initialize(kubeClientConfig *rest.Config, stopCh <-chan struct{}) error
}
```

Rules for providers:

1. **Implement `webhook.TXTStore`** (`List`, `Create`, `Delete`) and nothing more. All
   add/delete/idempotency logic lives in `pkg/webhook`. Wrap each API call in
   `webhook.Do` with `webhook.WithCallTimeout`; mark transient failures with
   `webhook.Retryable` (use `webhook.IsRetryableStatus` for HTTP codes).
2. **Pass `webhooktest.Run`** in `<pkg>/store_test.go`, against the real store code
   pointed at an `httptest` fake of the provider API (`<pkg>/fake_test.go`).
3. **Present / CleanUp call `webhook.EnsurePresent` / `webhook.EnsureAbsent`** under one
   45 s `context.WithTimeout` budget (below kube-apiserver's 60 s timeout).
4. **Read credentials with `webhook.LoadSecretValue`** from Secrets referenced in the
   solver config, in `ch.ResourceNamespace`. Never from environment variables or files.
5. **Never log credentials or TXT values.** Log op, zone and fqdn only.
6. **No cross-request client caching.** Build the API client and store per request from
   that request's config and Secrets.

### Helm Charts

- One chart per provider at `charts/<p>-webhook/`, chart name `<p>-webhook`.
- Default `groupName` in `values.yaml` is the placeholder `acme.example.com`; users must
  set their own.
- RBAC: minimum permissions only (Secret `get` via a Role in the release namespace, plus
  what cert-manager's webhook framework requires).

### Image

- goreleaser (`webhooks/<p>/.goreleaser.yml`) builds a static binary (`CGO_ENABLED=0`).
  The `Dockerfile` only copies that binary into `gcr.io/distroless/static:nonroot`; it
  has no builder stage.
- Images are published as `ghcr.io/cheebun/cert-manager-webhooks/webhooks/<p>-webhook`
  (multi-arch, tags `vX.Y.Z` and `latest`) with OCI labels; charts as
  `ghcr.io/cheebun/cert-manager-webhooks/charts/<p>-webhook`. Packages first pushed by this
  repository's release workflow come out public and linked to the repository; a package
  first pushed with a personal token is private and must be made public in its settings.

## Testing

Test files in `webhooks/<p>/<pkg>/`:

| File | Purpose |
|---|---|
| `fake_test.go` | `httptest` fake of the provider API |
| `store_test.go` | `webhooktest.Run` conformance against the fake |
| `regression_test.go` | One failing-first test per known defect (legacy providers) |
| `config_test.go` | Config decoding and validation |
| `solver_test.go` | Solver wiring: budget, Secrets, logging |
| `store_integration_test.go` | Conformance against the real API (tencent: `integration_test.go`) |

- Integration tests start with `//go:build integration` (no space after `//`; with a
  space the line is a plain comment and the constraint is ignored). `main_test.go` in a
  provider module is the integration-tagged `acmetest` run.
- Bug fixes: write the failing test first.

## Commands

No Makefile. Run Go commands inside one module (`pkg/webhook` or `webhooks/<p>`):

```bash
cd webhooks/<p>                     # or pkg/webhook
export GOWORK=off
go build ./...
go vet ./...
go vet -tags integration ./...      # integration tests must compile
go mod tidy -diff                   # go.mod / go.sum must be tidy
go test -race -count=1 -cover ./...
golangci-lint run --build-tags integration ./...   # CI uses v2.15.0
go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...
```

From the repository root:

```bash
helm lint charts/<p>-webhook
helm template t charts/<p>-webhook > /dev/null
go run github.com/rhysd/actionlint/cmd/actionlint@v1.7.12
```

CI runs these per module (`build.yml`, `lint.yml`); `vulncheck.yml` reruns govulncheck
weekly.

## Commit Conventions

```
<type>(<scope>): <description>

type:  feat | fix | refactor | perf | docs | test | ci | chore | build | revert | style
scope: webhook | alidns | namesilo | spaceship | tencent | volcengine | repo | deps
```

The PR-title check (`pr-title.yml`) enforces these types and scopes. Dependabot uses
`chore(deps)` (Go modules) and `ci(deps)` (actions).

Examples:
- `fix(volcengine): retry on InternalError`
- `fix(tencent): pick up pkg/webhook retry fix`
- `docs(repo): update provider table`

## Releases

- release-please (`release-please-config.json`) has one package per provider path
  `webhooks/<p>`, tagged `<p>/vX.Y.Z`; the chart version and appVersion follow via
  `extra-files`. A package is bumped only by commits that touch its path.
- `pkg/webhook` is not a release-please package. A `pkg/webhook` change that alters
  provider behaviour lands together with a provider-scoped commit for each affected
  provider (for example `fix(tencent): pick up pkg/webhook retry fix`), or no provider
  is released.
- Multi-package changes are rebase-merged so release-please sees every conventional
  commit. Single-purpose PRs may be squash-merged; the PR title becomes the commit.
- The release PR (`chore: release main`) is opened with `GITHUB_TOKEN`, so its Build, Lint
  and PR Title runs never start any job and show as failed once the PR is merged. That is
  expected, not a broken release: the PR only changes versions, CHANGELOGs and chart
  versions, and CI runs on `main` after the merge. Squash-merge it after checking the
  versions.

## Adding a New Provider

1. Copy `webhooks/volcengine/` and `charts/volcengine-webhook/`; rename the module path,
   package, solver name and chart.
2. Implement `<pkg>/store.go` against the provider API, with `fake_test.go` and
   `store_test.go` passing `webhooktest.Run`.
3. Add the module to `go.work`.
4. Add a `webhooks/<p>` package to `release-please-config.json` with the chart
   `extra-files`, and a release job for it in `.github/workflows/release-please.yml`.
5. Add the module to the `build`, `lint-go` and `govulncheck` matrices (`build.yml`,
   `lint.yml`, `vulncheck.yml`) and the chart to `lint-helm`.
6. Dependabot already covers `/webhooks/*`; add a group only for a new SDK family.
7. Add a row to the provider table in `README.md`.
