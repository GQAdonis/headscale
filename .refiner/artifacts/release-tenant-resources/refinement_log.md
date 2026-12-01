# Refinement log: release-tenant-resources

- Gate: `/refine-validate` (KBD debt D-05, per-change constraint validation), read-only
- Date: 2026-11-14
- Phase: tenant-lifecycle-hardening, branch `tlh/tenant-lifecycle-hardening`
- HEAD: `287b9c6ab805443482d9223644bdda77dfb5ce9d` (phase base `7f83cd05`)
- Constraints: `.kbd-orchestrator/constraints.md` (diff-scoped checks run against the phase base 7f83cd05 rather than `main`)

## Commits

| Commit | Subject | Role |
|---|---|---|
| `67c58371` | controlplane: delete tenants after a grace period and quarantine their prefixes | primary |
| `52097199` | controlplane: harden tenant purge against threat-model findings | primary (edits this change's design/spec) |
| `8f3bc958` | controlplane: correct stale gateway selector and Deleting comments | shared (Deleting condition comment) |
| `c3b08909` | controlplane: close lifecycle security review findings | shared (delete, ledger, pgprovision, purgeAfter CRD doc) |
| `610f05c7` | controlplane: reset session role before dropping a purged role's grants | shared (drop.go, delete.go) |
| `a2b73647` | controlplane: fix defects found at the lifecycle boundary run | shared (delete*, drop.go, release_test, delete_rbac_test) |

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
| `controlplane-build-passes` | blocking | PASS | Re-run at HEAD 287b9c6a: `cd controlplane && go build ./... && go vet ./...` exit 0 | Packet `2-cp-vet.log` (at 5628c1f6) shows two vet errors in test files, fixed by a2b73647; packet has no final vet log, so this re-run is the evidence |
| `controlplane-tests-pass` | blocking | PASS | `.kbd-orchestrator/phases/tenant-lifecycle-hardening/evidence/20261114T151200Z/packet/2-cp-test.final3.log` + `2-cp.final3.status` (cp-test=0, written after 287b9c6a, `git-head.final.txt`=287b9c6a); `2-cp-postgres.log` (ok, 85.8s); `.kbd-orchestrator/phases/tenant-lifecycle-hardening/evidence/20261114T204003Z/e2e.json` 36/36 PASS at 287b9c6a | Postgres log mtime 09:42 CST precedes the a2b73647 commit (09:51), which edited pgprovision; it ran on the pre-commit working tree |
| `deploy-renders` | blocking | PASS | Re-run: `kustomize build` deploy/base, overlays/dev, dev-monitoring, prod-gateway all OK; `.kbd-orchestrator/phases/tenant-lifecycle-hardening/evidence/20261114T151200Z/packet/3-render.final.status` render=0 |  |
| `no-credentials-in-deploy` | blocking | PASS | `grep -rnE '^\s*(data\|stringData):' deploy/ --include='*.yaml'` empty | Only Secret references (e.g. gateway certificateRefs `tenant-wildcard-tls`) |
| `controlplane-isolated-from-core` | blocking | PASS | Import grep empty (only `gen/client/v1`, 2 imports); `git diff --name-only 7f83cd05..HEAD -- hscontrol cmd go.mod go.sum` empty |  |
| `no-asstruct-in-api` | blocking | N/A | `grep -rn AsStruct hscontrol/api --include='*.go'` = 0 hits | hscontrol/api untouched |
| `tags-as-identity` | blocking | PASS | `git diff 7f83cd05..HEAD -- '*.go' \| grep '^+' \| grep 'UserID().Valid()'` empty |  |
| `no-new-claude-agents` | blocking | PASS | `git diff --name-only --diff-filter=A 7f83cd05..HEAD -- .claude/agents/` empty |  |
| `vendorhash-updated` | blocking | N/A | Root go.mod/go.sum unchanged | flake.nix/flakehashes.json do not cover the controlplane module |
| `version-pins-agree` | blocking | N/A | Root go.mod unchanged | Only required when go.mod changes |
| `no-hardcoded-secrets` | blocking | PASS | Constraint grep on `git diff 7f83cd05..HEAD -- '*.go'` empty; broadened grep over all files | Constraint grep empty. Test passwords come from `GeneratePassword()` at runtime; no literals |
| `nixos-testkit-contract` | blocking | N/A | `git diff 7f83cd05..HEAD -- nix/` empty | Test kit untouched |

## Warning constraints

| Constraint | Severity | Result | Evidence | Notes |
|---|---|---|---|---|
| `lint-clean` | warning | PASS | Root code untouched; controlplane `gofmt -l` on all phase-touched .go files empty (re-run) |  |
| `race-tests` | warning | N/A |  | Root packages untouched |
| `tests-for-new-features` | warning | PASS | File-to-test mapping (`git log --name-status`) | delete.go -> delete_test/delete_envtest_test/delete_rbac_test; delete_hardening.go -> delete_hardening_test; ipam/release.go -> release_test; pgprovision drop.go/login.go -> drop_test/login_test + Postgres integration; eligibility_test, cache_lookup_test; e2e LC-1..LC-9, SEC-10..SEC-13 PASS |
| `controlplane-lint-clean` | warning | PASS | `.kbd-orchestrator/phases/tenant-lifecycle-hardening/evidence/20261114T151200Z/packet/2-cp-lint.final.log` (golangci-lint v2.15.0, 0 issues, gofmt clean) | Ran 09:50 CST on the tree committed as a2b73647; later commits change no Go. golangci-lint not on PATH here, not re-run |
| `generated-separate-commit` | warning | WARN | `git show --stat` per commit; controller-gen re-run in scratch export | 67c58371 commits controller-gen RBAC output (`deploy/base/rbac/role.yaml`, `deploy/base/rbac/tenant-workload/role.yaml`) with the controller markers/callers; 52097199 the same for role.yaml (validatingadmissionpolicies get); c3b08909 regenerated CRD purgeAfter description with code |
| `controlplane-race-tests` | warning | PASS | `.kbd-orchestrator/phases/tenant-lifecycle-hardening/evidence/20261114T151200Z/packet/2-cp-race.final2.log` exit=0 | Same timing note as lint |
| `integration-skip-first` | warning | N/A | `git diff 7f83cd05..HEAD -- integration/` empty |  |
| `zerolog-reassign` | warning | N/A | No `zerolog` in added lines | controlplane uses logr |
| `no-verify-only-on-wip` | warning | PASS | Branch `tlh/tenant-lifecycle-hardening`, not main | Cannot be proven from history; no commits on main |
| `nodestore-hot-path` | warning | N/A | hscontrol/state, hscontrol/mapper untouched |  |
| `commit-message-style` | warning | PASS | `git log --format=%s 7f83cd05..HEAD` | All commits `controlplane: ...` |

## Notes

- Regenerated CRD and RBAC are byte-identical to HEAD (scratch export re-run), so the output is current despite the commit-grouping warning.
- Ledger quarantine and purge proven at boundary: e2e LC-3 free-slot, ledger-after-* evidence files.

## Verdict

**PASS**: every blocking constraint is PASS or N/A.

Warnings:
- `generated-separate-commit`: 67c58371 commits controller-gen RBAC output (`deploy/base/rbac/role.yaml`, `deploy/base/rbac/tenant-workload/role.yaml`) with the controller markers/callers; 52097199 the same for role.yaml (validatingadmissionpolicies get); c3b08909 regenerated CRD purgeAfter description with code
