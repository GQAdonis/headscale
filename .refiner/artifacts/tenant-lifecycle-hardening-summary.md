# tenant-lifecycle-hardening: per-change constraint validation summary

- Gate: `/refine-validate` (KBD debt D-05), read-only
- Date: 2026-11-14
- HEAD: `287b9c6ab805443482d9223644bdda77dfb5ce9d`, base `7f83cd05`, 15 commits

| Change | Verdict | Warnings | Log |
|---|---|---|---|
| harden-operator-correctness | PASS | none | `.refiner/artifacts/harden-operator-correctness/refinement_log.md` |
| extend-tenant-lifecycle-api | PASS | `generated-separate-commit` | `.refiner/artifacts/extend-tenant-lifecycle-api/refinement_log.md` |
| release-tenant-resources | PASS | `generated-separate-commit` | `.refiner/artifacts/release-tenant-resources/refinement_log.md` |
| tenant-suspend-resume | PASS | `generated-separate-commit` | `.refiner/artifacts/tenant-suspend-resume/refinement_log.md` |
| per-tenant-headscale-version | PASS | none | `.refiner/artifacts/per-tenant-headscale-version/refinement_log.md` |
| lifecycle-acceptance | PASS | none | `.refiner/artifacts/lifecycle-acceptance/refinement_log.md` |
| lifecycle-operator-docs | PASS | `commit-message-style` | `.refiner/artifacts/lifecycle-operator-docs/refinement_log.md` |

## Blocking failures

None. Root module, `hscontrol/`, `cmd/`, root `go.mod`/`go.sum`, `gen/`, `nix/`, `integration/` and `.claude/agents/` are untouched by the phase; controlplane imports only `gen/client/v1` from core; deploy/ carries no Secret data; no hardcoded secrets.

## Recurring violations

- `generated-separate-commit` (warning), 3 changes: controller-gen output (CRD, deepcopy, RBAC role.yaml) is committed together with its callers in 9704b9c4, 67c58371, 52097199, e4f71cb6 and c3b08909. The output itself is current: a scratch `make generate manifests` re-run reproduces the CRD and RBAC files byte-for-byte.
- `commit-message-style` (warning), 1 commit: 77505a3a `docs: ...` trips the literal banned-prefix grep (arguably a valid `docs/` package prefix; 45 such subjects on main).

## Observations (not constraint failures)

- `zz_generated.deepcopy.go` regenerates with an unaliased `runtime` import; the aliased form predates the phase (present at 7f83cd05). Check CI `make verify-generated` with the pinned controller-gen.
- Packet has no final `go vet` log (`2-cp-vet.log` failed at 5628c1f6, fixed by a2b73647); vet was re-run at HEAD here and passes. Lint/race/postgres final logs predate the a2b73647 commit by minutes (working tree); 056376c5 and 287b9c6a change no Go.
- Root `go test` initially failed on environment limits only (socket path length, 600s timeout); rerun passed.
- lifecycle-operator-docs: OpenSpec dir untracked, task 7.2 open, 2 `PENDING-BOUNDARY` markers remain at HEAD (limitations.md:84, troubleshooting.md:192); uncommitted tenants.md edit in the working tree.
