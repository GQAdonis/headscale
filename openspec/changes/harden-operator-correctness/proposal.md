# Proposal: harden-operator-correctness

## Why

The previous phase closed with 21 final-review WARNINGs open (W-01..W-21) and several logged debts (D-01..D-04) in `debt-inventory.md`. Some are correctness defects: an unbounded Postgres lock wait, concurrent `REVOKE … FROM PUBLIC` failing with XX000, Gateway API discovered only once at start, route drift caused by server defaulting, and an admin key that can be minted but never tracked. Others are missing regression tests and CI wiring. Lifecycle work (delete, suspend, upgrade) builds on this code, and the purge in `release-tenant-resources` reuses the provisioner locking. So this change goes first (goal G-04).

## What Changes

- **cmd/controller (1.1):**
  - W-02: the manager cache is scoped for Secrets and ConfigMaps.
  - W-03: `/verify` runs outside the leader-election group, and readiness covers it.
  - W-04: `--api-key-expiration` must be greater than zero.
  - W-06: a minted admin key whose Secret write fails is recovered.
  - W-07: the AdminKeyReady message is stable after a replacement.
  - W-09: server-defaulted HTTPRoute fields are not treated as drift.
  - D-02: Gateway API CRDs installed after operator start are discovered without a restart.
- **pgprovision (1.2):**
  - W-13: the lock wait is bounded with `SET lock_timeout`.
  - W-15: explicit cross-tenant CONNECT grants are revoked.
  - W-16: rollback runs on a detached, bounded context.
  - D-01: `REVOKE … FROM PUBLIC` is serialized under the advisory lock, with a bounded retry on XX000.
- **verify/hsconfig/workload/deploy (1.3):**
  - W-12: the ServiceMonitor relabel rule drops only targets with an empty tenant label.
  - W-17: fan-out call accounting is accurate.
  - W-19: the DERP-map check tells a missing `derp.urls` apart from an empty one.
  - W-20: the base domain must be canonical.
  - W-21: NetworkPolicy peers with empty labels are rejected.
- **Regression tests (1.4):** W-01, W-08, W-10/W-14 and W-18.
- **Tooling (1.5):**
  - `.github/workflows/controlplane.yml` (D-03);
  - `verify-generated` also catches untracked output (W-05);
  - the README runbook maps hyphens to underscores (W-11);
  - a D-04 decision note: the operator is built only by its Dockerfile.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `tenant-database`: bounded lock wait, CONNECT-grant reconciliation, serialized PUBLIC revoke.
- `tenant-routing`: late Gateway API discovery; server-defaulted route fields are not drift.
- `shared-derp`: fan-out call accounting.
- `tenant-instance`: `--api-key-expiration > 0`; admin-key write-failure recovery.

## Impact

- Code: `controlplane/cmd/operator`, `internal/{controller,pgprovision,verify,hsconfig,workload,podexec}`, `controlplane/Makefile`, `deploy/components/monitoring`, `deploy/base/README.md`, `.github/workflows/controlplane.yml`.
- **No headscale core change.** The root `go.mod` and `hscontrol/` are untouched.
- The new workflow file is kept out of upstream PRs (operator decision 6).
- Scenarios owned: DB-1 (task 1.3), DB-2 (task 1.1), DB-3 (task 1.5).
- Depends on: nothing.
- Enables: `extend-tenant-lifecycle-api`, and the `Drop` locking in `release-tenant-resources`.
