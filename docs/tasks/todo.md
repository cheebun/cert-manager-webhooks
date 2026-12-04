# Task List

Status legend: `[ ]` open, `[~]` running, `[x]` verified. Plan: [plan.md](plan.md).
"Verify" commands are run by the implementer and re-run by the verifier.

## A — txt-contract ([spec](../spec/SPEC-txt-contract.md))

- [x] **A1** License to MIT
  - Acceptance: `LICENSE` is the MIT text, `Copyright (c) 2026 cheebun`; README License section links MIT.
  - Verify: `head -3 LICENSE`; `grep -n -A2 '## License' README.md`
  - Files: `LICENSE`, `README.md`
- [x] **A2** Module scaffold + names (depends: —)
  - Acceptance: `RecordName`, `HostMatches`, `NormalizeTXTValue` per spec; `go.work` lists `./pkg/webhook`.
  - Verify: `go test -race -count=1 -cover ./pkg/webhook/...`; `go vet ./pkg/webhook/...`; old providers `go build ./...`
  - Files: `go.work`, `pkg/webhook/{go.mod,doc.go,names.go,names_test.go}`, `.gitignore` (line 2 anchored to `webhooks/*/webhook`; it used to ignore `pkg/webhook`)
- [x] **A3** Retry + timeout (depends: A2)
  - Acceptance: `Policy`, `DefaultPolicy`, `Do`, `Retryable`, `IsRetryableStatus`, `CallTimeout`, `WithCallTimeout` per spec.
  - Verify: as A2
  - Files: `pkg/webhook/{retry.go,timeout.go,retry_test.go}`
- [x] **A4** TXT contract (depends: A2)
  - Acceptance: `TXTRecord`, `TXTStore`, `ErrRecordExists`, `EnsurePresent`, `EnsureAbsent`; all contract tests in spec Success Criterion 3.
  - Verify: as A2
  - Files: `pkg/webhook/{txt.go,txt_test.go}`
- [x] **A5** Secret loading (depends: A2)
  - Acceptance: `LoadSecretValue` per spec; no error string contains the value.
  - Verify: as A2 + `(cd pkg/webhook && go mod tidy -diff)`
  - Files: `pkg/webhook/{secret.go,secret_test.go,go.mod,go.sum}`
- [x] **A-gate** coverage ≥ 90 %, golangci-lint clean

## B — conformance-suite ([spec](../spec/SPEC-conformance-suite.md))

- [x] **B1** MemStore (depends: A-gate)
  - Files: `pkg/webhook/webhooktest/{memstore.go,memstore_test.go}`
- [x] **B2** Suite, 16 cases, broken stores (depends: B1)
  - Files: `pkg/webhook/webhooktest/{doc.go,suite.go,cases.go,suite_test.go,broken_test.go}`
- [x] **B-gate** `webhooktest` ≥ 85 %, `pkg/webhook` ≥ 90 %, every broken store fails its cases, suite < 2 s

## C — volcengine-provider ([spec](../spec/SPEC-volcengine-provider.md))

- [x] **C1** Module scaffold + config + log (depends: B-gate)
  - Files: `go.work`, `webhooks/volcengine/{go.mod,go.sum}`, `volcengine/{config.go,config_test.go,log.go}`
- [x] **C2** Caller: https, signing, `APIError`, classify (depends: C1)
  - Files: `volcengine/{caller.go,caller_test.go}`, `go.mod`, `go.sum`
- [x] **C3** Fake API + store + conformance; pin error codes and page size from docs (depends: C2)
  - Files: `volcengine/{fake_test.go,store.go,store_test.go}`
- [x] **C4** Solver + main (depends: C3)
  - Files: `volcengine/{solver.go,solver_test.go}`, `main.go`
- [x] **C5** Packaging (depends: C4)
  - Files: `Dockerfile`, `.goreleaser.yml`, `THIRD_PARTY_NOTICES.md`, root `.gitignore`
- [x] **C6** Integration tests + testdata (depends: C4)
  - Files: `main_test.go`, `volcengine/store_integration_test.go`, `testdata/volcengine/{config.json,credentials.yaml,README.md}`
- [x] **C7** Chart `charts/volcengine-webhook/` copied from tencent (depends: C5)
- [x] **C-gate** unit ≥ 80 %, govulncheck clean, `helm lint` + `helm template` (buildx amd64/arm64 NOT run locally; first image build happens in goreleaser on release)
- [x] **C-real** (2026-12-04) conformance on the real API + staging and production certs; error codes recorded in spec (acmetest not run)

## D — legacy rewrites ([spec](../spec/SPEC-legacy-provider-fixes.md)); four providers in parallel

For each `p` in tencent, namesilo, alidns, spaceship:

Change (2026-12-03): D-p.a and D-p.b run in one agent, in two phases, because the new
`Solver` skeleton cannot coexist with the old `Solver` in one package. Phase a deletes the
old package code (after listing the behaviours its tests covered) and adds the skeleton,
fake and failing tests; phase b implements. One commit per provider after verification.

- [ ] **D-p.a** Fake API, skeleton solver, failing tests (depends: B-gate)
  - Acceptance: every defect id for `p` has a `TestRegression_<id>_…`; conformance and config-compat tests present; all fail against the skeleton (red output saved in report); list of behaviours covered by the old tests.
  - Files: `go.mod`/`go.sum` (+replace), `<pkg>/{fake_test.go,regression_test.go,store_test.go,config_test.go}`, skeleton `<pkg>/solver_new.go`
- [ ] **D-p.b** Rewrite (depends: D-p.a)
  - Acceptance: old files deleted; `config.go`, `client.go`, `store.go`, `solver.go`, `log.go`; all tests green; ≥ 80 %; every listed old behaviour re-covered.
  - Files: everything under `webhooks/<p>/<pkg>/`, `webhooks/<p>/main.go` (header only)

- [x] D-tencent.a · [x] D-tencent.b
- [x] D-namesilo.a · [x] D-namesilo.b
- [x] D-alidns.a · [x] D-alidns.b
- [x] D-spaceship.a · [x] D-spaceship.b
- [ ] **D-tencent-real** (maintainer) conformance + acmetest on DNSPod

## E — repo-wiring ([spec](../spec/SPEC-repo-wiring.md)) (depends: C-gate, all D-p.b)

- [x] **E1** Confirm release-please `extra-files` path resolution from source (no files; finding recorded in spec)
- [x] **E2** CI matrices, `GOWORK=off`, gating govulncheck, actionlint, helm template — `build.yml`, `lint.yml`
- [x] **E3** Release config + volcengine job + chart annotations — `release-please-config.json`, `.release-please-manifest.json`, `release-please.yml`, `charts/*/values.yaml`
- [x] **E4** README providers, layout, install example
- [x] **E-gate** (2026-12-03: six modules build/vet/tidy/race/lint/govulncheck v1.10.0 clean, five charts lint+template, actionlint clean)

## F — toolchain-upgrade ([spec](../spec/SPEC-toolchain-upgrade.md)) (depends: E-gate)

- [x] **F0** Re-verify every version in the spec table
- [x] **F1** `pkg/webhook` + `go.work` · [x] **F2–F6** one per provider (parallel) · [x] **F7** CI action/linter versions
- [x] **F-gate** (maintainer's tencent / volcengine real-API runs still open)

## G — docs-alignment ([spec](../spec/SPEC-docs-alignment.md)) (depends: F-gate)

- [x] **G1** `AGENTS.md`, `CLAUDE.md` (D1–D14, C1–C2)
- [x] **G2** DNS01 flow docs en + zh-CN (F1)
- [x] **G3** SPDX headers + CI check (H1–H2)
- [x] **G4** `docs/remote-repo-setup.md` status-check names (F2) — no change needed: `main` has no branch protection or rulesets (checked 2026-12-03); merge methods already documented by repo-automation
- [x] **G-gate** (2026-12-03: AGENTS.md commands run on a module, CLAUDE.md == template, flow docs links and identifiers checked, SPDX job proven red/green)
