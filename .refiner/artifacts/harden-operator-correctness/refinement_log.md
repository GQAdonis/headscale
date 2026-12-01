# Refinement log: harden-operator-correctness

- Gate: `/refine-validate` (KBD debt D-05, per-change constraint validation), read-only
- Date: 2026-11-14
- Phase: tenant-lifecycle-hardening, branch `tlh/tenant-lifecycle-hardening`
- HEAD: `287b9c6ab805443482d9223644bdda77dfb5ce9d` (phase base `7f83cd05`)
- Constraints: `.kbd-orchestrator/constraints.md` (diff-scoped checks run against the phase base 7f83cd05 rather than `main`)

## Commits

| Commit | Subject | Role |
|---|---|---|
| `2443d0f9` | controlplane: fix final-review warnings and wire module CI | primary |
| `8f3bc958` | controlplane: correct stale gateway selector and Deleting comments | shared (gateway selector comment) |
| `a2b73647` | controlplane: fix defects found at the lifecycle boundary run | shared (route.go, route discovery tests, verify, CI workflow) |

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
| `no-hardcoded-secrets` | blocking | PASS | Constraint grep on `git diff 7f83cd05..HEAD -- '*.go'` empty; broadened grep over all files | No literal credentials. One synthetic canary `const secretOutput = "hskey-api-abcdef123456-SECRETSECRETSECRETSECRET"` in `controlplane/internal/podexec/executor_test.go:25` (2443d0f9) is a redaction-test fixture, not a real key and not matched by the constraint regex. `fakeAdminSecretKey` is a NamespacedName, not a secret value |
| `nixos-testkit-contract` | blocking | N/A | `git diff 7f83cd05..HEAD -- nix/` empty | Test kit untouched |

## Warning constraints

| Constraint | Severity | Result | Evidence | Notes |
|---|---|---|---|---|
| `lint-clean` | warning | PASS | Root code untouched; controlplane `gofmt -l` on all phase-touched .go files empty (re-run) |  |
| `race-tests` | warning | N/A |  | Root packages untouched |
| `tests-for-new-features` | warning | PASS | File-to-test mapping (`git log --name-status`) | New sources have tests: adminkey_orphan.go -> adminkey_recovery_test.go; route_discovery.go -> route_discovery_test.go + route_discovery_envtest_test.go; pgprovision/lock.go -> lock_test.go; podexec executor_test.go, fanout_calls_test.go, stage_transitions_test.go, route_defaulting_test.go added; monitoring render check has a negative-control fixture |
| `controlplane-lint-clean` | warning | PASS | `.kbd-orchestrator/phases/tenant-lifecycle-hardening/evidence/20261114T151200Z/packet/2-cp-lint.final.log` (golangci-lint v2.15.0, 0 issues, gofmt clean) | Ran 09:50 CST on the tree committed as a2b73647; later commits change no Go. golangci-lint not on PATH here, not re-run |
| `generated-separate-commit` | warning | PASS | `git show --stat` per commit; controller-gen re-run in scratch export | No controller-gen output (CRD/RBAC/deepcopy) or gen/ touched; deploy/components/monitoring is hand-written |
| `controlplane-race-tests` | warning | PASS | `.kbd-orchestrator/phases/tenant-lifecycle-hardening/evidence/20261114T151200Z/packet/2-cp-race.final2.log` exit=0 | Same timing note as lint |
| `integration-skip-first` | warning | N/A | `git diff 7f83cd05..HEAD -- integration/` empty |  |
| `zerolog-reassign` | warning | N/A | No `zerolog` in added lines | controlplane uses logr |
| `no-verify-only-on-wip` | warning | PASS | Branch `tlh/tenant-lifecycle-hardening`, not main | Cannot be proven from history; no commits on main |
| `nodestore-hot-path` | warning | N/A | hscontrol/state, hscontrol/mapper untouched |  |
| `commit-message-style` | warning | PASS | `git log --format=%s 7f83cd05..HEAD` | All commits `controlplane: ...` |

## Notes

- controlplane/go.mod: prometheus/client_model moved from indirect to direct (no go.sum change). Not covered by vendorhash/flake.
- Moved CI workflow to .github/workflows/controlplane.yml; actionlint PASS with failing negative control (`4-actionlint.final.status`).

## Verdict

**PASS**: every blocking constraint is PASS or N/A.

Warnings: none.
