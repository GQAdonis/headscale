# Proposal: release-tenant-resources

## Why

Deletion is blocked by design: `reconcileDelete` only reports `DeletionNotSupported`, and the finalizer is never removed. A deleted tenant therefore leaks its namespace, PVC, Secrets, Postgres database and role, and both of its address prefixes, indefinitely (G-01, V-1). Operator decisions 2 and 3 (2026-11-14) set the retention rule:
- the tenant is quiesced at once;
- its data is kept for a grace period;
- then everything is purged, and the IPv4 `/22` and IPv6 `/64` are quarantined before they can be reused.

The purge is destructive and cannot be undone. It must never partly release (V-R1), and it must never release twice under leader change (V-R2).

## What Changes

- **IPAM (3.1):** `Release` moves a tenant's `/22` and `/64` together into a quarantine record `{prefixes, releasedAt}` in the ledger ConfigMap. The write is CAS and idempotent. Allocation treats a quarantined prefix as used until `releasedAt + --prefix-quarantine`.
- **Postgres (3.2):** `Drop(name, ownerUID)` runs under the provisioning advisory lock with a bounded wait.
  - It terminates sessions, drops the database, then drops the role.
  - It drops only objects whose ownership stamp carries this Tenant's UID. Any other object is reported as "skipped: not owned".
- **Controller (3.3):**
  - **Quiesce:** on `deletionTimestamp`, scale to 0, delete the HTTPRoute, set `Deleting=True/GracePeriod` and `status.purgeAfter`.
  - **Purge:** once `purgeAfter` has passed, run in strict order: DB and role drop; namespace delete and wait; prefix release into quarantine; finalizer removal.
  - **Failure:** a failure on an owned object sets `Deleting=False/PurgeFailed` and keeps the finalizer.
  - **RBAC and admission:** the operator gets `namespaces delete`, confined by extending admission policy `tenant-namespace-identity` to DELETE.
- **`/verify` (3.4):** Tenants with a non-zero `deletionTimestamp` or `spec.suspend: true` are skipped in the fan-out, with deny reasons `tenant_deleting` / `tenant_suspended`.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `tenant-model`: MODIFIED "Deletion is blocked". Deletion now means a grace period, then a purge, then finalizer removal. This reverses the old requirement.
- `tenant-database`: ADDED "Tenant database teardown".
- `tenant-routing`: MODIFIED "Per-tenant route". The route is removed when deletion starts.
- `shared-derp`: MODIFIED "Fan-out decision". It excludes Deleting and Suspended tenants (deny).

## Impact

- Code: `controlplane/internal/{ipam,pgprovision,controller,verify}`, `deploy/base/rbac`, `deploy/base/admission`.
- **Destructive operations.** The operator gains namespace DELETE, confined by a `failurePolicy: Fail` admission policy, and runs DROP as the Postgres admin. Both are covered by the threat model (6.1) and the security review (6.3).
- **Pool size.** Quarantine shrinks the effective pool by the number of tenants deleted in the last `--prefix-quarantine` window.
- **No headscale core change.**
- Depends on: `extend-tenant-lifecycle-api`, plus the locking from `harden-operator-correctness` 1.2.
- Enables: `tenant-suspend-resume` (shares the 3.4 eligibility filter) and `lifecycle-acceptance`.
- Scenarios owned: LC-1, LC-2, LC-6, LC-7 and SEC-9 (task 3.3); LC-3 (task 3.1).
