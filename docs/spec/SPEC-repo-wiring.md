# Spec: repo-wiring (CI, release, README) — V1

Status: approved (2026-12-01)
Module id: `repo-wiring` (see [capability-map.md](capability-map.md))
Depends on: [`volcengine-provider`](SPEC-volcengine-provider.md)

## Objective

Make CI cover every module, including `pkg/webhook` and `webhooks/volcengine`, and make a
provider release actually reach users who install the Helm chart.

Users: the maintainer (CI signal, releases) and operators who install with
`helm install` (they get whatever image tag the chart names).

## Findings (at `4e2f3dd`)

| # | Finding | Effect |
|---|---|---|
| R1 | Every chart is `version: 0.1.0`, `appVersion: "0.1.0"`, `image.tag: v0.1.0`, while images are released as `v1.0.0`. Nothing bumps charts, and chart-releaser runs with `skip_existing`. | A chart is published once and never again; `helm install` deploys the `v0.1.0` image, i.e. pre-rewrite code, forever. |
| R2 | `govulncheck` runs with `continue-on-error: true` and installs `@latest`. | It can never fail CI and is not reproducible. `volcengine-provider` requires it to gate. |
| R3 | Build, lint and govulncheck matrices list only the four old providers; chart lint lists only four charts. | `pkg/webhook` and volcengine are untested in CI. |
| R4 | CI runs inside `webhooks/<p>` with the root `go.work` auto-discovered, while `go.work.sum` is git-ignored. | Builds depend on workspace state that is not committed. |
| R5 | release-please bumps a package only for commits touching its path, and has no option to add extra paths (checked against the config schema on 2026-12-01). | A `pkg/webhook` fix alone never releases any provider. |
| R6 | README provider table and architecture tree are out of date (no volcengine, no `pkg/webhook`, wrong layout). | Misleading for users. |

## Design

### CI (`build.yml`, `lint.yml`)

- Matrix entries become module paths:
  `[pkg/webhook, webhooks/alidns, webhooks/namesilo, webhooks/spaceship, webhooks/tencent, webhooks/volcengine]`.
- `GOWORK: off` for every Go job (R4). Each module builds from its own `go.mod`/`go.sum`
  plus the relative `replace`, exactly like goreleaser does.
- Build job steps: `go build ./...`, `go vet ./...`, `go vet -tags integration ./...`
  (integration tests must at least compile), `go mod tidy -diff`, `go test -race
  -coverprofile=coverage.out -covermode=atomic ./...`, Codecov upload (unchanged,
  non-gating).
- `govulncheck`: `continue-on-error` removed; installed as
  `golang.org/x/vuln/cmd/govulncheck@v1.10.0` (latest, released 2026-11-17).
- Chart lint matrix adds `volcengine-webhook`; each chart also runs
  `helm template t charts/<chart>` so template errors fail CI.
- `actionlint` (v1.7.12, released 2026-03-30) runs on `.github/workflows/` in the lint
  workflow.
- Every job runs for every PR; no path filters. A `pkg/webhook` change therefore always
  rebuilds and retests all providers.

### Release (`release-please-config.json`, `.release-please-manifest.json`, `release-please.yml`)

- New package `webhooks/volcengine`, component `volcengine`, manifest entry `"0.0.0"`, so
  the first `feat` releases `0.1.0`.
- Charts follow releases (R1). Each package gets `extra-files` that set, on every release:
  - `charts/<p>-webhook/Chart.yaml` `version` and `appVersion` (YAML updater, `$.version`,
    `$.appVersion`);
  - `charts/<p>-webhook/values.yaml` `image.tag` (generic updater, annotated line
    `tag: v0.1.0 # x-release-please-version`, so the `v` prefix stays).
  Chart version equals app version. Charts live outside the package path, so the
  root-relative path form must be confirmed against release-please's source during
  implementation. **If release-please cannot update files outside the package path, stop
  and ask**; do not move charts.
- **Path rule, confirmed (E1, 2026-12-03).** `release-please-action@v5` (v5.0.0, `45996ed`)
  locks `release-please` 17.6.0 ([package-lock.json](https://github.com/googleapis/release-please-action/blob/45996ed1f6d02564a971a2fa1b5860e934307cf7/package-lock.json)).
  `addPath` in [`src/strategies/base.ts` @ v17.6.0, L758-L774](https://github.com/googleapis/release-please/blob/v17.6.0/src/strategies/base.ts#L758-L774)
  resolves every `extra-files` path: `if (!this.path || this.path === ROOT_PROJECT_PATH || file.startsWith('/')) { file = file.replace(/^\/+/, ''); }`,
  otherwise it prefixes the package path, then `if (/((^|\/)\.{1,2}|^~|^\/*)+\//.test(file)) throw new Error(...)`.
  So paths are package-relative by default, a leading `/` means repo root, and `../` is
  rejected. Config uses `/charts/<p>-webhook/...`.
  `{"type":"yaml","jsonpath":...}` maps to `GenericYaml` ([base.ts L441-L446](https://github.com/googleapis/release-please/blob/v17.6.0/src/strategies/base.ts#L441-L446)),
  which replaces only string values and re-dumps the file with js-yaml
  ([generic-yaml.ts](https://github.com/googleapis/release-please/blob/v17.6.0/src/updaters/generic-yaml.ts)),
  so Chart.yaml comments and quoting are lost on the first bump. The generic updater
  replaces the first `X.Y.Z` on a line containing `x-release-please-version`
  ([generic.ts L19-L24](https://github.com/googleapis/release-please/blob/v17.6.0/src/updaters/generic.ts#L19-L24)),
  so the `v` in `tag: v1.0.0` stays.
- `release-please.yml` gets a `goreleaser-volcengine` job copied from the existing ones,
  and `charts-release` adds it to `needs`. `helm/chart-releaser-action` stays at v1.7.0
  here; `toolchain-upgrade` bumps it.
- `pkg/webhook` is **not** a release-please package (it is never published; providers use
  it through `replace`). R5 is handled by convention, written into `AGENTS.md` by
  `docs-alignment`: a `pkg/webhook` change that alters provider behaviour lands in the same
  PR as a provider-scoped commit for each affected provider, e.g.
  `fix(tencent): pick up pkg/webhook retry fix`.

### README

- Provider table adds Volcengine (TrafficRoute DNS) with directory and chart columns.
- Architecture tree matches reality: `pkg/webhook/`, `webhooks/<p>/<pkg>/`, `charts/<p>-webhook/`.
- Install section: one `helm install` example using the chart repository published by
  chart-releaser (GitHub Pages URL), with `groupName` set explicitly.
- License section was already changed to MIT by `txt-contract`.

## Commands

```
Workflow lint:   go run github.com/rhysd/actionlint/cmd/actionlint@v1.7.12
Per module:      (cd <module> && GOWORK=off go build ./... && GOWORK=off go vet ./... \
                   && GOWORK=off go vet -tags integration ./... && GOWORK=off go mod tidy -diff \
                   && GOWORK=off go test -race -count=1 ./...)
Charts:          for c in charts/*/; do helm lint "$c" && helm template t "$c" >/dev/null; done
JSON check:      python3 -m json.tool release-please-config.json >/dev/null
```

## Project Structure

Only these paths change:

```
.github/workflows/build.yml
.github/workflows/lint.yml
.github/workflows/release-please.yml
release-please-config.json
.release-please-manifest.json
charts/*/values.yaml        → annotate image.tag line
README.md
```

## Code Style

Workflows keep the existing style: one job per concern, `fail-fast: false` matrices,
`actions/*` pinned by major tag as today.

## Testing Strategy

Workflows cannot be unit-tested locally, so verification is layered:

1. `actionlint` clean.
2. Every per-module command above passes locally with `GOWORK=off` for all six modules.
3. `helm lint` and `helm template` pass for all five charts.
4. Release config: confirm from release-please's source (at the version
   `release-please-action@v5` uses) how `extra-files` paths outside the package resolve;
   record the finding and source link in this spec.
5. On GitHub, after the maintainer pushes: the PR's CI shows six module jobs, five chart
   jobs, gating govulncheck. The first release PR shows the chart files bumped. Both are
   checked by the maintainer; pushing is theirs.

## Boundaries

- **Always:** keep job names stable where they exist (branch protection may reference
  them; check `docs/remote-repo-setup.md` before renaming any).
- **Ask first:** pushing, opening PRs, triggering workflows, editing repository settings
  or branch protection, adding a new GitHub Action or secret, moving charts.
- **Never:** add real credentials to CI; make integration tests run in CI; change provider
  code in this module.

## Success Criteria

1. `actionlint` reports nothing.
2. All six modules pass the per-module commands with `GOWORK=off`.
3. Build, lint and govulncheck matrices list all six modules; chart lint lists all five
   charts; no `continue-on-error` remains on govulncheck.
4. `release-please-config.json` has six packages; each package's `extra-files` update its
   chart's `version`, `appVersion` and `image.tag`, with the path rule confirmed from source.
5. `release-please.yml` has a `goreleaser-volcengine` job, and `charts-release` needs it.
6. README lists five providers and shows the real layout.
7. The `pkg/webhook` release convention is handed to `docs-alignment` (listed there).

## Out of Scope (Deferred)

- Collapsing the per-provider goreleaser jobs into one matrix job: larger, untestable
  locally; revisit when a seventh provider arrives.
- Dependabot or Renovate for actions and Go modules.
- Integration tests in CI with real credentials.
- Signing images or charts (cosign) and SBOMs.

## Open Questions

None.

## Update (2026-12-04): OCI charts

Every released chart is also pushed as an OCI artifact to
`oci://ghcr.io/cheebun/cert-manager-webhooks/charts/<p>-webhook`, using chart-releaser-action
v1.9.0's `oci_registry_url` (it runs `cr push` on the same packages it uploads to the GitHub
release, with `skip_existing`). The `charts-release` job gains `packages: write`. Chart
versions released before this change (alidns/namesilo/spaceship/tencent 1.1.0,
volcengine 1.0.0) were backfilled once from their GitHub release assets.

## Update (2026-12-04): image paths

Container images move from `ghcr.io/cheebun/cert-manager-webhooks/<p>` to
`ghcr.io/cheebun/cert-manager-webhooks/webhooks/<p>-webhook`, next to the charts at
`.../charts/<p>-webhook`, so GitHub lists them as `webhooks/<p>-webhook` and
`charts/<p>-webhook`. Images also carry OCI labels (source, description, licenses, version,
revision). The old image packages (`.../<p>`) were deleted on 2026-12-04, so charts
released before v1.1.1 / volcengine v1.0.1 can no longer pull their image. The
new packages, first pushed by the release workflow (v1.1.1 / v1.0.1, 2026-12-04), came out
public and linked; only the chart packages backfilled with a personal token had to be made
public in the web UI. Follow-up:
`dockers`/`docker_manifests` and `archives.format` are deprecated in goreleaser v2.20
(pre-existing; migrate to `dockers_v2`).
