# Spec: toolchain-upgrade — V1

Status: approved (2026-12-01)
Module id: `toolchain-upgrade` (see [capability-map.md](capability-map.md))
Depends on: [`legacy-provider-fixes`](SPEC-legacy-provider-fixes.md), [`repo-wiring`](SPEC-repo-wiring.md)

## Objective

Bring every module and the CI toolchain to current releases in one reviewed step, after
the rewrites land, so upgrade breakage is not mixed with behaviour changes.

## Target versions (verified 2026-12-01, re-verified 2026-12-03 in F0)

| Item | From | To | Source |
|---|---|---|---|
| Go (`go` directive in every `go.mod` and `go.work`) | 1.26.5 | 1.27.4 | https://go.dev/dl/?mode=json |
| `github.com/cert-manager/cert-manager` | v1.19.4 | v1.21.3 (2026-10-23) | GitHub releases |
| `k8s.io/client-go`, `apimachinery`, `apiextensions-apiserver` | v0.35.2 | v0.36.2 | cert-manager v1.21.3 `go.mod` |
| `github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/common` | v1.3.51 | v1.3.226 (2026-12-03) | proxy.golang.org |
| `github.com/tencentcloud/tencentcloud-sdk-go/tencentcloud/dnspod` | v1.3.24 | v1.3.225 (2026-12-02) | proxy.golang.org |
| `github.com/alibabacloud-go/darabonba-openapi/v2` | v2.1.15 | v2.2.6 (2026-11-24) | proxy.golang.org |
| `github.com/alibabacloud-go/alidns-20150109/v4` | v4.7.0 | v4.7.0 (already latest) | proxy.golang.org |
| `github.com/alibabacloud-go/tea` | v1.4.0 | v1.5.4 (2026-11-03) | proxy.golang.org |
| `github.com/volcengine/volc-sdk-golang` | v1.0.260 | v1.0.261 (2026-11-30) | proxy.golang.org |
| `go.opentelemetry.io/otel`, `otel/sdk`, `otel/trace`, `otel/metric` (indirect) | v1.45.0 via cert-manager v1.21.3 | v1.47.0 (2026-10-02, latest) | proxy.golang.org; fixes GO-2026-6974, GO-2026-6975 reachable from namesilo; applied to every provider that pulls otel |
| golangci-lint | v2.12.2 | v2.15.0 (2026-10-16) | GitHub releases |
| `golangci/golangci-lint-action` | v7 | v9 (v9.3.0) | GitHub releases |
| `helm/chart-releaser-action` | v1.7.0 | v1.9.0 (2026-10-31) | GitHub releases |

Rules:

- k8s.io modules follow **cert-manager's** requirement (v0.36.2), not the newest
  client-go (v0.37.3). Mixing minor versions with cert-manager is unsupported.
- Re-check every row immediately before implementing. If something newer exists, use it
  and update this table with version, date and source.
- Other direct dependencies (testify, `x/crypto/x509roots/fallback`, …) go to their latest
  with `go get <module>@latest`; indirect ones move only as `go mod tidy` requires.

## Known risk

- Why now: govulncheck (gating since `repo-wiring`) finds 5–15 reachable vulnerabilities
  in `pkg/webhook` and the four old providers on cert-manager v1.19.4 dependencies;
  volcengine is already clean on v1.19.6.

- cert-manager's `Solver` interface and `cmd.RunWebhookServer` are unchanged between
  v1.19.4 and v1.21.3 (compared 2026-12-01).
- `test/acme` (acmetest) option functions **did** change between those versions. Every
  integration test must still compile: `go vet -tags integration ./...` is part of the
  gate.
- golangci-lint v2.15.0 may report new findings. Fix them; a `//nolint` needs a linter name
  and a one-line reason.

## Commands

Per module, `GOWORK=off`:

```
go get github.com/cert-manager/cert-manager@v1.21.3 k8s.io/client-go@v0.36.2 \
       k8s.io/apimachinery@v0.36.2 k8s.io/apiextensions-apiserver@v0.36.2   # provider modules
go get <other direct deps>@latest
go mod edit -go=1.27.4 && go mod tidy
go build ./... && go vet ./... && go vet -tags integration ./...
go test -race -count=1 ./...
golangci-lint run ./...          # v2.15.0
govulncheck ./...
```

Root: `go work edit -go=1.27.4`. Leftover check:
`git grep -n -e '1\.26\.5' -e 'v1\.19\.4' -e 'v0\.35\.2' -e 'v2\.12\.2'` returns nothing
outside `CHANGELOG.md` and `docs/spec/`.

## Project Structure

```
go.work
pkg/webhook/go.mod, go.sum
webhooks/*/go.mod, go.sum
webhooks/*/**.go                 → only where the upgrade or new lint findings require it
.github/workflows/lint.yml       → golangci-lint version, action major
.github/workflows/release-please.yml → chart-releaser-action version
```

One commit per module (`chore(<scope>): upgrade toolchain and dependencies`), plus one for
CI, so a breaking module can be reverted alone.

## Testing Strategy

No new tests. The full existing suites (unit, conformance, regression, config
compatibility), integration compile checks and govulncheck are the gate. The tencent and
volcengine real-API integration runs are repeated by the maintainer after the upgrade.

## Boundaries

- **Always:** upgrade one module per commit; run the full Commands for each.
- **Ask first:** any version that is not the latest release (e.g. holding back because of a
  break); changing code beyond what the upgrade or the linter requires.
- **Never:** silence a new lint finding without a reason; skip a failing test; move
  k8s.io modules past cert-manager's requirement.

## Success Criteria

1. Every module: build, vet, vet with `-tags integration`, race tests, golangci-lint
   v2.15.0, govulncheck all pass with `GOWORK=off`.
2. Every `go.mod` and `go.work` says `go 1.27.4`; every provider requires
   cert-manager v1.21.3 and k8s.io v0.36.2.
3. The leftover `git grep` returns nothing outside `CHANGELOG.md` and `docs/spec/`.
4. The target-versions table matches what was actually installed, with dates and sources.
5. Maintainer re-runs tencent and volcengine integration; both pass.

## Out of Scope (Deferred)

- Automated dependency updates (Dependabot / Renovate).
- `actions/checkout` and `actions/setup-go` majors: already current (v7.0.1, v7.1.0).
- Base image changes in Dockerfiles.

## Open Questions

None.
