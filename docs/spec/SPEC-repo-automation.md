# Spec Delta: repo-automation

Status: approved (2026-12-03)
Extends: [`repo-wiring`](SPEC-repo-wiring.md) (module id `repo-wiring`; the map is unchanged)

## Objective

Keep the repository current and safe without manual work: dependencies and GitHub Actions
update themselves through reviewed PRs, new vulnerabilities are found even when nobody
commits, and releases no longer depend on a hand-written `BEGIN_COMMIT_OVERRIDE`.

Why now: `toolchain-upgrade` had to clear 5–15 reachable vulnerabilities per module that
had piled up since August, and every action major was bumped by hand.

## Current Behavior

- No Dependabot or Renovate; Go modules and actions are upgraded by hand.
- govulncheck runs only on push and PR.
- Actions are referenced by tag (`actions/checkout@v7`, …). The release workflow holds
  `contents: write` and `packages: write`, so a moved tag would run with those rights.
- The repository allows squash merges only; a multi-package PR needs a manual
  `BEGIN_COMMIT_OVERRIDE` block for release-please (see plan.md, Release).
- commitlint checks each commit message in a PR, but not the PR title, which becomes the
  commit message on squash.

## New Behavior

1. **`.github/dependabot.yml`**
   - `gomod` with `directories: ["/pkg/webhook", "/webhooks/*"]` (globbing is supported by
     `directories`, per docs.github.com dependabot-options-reference, checked 2026-12-03),
     `schedule.interval: daily`, `cooldown.default-days: 0` (maintainer's choice, mirrors
     `minimum_release_age = "0s"` in their mise setup; safe here because nothing
     auto-merges, so review is the gate). Security updates ignore schedule and cooldown.
   - `ignore` `k8s.io/*` for `version-update:semver-minor` and `semver-major`: k8s.io moves
     only when cert-manager's own requirement moves it.
   - `groups`: one group for `k8s.io/*` + `github.com/cert-manager/*` patch updates, one for
     each cloud SDK family, one for the rest; security updates stay ungrouped.
   - `github-actions` with `directory: "/"`, daily, `cooldown.default-days: 0`, one group
     for all actions.
   - Commit messages use Conventional Commits: prefix `chore(deps)` for gomod,
     `ci(deps)` for actions, so commitlint passes and release-please ignores them for
     version bumps (`chore`/`ci` do not bump).
2. **Weekly govulncheck** — new workflow `.github/workflows/vulncheck.yml`, `on: schedule`
   (weekly) and `workflow_dispatch`, matrix over the six modules, `GOWORK=off`,
   `golang.org/x/vuln/cmd/govulncheck@v1.10.0`, fails on any finding. Read-only
   permissions.
3. **PR title check** — new workflow `.github/workflows/pr-title.yml` using
   `amannn/action-semantic-pull-request` v6.1.4 (released 2026-11-24), on
   `pull_request` types `opened, edited, synchronize, reopened`, `permissions:
   pull-requests: read` only, no checkout of PR code. Not `pull_request_target`: GitHub
   blocks it by default in public repositories since 2026-12-02
   (github.blog/changelog/2026-11-02-pull_request_target-blocked-by-default-december-2),
   and the action's README recommends `pull_request` when no write features are used. A PR
   could edit this workflow to skip the check; accepted because the check is advisory and
   every PR is reviewed. Allowed scopes: `webhook`, `alidns`,
   `namesilo`, `spaceship`, `tencent`, `volcengine`, `repo`, `deps`.
4. **Actions pinned by commit SHA** — every `uses:` in every workflow becomes
   `owner/repo@<40-hex sha> # vX.Y.Z`, resolved from the tag at implementation time with
   `gh api`. Dependabot keeps SHA and comment current. Top-level `permissions:` in every
   workflow is the minimum the jobs need (`contents: read` unless a job writes).
5. **Merge methods** — done 2026-12-03 by the main session at the maintainer's request
   (`allow_rebase_merge: true`, squash on, merge commits off). Repository setting `allow_rebase_merge: true` (squash stays
   enabled, merge commits stay off). Multi-package PRs are rebase-merged so each
   conventional commit reaches `main` and release-please sees it; single-purpose PRs may
   still squash, guarded by the PR title check. Changed by the main session with
   `gh api -X PATCH repos/cheebun/cert-manager-webhooks -F allow_rebase_merge=true` after
   the maintainer's approval, and recorded in `docs/remote-repo-setup.md`.

## Success Criteria

1. `actionlint .github/workflows/*.yml` is clean.
2. `dependabot.yml` validates against the published schema
   (`https://json.schemastore.org/dependabot-2.0.json`).
3. `git grep -nE 'uses: [^ ]+@v[0-9]' .github/workflows` returns nothing; every `uses:`
   line has a 40-hex SHA followed by `# v…`, and each SHA equals the tag's commit
   (checked with `gh api repos/<owner>/<repo>/commits/<tag> --jq .sha`).
4. Every workflow has an explicit top-level `permissions:` block.
5. `vulncheck.yml` and `pr-title.yml` exist with the triggers and permissions above.
6. After the setting change, `gh api repos/cheebun/cert-manager-webhooks --jq
   .allow_rebase_merge` returns `true`, and `docs/remote-repo-setup.md` says so.
7. Must NOT change: job ids, build/lint/release behaviour, action versions (only the
   reference form changes).

## Boundaries (deltas)

- **Ask first:** the repository setting change (item 5); enabling auto-merge for
  Dependabot PRs (not part of this delta).
- **Never:** `pull_request_target` workflows; secrets in the PR-title or vulncheck
  workflows.

## Out of Scope (Deferred)

- Auto-merging Dependabot PRs: wait until a few weekly rounds have gone through review.
- Scheduled real-API integration runs with environment secrets: after the manual
  tencent / volcengine runs pass.
- Auto-merging release-please PRs: a human checks version and changelog.
