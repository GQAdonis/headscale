# Tasks: release-tenant-resources

Model assignments: see `.kbd-orchestrator/phases/tenant-lifecycle-hardening/plan.md` → Task model assignments, rows `tenant-lifecycle-hardening | release-tenant-resources | <task id>`. Every task is owned by controlplane-engineer. Acceptance criteria are in design.md → Task ownership and acceptance.

## 3. Release tenant resources on delete

- [x] 3.1 IPAM `Release`. Owner: controlplane-engineer
  - It is a CAS write on the ledger ConfigMap that moves the tenant's `/22` and `/64` *together* into a quarantine record `{prefixes, releasedAt}`.
  - `choose` treats quarantined prefixes as used until `releasedAt + quarantine`, using an injectable clock.
  - It is idempotent: releasing an absent tenant is a no-op, and releasing twice yields one record.
  - Unit tests: with quarantine 0, the lowest-free-slot rule reuses the released slot (this proves the test can detect reuse); with quarantine > 0, it is not reused; after expiry, it is reused; concurrent `Release` and `Allocate` with injected resourceVersion conflicts.
- [x] 3.2 pgprovision `Drop(name, ownerUID)`. Owner: controlplane-engineer
  - It runs under the same advisory lock with a bounded `lock_timeout`.
  - It never drops a database or role whose ownership stamp does not carry this Tenant's UID (`ownership.go`): foreign-stamped or unstamped objects are **not owned**. `Drop` returns "skipped: not owned" for them, not an error, so the purge continues. `PurgeFailed` is reserved for errors on objects the Tenant does own. Example: a Tenant over a pre-existing foreign `hs_<name>` (SEC-7's `sec7f`, `DatabaseRefused`) deletes cleanly and leaves the foreign database and role untouched.
  - Order: terminate sessions, `DROP DATABASE`, then `DROP ROLE`.
  - It is idempotent when the objects are already absent.
  - Tests: a foreign or missing UID stamp is skipped, the objects survive, and the call reports skipped rather than an error; absent objects make it a no-op; a session is terminated; a lock timeout is surfaced as an error.
- [x] 3.3 Controller delete flow. Owner: controlplane-engineer
  - **Quiesce** (immediately on DeletionTimestamp): scale the Deployment to 0; delete the HTTPRoute; set `Deleting=True/GracePeriod` and `status.purgeAfter = deletionTimestamp + grace`; requeue at `purgeAfter`.
  - **Purge** (`now ≥ purgeAfter`), steps in strict order: 1. drop the DB and role; 2. delete namespace `tenant-<name>` and wait until it is gone; 3. release the prefixes into quarantine; 4. remove the finalizer.
  - **Skipped objects:** a database or role skipped as not owned is recorded in the Tenant event and status message, and the purge proceeds.
  - **Failure:** an error on an owned object at any step sets `Deleting=False/PurgeFailed`, keeps the finalizer and retries with backoff. Prefixes are never released before steps 1 and 2 are confirmed.
  - **Restart safety:** every step is idempotent, so a restart or a leader change resumes from the first unfinished step.
  - **RBAC:** add `namespaces delete`.
  - **Admission:** extend `tenant-namespace-identity` to the `DELETE` operation (using `oldObject`), so the operator can delete only namespaces named `tenant-*` that carry the tenant label. The policy keeps `failurePolicy: Fail`, and its binding matches the operator ServiceAccount for namespace DELETE.
  - envtest covers: quiesce; grace expiry with a fake clock; failure injection at each purge step; two concurrent reconcilers producing exactly one quarantine record.
- [x] 3.4 `/verify` eligibility. Owner: controlplane-engineer
  - The fan-out skips any Tenant with a non-zero `metadata.deletionTimestamp` or with `spec.suspend: true`, read from the informer cache. It keys off these fields directly, not off status conditions, so the deny does not wait for a status write.
  - Each skip records `controlplane_verify_decisions_total{decision="deny",reason="tenant_deleting"|"tenant_suspended"}` when the key belongs only to skipped tenants.
  - A node key registered only in a skipped tenant is therefore denied.
  - Unit tests cover deleting, suspended and normal tenants.
