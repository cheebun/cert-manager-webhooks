# Spec: docs-alignment — V1

Status: approved (2026-12-01)
Module id: `docs-alignment` (see [capability-map.md](capability-map.md))
Depends on: [`toolchain-upgrade`](SPEC-toolchain-upgrade.md)

## Objective

Make every document in the repository describe the code as it is after the previous six
modules, and add one cheap check so license headers cannot drift again.

Users: humans reading README and `docs/`, and AI agents reading `AGENTS.md` / `CLAUDE.md`
(an agent follows wrong instructions literally).

## Drift inventory (at `4e2f3dd`; re-check after `toolchain-upgrade`)

### `AGENTS.md`

| # | Says | Reality / change |
|---|---|---|
| D1 | `pkg/webhook` is a "shared bootstrap library" | It is the TXT contract library (`TXTStore`, `EnsurePresent`/`EnsureAbsent`, retry, Secret loading) plus `webhooktest`. |
| D2 | `pkg/webhook` "in CI it is fetched by version tag" | Providers use `replace => ../../pkg/webhook`; CI and releases run with `GOWORK=off`. |
| D3 | Solver `Initialize(kubeClientSet kubernetes.Interface, …)` | `Initialize(kubeClientConfig *rest.Config, stopCh <-chan struct{})`. |
| D4 | Rules 1–5 for solvers | Replace with: implement `webhook.TXTStore`, pass `webhooktest.Run`, call `EnsurePresent`/`EnsureAbsent` under the 45 s budget, never log credentials or TXT values. |
| D5 | Logging: `klog` | `log/slog`. |
| D6 | Charts at `webhooks/<p>/deploy/chart/`, named `cert-manager-webhook-<p>` | `charts/<p>-webhook/`, named `<p>-webhook`. |
| D7 | Dockerfile: multi-stage builder | goreleaser builds a static binary; the Dockerfile copies it into `gcr.io/distroless/static:nonroot`. |
| D8 | `// go:build integration` | `//go:build integration` (the space disables the constraint). |
| D9 | Test naming rule `solver_test.go` only | The real convention: `store_test.go` (conformance), `regression_test.go`, `config_test.go`, `fake_test.go`. |
| D10 | Commit scopes lack `volcengine` | Add it. |
| D11 | `make build`, `make test`, `make lint` | No Makefile exists; list the real per-module commands. |
| D12 | "Adding a new provider" copies alidns | Copy volcengine; add go.work, release-please package + chart `extra-files`, CI matrices, README row. |
| D13 | (missing) | The `pkg/webhook` release convention from `repo-wiring` R5. |
| D14 | (missing) | Pointer to `docs/spec/` as the source of module specs. |

### `CLAUDE.md`

- C1: Header does not follow the maintainer's standard template (`# CLAUDE.md`, the fixed
  description line, `@AGENTS.md` on its own line).
- C2: Its "Build & Test Commands" duplicate and contradict `AGENTS.md` (`go test ./...` from
  the root does not test modules). Commands move to `AGENTS.md`; `CLAUDE.md` keeps only the
  template plus Claude-specific notes that are still true.

### `docs/`

- F1: `docs/dns01-webhook-flow.md` and `docs/dns01-webhook-flow.zh-CN.md` describe the old
  behaviour as correct: "Update first record in place ✅", "Delete ALL records where host
  == …", and an alidns `DeleteSubDomainRecords` path that does not exist in the code.
  Rewrite both to the contract (add only; delete only the matching value; idempotent),
  with a short "why" section on `example.com` + `*.example.com`. The zh-CN file stays
  Chinese; it is an existing translation, kept in step with the English one.
- F2: `docs/remote-repo-setup.md`: check that required status-check names match the job
  names after `repo-wiring`; fix if not.

### Source headers

- H1: Some `.go` files have no `// SPDX-License-Identifier: MIT` line (e.g. test files
  that survive the rewrite, `main.go` files). Add it to every tracked `.go` file.
- H2: Add a CI step in `lint.yml` that fails when any tracked `.go` file does not start
  with that line:
  `git ls-files '*.go' | xargs -I{} sh -c 'head -1 "{}" | grep -qx "// SPDX-License-Identifier: MIT" || echo "{}"' | (! grep .)`.
  Files copied from lego keep lego's copyright line after the SPDX line.

## Commands

```
Header check:  the H2 one-liner above, run locally
Workflow lint: go run github.com/rhysd/actionlint/cmd/actionlint@v1.7.12
Link check:    grep every relative link in *.md and test -e on its target (small script in scratch, not committed)
```

## Project Structure

```
AGENTS.md
CLAUDE.md
docs/dns01-webhook-flow.md
docs/dns01-webhook-flow.zh-CN.md
docs/remote-repo-setup.md        → only if F2 finds a mismatch
webhooks/**/*.go, pkg/**/*.go    → header line only (H1)
.github/workflows/lint.yml       → H2 step
```

## Testing Strategy

- Every command, path and file name written into `AGENTS.md` is checked to exist or run
  successfully; the task report lists each with its result.
- H2 step passes locally and `actionlint` is clean.
- Relative links in all edited Markdown resolve.

## Boundaries

- **Always:** describe what the code does now, not what it should do later; keep
  `AGENTS.md` the single source of truth for commands.
- **Ask first:** deleting any document; changing `docs/remote-repo-setup.md` instructions
  that act on the live GitHub repository.
- **Never:** change code behaviour in this module (header lines only); copy secrets,
  real zone names or cluster details into docs.

## Success Criteria

1. Every row D1–D14, C1–C2, F1–F2, H1–H2 is fixed or recorded as "no change needed" with
   the reason.
2. `CLAUDE.md` matches the standard template, and every command in `AGENTS.md` runs.
3. The H2 check passes and runs in CI.
4. Neither DNS01 flow document describes updating or bulk-deleting TXT records as correct.
5. All relative links in edited Markdown resolve.

## Out of Scope (Deferred)

- A docs site, generated API docs, or per-provider README rewrites beyond the root README.
- Translating other documents into Chinese.

## Open Questions

None.
