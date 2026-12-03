# Implementation Plan

Specs: [docs/spec/](../spec/capability-map.md) (all approved 2026-12-01).
Task list: [todo.md](todo.md).
Working tree: `cmw-int`, branch `feat/pkg-webhook` (from `origin/main` `4e2f3dd`).

## Build order

```
A txt-contract ─► B conformance-suite ─┬─► C volcengine-provider ─┐
                                       └─► D legacy rewrites ─────┴─► E repo-wiring ─► F toolchain ─► G docs
```

C and D run in parallel; inside D the four providers run in parallel. Everything else is
sequential at the phase level.

## How each task runs

1. A subagent (sonnet) gets one task id, the spec sections it needs, and the file list it
   owns. No two running tasks own the same file.
2. Tests first: the subagent writes the failing tests, runs them, and keeps the red
   output for its report.
3. It implements until the task's **Verify** commands pass, and reports the measured
   output (test summary, coverage percentage, lint result), not a claim.
4. A separate verifier (haiku) re-runs the Verify commands and diffs the owned file list
   against `git status`. A task is done only when the verifier's numbers match.
5. Nothing is pushed. After verification the main session commits the task's files (see Commits).

Go commands for provider modules run with `GOWORK=off` once a module has its `replace`
line; `pkg/webhook` commands run from the repo root through `go.work`.

## Checkpoints

| After | Gate |
|---|---|
| A | `go test -race -count=1 -cover ./pkg/webhook/...` ≥ 90 %, vet + golangci-lint clean, all old providers still build |
| B | `webhooktest` ≥ 85 %, every broken store fails its listed cases, suite < 2 s |
| C (code) | volcengine unit ≥ 80 %, conformance passes against fake, govulncheck clean, `helm lint` |
| C (real) | maintainer: conformance + acmetest on a Volcengine zone, staging cert for `<name>` + `*.<name>` |
| D (each) | regression + conformance + config-compat green, ≥ 80 %, no old file left |
| D tencent (real) | maintainer: conformance + acmetest on DNSPod |
| E | actionlint, all six modules pass with `GOWORK=off`, five charts lint + template |
| F | all modules pass on Go 1.27.4 / cert-manager v1.21.3 / golangci-lint v2.15.0 |
| G | every drift row closed, SPDX check in CI |

## Risks

| Risk | Mitigation |
|---|---|
| tencent / alidns SDKs cannot be pointed at an httptest server | D-x.a fails fast on this; stop and ask before any workaround |
| Volcengine error codes and page size unknown | Pinned during C3 from docs, confirmed in C-real; tests cover both page sizes |
| release-please cannot update chart files outside the package path | E1 reads the source first; stop and ask if not supported |
| acmetest options changed in cert-manager v1.21.3 | `go vet -tags integration` in F |
| Parallel subagents in one working tree | Disjoint file ownership; `go.work` edited only by A2 and C1 |
| Subagent reports unmeasured numbers | Verifier re-runs every gate |

## Real-environment steps (maintainer, Ask-first)

- C-real: Volcengine sub-account AccessKey (DNS only), test zone without a `*` CNAME,
  run from a server.
- D-tencent-real: DNSPod sub-account key, same zone rules.
- Deploying any image from this repository to a cluster is planned separately.

## Commits

Approved by the maintainer (2026-12-01): one local commit per verified task on
`feat/pkg-webhook`, made by the main session after verification. Never pushed without
the maintainer asking.

Rule (2026-12-01, after the A2 commit picked up A5's half-written `go.mod`): commit only
files whose owning task has finished and been verified, and read `git diff --cached`
before every commit.

Rule (2026-12-03, after a spaceship commit swept in deletions another agent had staged
with `git rm`): commit with an explicit pathspec, `git commit -m ... -- <owned paths>`,
so whatever else is in the index stays out; then check `git show --stat HEAD`.

## Release (decided 2026-12-03)

- alidns, namesilo, spaceship, tencent ship as **v1.1.0** (rewrite, config-compatible);
  volcengine ships as **v0.1.0**. Charts follow the same versions.
- The repository only allows squash merges, so the PR body carries a
  `BEGIN_COMMIT_OVERRIDE` … `END_COMMIT_OVERRIDE` block listing one conventional commit
  per package. The four rewrites are listed as `feat(<p>): …` so release-please bumps
  1.0.0 → 1.1.0; volcengine as `feat(volcengine): …` (0.0.0 → 0.1.0). No sticky
  `release-as` in the config.
- Pushing, opening the PR, merging, and merging the release PR each need the maintainer's
  go-ahead. Timing (before or after the tencent / volcengine real-API runs) is still open.
- Update (2026-12-03): rebase merging is now enabled. Multi-package PRs are rebase-merged,
  so release-please reads each conventional commit and no `BEGIN_COMMIT_OVERRIDE` is
  needed; the four rewrites still need `feat(<p>)` commits to reach v1.1.0 (their
  existing commits are `fix(<p>)`), so add one `feat(<p>)` commit per provider or a
  `Release-As: 1.1.0` footer before merging.
- Update (2026-12-03): the four rewrite commits were reworded from `fix(<p>)` to
  `feat(<p>)` before any push (backup branch `backup/pre-feat-reword`, tree identical),
  so release-please computes 1.0.0 → 1.1.0 for alidns, namesilo, spaceship, tencent with
  no extra commits or `Release-As`. Delivery: fast-forward push of `feat/pkg-webhook` to
  `main` (maintainer's choice, no PR), after the maintainer confirms.
- Update (2026-12-03, after push cb99f7e): release-please treats manifest `0.0.0` as
  unreleased and proposes volcengine **v1.0.0**; the maintainer accepted v1.0.0. The
  other four are v1.1.0 as planned.
