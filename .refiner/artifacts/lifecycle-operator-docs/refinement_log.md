# Refinement log: lifecycle-operator-docs

- Gate: `/refine-validate` (KBD debt D-05, per-change constraint validation), read-only
- Date: 2026-11-14
- Phase: tenant-lifecycle-hardening, branch `tlh/tenant-lifecycle-hardening`
- HEAD: `287b9c6ab805443482d9223644bdda77dfb5ce9d` (phase base `7f83cd05`)
- Constraints: `.kbd-orchestrator/constraints.md` (diff-scoped checks run against the phase base 7f83cd05 rather than `main`)

## Commits

| Commit | Subject | Role |
|---|---|---|
| `77505a3a` | docs: document tenant delete, suspend, upgrade and lifecycle flags | primary |
| `c3b08909` | controlplane: close lifecycle security review findings | shared (tenants.md, troubleshooting.md) |
| `610f05c7` | controlplane: reset session role before dropping a purged role's grants | shared (install.md, tenants.md, troubleshooting.md) |

## Blocking constraints

| Constraint | Severity | Result | Evidence | Notes |
|---|---|---|---|---|
| `build-passes` | blocking | PASS | `.kbd-orchestrator/phases/tenant-lifecycle-hardening/evidence/20261114T151200Z/packet/1-root.status` (build=0), `1-root-build.log` empty | Root module untouched by the phase (`git diff --name-only 7f83cd05..HEAD -- hscontrol cmd go.mod go.sum` empty), so the result holds at HEAD |
| `tests-pass` | blocking | PASS | `.kbd-orchestrator/phases/tenant-lifecycle-hardening/evidence/20261114T151200Z/packet/1-root-test.rerun.log` | First run (`1-root-test.log`) failed on environment only: macOS unix-socket path length (cmd/headscale/cli) and the 600s default timeout (servertest, 1958s). Re-run with TMPDIR=/tmp/tlh, -timeout 40m: both ok. Root code unchanged in phase |
| `migrations-append-only` | blocking | N/A | `git diff 7f83cd05..HEAD -- hscontrol/db/` empty | No migrations touched |
| `migration-id-format` | blocking | N/A | `git diff 7f83cd05..HEAD -- hscontrol/db/` empty | No migrations touched |
| `no-new-automigrate-in-migrations` | blocking | N/A | `git diff 7f83cd05..HEAD -- hscontrol/db/` empty | No migrations touched |
| `no-disabling-foreign-keys` | blocking | N/A | `git diff 7f83cd05..HEAD -- hscontrol/db/` empty | No migrations touched |
| `multi-statement-migrations-transactional` | blocking | N/A | `git diff 7f83cd05..HEAD -- hscontrol/db/` empty | No migrations touched |
| `no-edits-to-gen` | blocking | PASS | `git diff --name-only 7f83cd05..HEAD -- gen/` empty |  |
| `controlplane-build-passes` | blocking | N/A |  | No Go code touched by this change |
| `controlplane-tests-pass` | blocking | N/A |  | No Go code touched by this change |
| `deploy-renders` | blocking | N/A |  | No deploy/ files touched (tree-wide render still PASS) |
| `no-credentials-in-deploy` | blocking | N/A |  | No deploy/ files touched (tree-wide grep empty) |
| `controlplane-isolated-from-core` | blocking | N/A | Import grep empty (only `gen/client/v1`, 2 imports); `git diff --name-only 7f83cd05..HEAD -- hscontrol cmd go.mod go.sum` empty | No Go code; core paths untouched |
| `no-asstruct-in-api` | blocking | N/A | `grep -rn AsStruct hscontrol/api --include='*.go'` = 0 hits | hscontrol/api untouched |
| `tags-as-identity` | blocking | N/A | `git diff 7f83cd05..HEAD -- '*.go' \| grep '^+' \| grep 'UserID().Valid()'` empty |  |
| `no-new-claude-agents` | blocking | PASS | `git diff --name-only --diff-filter=A 7f83cd05..HEAD -- .claude/agents/` empty |  |
| `vendorhash-updated` | blocking | N/A | Root go.mod/go.sum unchanged | flake.nix/flakehashes.json do not cover the controlplane module |
| `version-pins-agree` | blocking | N/A | Root go.mod unchanged | Only required when go.mod changes |
| `no-hardcoded-secrets` | blocking | PASS | Constraint grep on `git diff 7f83cd05..HEAD -- '*.go'` empty; broadened grep over all files | Docs added lines contain no hskey-/tskey-shaped strings or password literals (grep on `git diff 7f83cd05..HEAD -- docs`) |
| `nixos-testkit-contract` | blocking | N/A | `git diff 7f83cd05..HEAD -- nix/` empty | Test kit untouched |

## Warning constraints

| Constraint | Severity | Result | Evidence | Notes |
|---|---|---|---|---|
| `lint-clean` | warning | N/A |  | No Go code touched |
| `race-tests` | warning | N/A |  | No Go code touched |
| `tests-for-new-features` | warning | N/A | File-to-test mapping (`git log --name-status`) | Docs-only change |
| `controlplane-lint-clean` | warning | N/A |  | No Go code touched |
| `generated-separate-commit` | warning | N/A | `git show --stat` per commit; controller-gen re-run in scratch export | No generated output |
| `controlplane-race-tests` | warning | N/A |  | No Go code touched |
| `integration-skip-first` | warning | N/A | `git diff 7f83cd05..HEAD -- integration/` empty |  |
| `zerolog-reassign` | warning | N/A | No `zerolog` in added lines | controlplane uses logr |
| `no-verify-only-on-wip` | warning | PASS | Branch `tlh/tenant-lifecycle-hardening`, not main | Cannot be proven from history; no commits on main |
| `nodestore-hot-path` | warning | N/A | hscontrol/state, hscontrol/mapper untouched |  |
| `commit-message-style` | warning | WARN | `git log --format=%s 7f83cd05..HEAD` | 77505a3a subject `docs: document tenant delete, ...` matches the constraint's banned-prefix grep `^(feat\|fix\|chore\|docs\|...)`. Mitigation: `docs` is also the touched top-level directory, and 45 of 5129 subjects on main use `docs:`, so it is arguably a valid package prefix; recorded as a warning per the literal check |

## Notes

- `openspec/changes/lifecycle-operator-docs/` is untracked (not committed); its tasks.md leaves 7.2 (post-boundary) open.
- Committed HEAD still carries 2 `PENDING-BOUNDARY` markers: docs/multi-tenancy/limitations.md:84 and troubleshooting.md:192 (task 7.2 scope). The working tree has an uncommitted edit to docs/multi-tenancy/tenants.md, not part of HEAD and not validated here.
- mdformat (prek) is not a listed constraint and was not run.

## Verdict

**PASS**: every blocking constraint is PASS or N/A.

Warnings:
- `commit-message-style`: 77505a3a subject `docs: document tenant delete, ...` matches the constraint's banned-prefix grep `^(feat|fix|chore|docs|...)`. Mitigation: `docs` is also the touched top-level directory, and 45 of 5129 subjects on main use `docs:`, so it is arguably a valid package prefix; recorded as a warning per the literal check
