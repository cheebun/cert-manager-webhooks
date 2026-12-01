# Capability Map: Shared TXT Contract, Volcengine Provider, Provider Fixes

Status: approved (2026-11-26)

## Goal

Give every DNS-01 provider in this repository one tested implementation of the
cert-manager webhook contract, add a Volcengine provider on top of it, and fix the
four existing providers that overwrite or delete TXT values they do not own.

The contract every provider must satisfy:

- `Present` only adds. Other TXT values on the same name are left untouched.
- `CleanUp` deletes only the record whose value equals the challenge key.
- Both are idempotent: repeating either call is a no-op that returns `nil`.

## Modules

| Module id | Responsibility | Depends on |
|---|---|---|
| `txt-contract` | `pkg/webhook`: `TXTStore` interface, `EnsurePresent` / `EnsureAbsent`, record-name helpers, retry and per-call timeout, Secret loading | — |
| `conformance-suite` | `pkg/webhook/webhooktest`: behavioural tests every `TXTStore` must pass, plus an in-memory store | `txt-contract` |
| `volcengine-provider` | `webhooks/volcengine`: store, solver, `main`, image, Helm chart; real `acmetest` and staging issuance on a Volcengine-hosted zone | `conformance-suite` |
| `legacy-provider-fixes` | Rewrite namesilo, tencent, alidns and spaceship on `pkg/webhook` (volcengine layout), config-compatible; every known defect gets a failing regression test first | `conformance-suite` |
| `repo-wiring` | CI matrix, release-please, `go.work`, root README provider table | `volcengine-provider` |
| `toolchain-upgrade` | Every module to the then-current Go, cert-manager and golangci-lint releases (verified at the time) | `legacy-provider-fixes`, `repo-wiring` |
| `docs-alignment` | `AGENTS.md` matches the real layout; consistent SPDX headers | `toolchain-upgrade` |

Build order:

```
txt-contract → conformance-suite → (volcengine-provider ∥ legacy-provider-fixes) → repo-wiring → toolchain-upgrade → docs-alignment
```

## Conventions

- Specs live in `docs/spec/`, one per module: `docs/spec/SPEC-<module-id>.md`.
- Module ids are fixed. Do not rename them.
- Repository license is MIT (new files: `// SPDX-License-Identifier: MIT`).
- Providers import `pkg/webhook` through `replace ... => ../../pkg/webhook`; no library tags.
- `legacy-provider-fixes` is one spec; its plan splits into one task per provider.
- Real-environment acceptance for Volcengine uses a sub-account AccessKey limited to DNS
  permissions, stored by the maintainer as a Kubernetes Secret. It is never committed.
