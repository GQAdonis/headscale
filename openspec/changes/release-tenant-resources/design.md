# Design: release-tenant-resources

## Context

See proposal.md. Current state:
- The finalizer `tenancy.know-me.tools/deletion-guard` holds every Tenant.
- `reconcileDelete` (`internal/controller/tenant_controller.go`) reports `DeletionNotSupported`.
- **IPAM:** each tenant owns one `Allocation` in the ledger ConfigMap holding an IPv4 `/22` and an IPv6 `/64`. Writes use optimistic concurrency.
- **Postgres:** `pgprovision` stamps the database and role with `COMMENT` carrying the Tenant UID (`ownership.go`), and takes an advisory lock for provisioning. Change 1 bounds that lock wait.
- **Namespace contents:** all tenant objects live in `tenant-<name>`.
- **`/verify`:** it fans out to every Ready tenant.

## Goals / Non-Goals

**Goals:**
- Delete quiesces at once.
- Data survives the grace period.
- The purge releases everything exactly once, in an order where a failure never frees a prefix while the tenant's data or namespace still exists.
- Objects the Tenant does not own are never dropped.
- Relay admission is denied from the moment of delete.

**Non-Goals:**
- Backup or archive before the drop.
- Immediate purge.
- Cancelling a delete: a Kubernetes deletion cannot be undone.
- Tearing down established DERP sessions (accepted risk A4).

## Decisions

1. **Two phases, keyed off `deletionTimestamp`.**
   - **Quiesce** runs on the first reconcile after the deletion timestamp. It scales the Deployment to 0, deletes the HTTPRoute, sets `Deleting=True/GracePeriod`, records `purgeAfter` in the Tenant annotation `tenancy.know-me.tools/purge-after` (mirrored to `status.purgeAfter`), and requeues at `purgeAfter`.
   - **Purge** starts once `now ≥ purgeAfter`, measured by an injectable clock.
   - **`purgeAfter` is never earlier than `deletionTimestamp + grace`** (threat-model L5; amended 2026-11-14, superseding "set once"). At the first quiesce it is `max(deletionTimestamp, quiesce time) + grace`, so a Tenant deleted under the old operator still gets a full grace period after upgrade. A `purge-after` annotation present before the operator recorded `status.purgeAfter` (for example, one copied from an old manifest) is ignored and overwritten. Afterwards, every reconcile takes `max(deletionTimestamp + grace, recorded value, annotation)`: an annotation can extend the grace period but never shorten it, and an unparseable annotation is overwritten. A longer `--deletion-grace-period` therefore extends deletions already in grace; a shorter one never shortens them.
   - **During the grace period, the namespace, PVC, Secrets, database and role are untouched.** The only exceptions are the replica count and the HTTPRoute.
2. **Purge order: DB/role drop → namespace delete and wait → prefix release into quarantine → finalizer removal.** Each step is idempotent and checked against observed state before the next step starts.
   - **Step 1: DB and role.** It runs first because it needs no namespace object, and a failure there must leave everything else in place, including the prefixes.
   - **Step 2: namespace.** Deleting the namespace cascades to the PVC, Secrets, Deployment and NetworkPolicies. The operator waits until a GET returns NotFound, not merely `Terminating`.
   - **Step 3: prefixes.** They are released only after steps 1 and 2 are confirmed. A recycled prefix can never coexist with the previous owner's data or running pods.
   - **Step 4: finalizer.** It is removed last. Until then, the Tenant object is the durable record that a purge is still owed.

   The reason is `Purging` while steps 1–4 run. Rejected order: release the prefixes first. That could hand a `/22` to a new tenant while the old namespace still runs (V-R1).
3. **Ownership guard: "skipped: not owned".**
   - **What counts as owned:** `Drop(name, ownerUID)` drops a database or role only if its ownership stamp carries this Tenant's UID.
   - **What is skipped:** a foreign-stamped or unstamped object yields the result `skipped: not owned`, not an error.
   - **What happens next:** the controller records the skip in a Tenant event and in the `Deleting` condition message, then continues with step 2.
   - **When `PurgeFailed` applies:** only for errors on owned objects.
   - **Why:** a Tenant created over a pre-existing foreign `hs_<name>` (SEC-7's `sec7f`, which reported `DatabaseRefused`) must still delete cleanly, and must leave the foreign database and role untouched.
   - **Within `Drop`:** order is terminate sessions on the owned database, `DROP DATABASE`, then `DROP ROLE`. Absent objects are a no-op.
4. **Locking.** `Drop` takes the same Postgres advisory lock as `Ensure`, once, with the bounded `lock_timeout` from change 1 (W-13). It never nests a second acquisition. A lock timeout is an error on an owned operation, so it yields `PurgeFailed` and a retry.
5. **Failure handling.** An error at any step on an owned object:
   - sets `Deleting=False/PurgeFailed`, with the failing step named in the message;
   - keeps the finalizer;
   - returns an error, so controller-runtime retries with backoff.

   There is no fallback that reports "released". The next attempt restarts from the first unfinished step (decision 6).
6. **Restart and leader safety (LC-7).** Each step checks state before acting:
   - an absent database or role means step 1 is done;
   - a NotFound namespace means step 2 is done;
   - a quarantine record for this tenant, with no live allocation, means step 3 is done.

   `Release` is a CAS write on the ledger ConfigMap. Two reconcilers racing on it produce exactly one quarantine record: the loser re-reads, finds the record, and does nothing. A test hook that disables this guard proves the envtest can detect a duplicate.
7. **Quarantine of both `/22` and `/64`.**
   - **Atomic release:** `Release` removes the tenant's allocation and appends one record `{tenant, prefixes: [/22, /64], releasedAt}` in the same CAS write. The two families are never released separately: a recycled `/64` carries the same stale-peer risk as a recycled `/22`.
   - **Allocation:** `choose` treats a quarantined prefix as used while `now < releasedAt + --prefix-quarantine`. After that, the prefix is reusable under the existing lowest-free-slot rule.
   - **Pruning:** expired records may be pruned on a later ledger write.
   - **Quarantine 0:** the slot is reusable at once. The LC-3 unit control relies on this.
   - **Pool math:** the effective pool shrinks by the number of tenants deleted within the quarantine window. With about 4000 `/22` slots, this is acceptable.
8. **Namespace delete confinement (SEC-9).**
   - **RBAC:** the ClusterRole gains `namespaces: delete`.
   - **Admission policy:** `tenant-namespace-identity` (a ValidatingAdmissionPolicy) is extended to `DELETE`. It evaluates `oldObject` and allows the operator ServiceAccount to delete only namespaces named `tenant-*` that carry the tenant label.
   - **Fail-closed settings:** `failurePolicy: Fail` is kept, and the binding matches the operator ServiceAccount for namespace DELETE.
   - **Why both:** RBAC alone cannot express a name-prefix-and-label rule.
9. **Route removal at deletion start.** The HTTPRoute is deleted during quiesce. The tenant hostname then matches no route, and the Gateway answers 404. The route is never recreated while `deletionTimestamp` is set.
10. **`/verify` keyed off `deletionTimestamp` and `spec.suspend`.**
    - **Eligibility:** the fan-out builds its target list from the informer cache. It skips any Tenant whose `metadata.deletionTimestamp` is non-zero or whose `spec.suspend` is true.
    - **Not keyed off status:** it does not read the `Deleting` or `Suspended` conditions, so the deny does not wait for a status write and survives a failed one.
    - **Admit cache:** cache entries record the admitting tenant, and an entry whose tenant has become ineligible is not honored.
    - **Deny reason:** the reason is `tenant_deleting` or `tenant_suspended` when the decision is deny, no eligible tenant admitted, and the key's last admitting tenant is a skipped tenant. That tenant is held in a bounded attribution record which is never used to admit. Otherwise the existing deny reasons apply.
    - **Rejected:** attributing every deny to any skipped tenant. That would mislabel unknown keys whenever any tenant is deleting.
11. **Precedence.** Once `deletionTimestamp` is set, the delete flow owns the Tenant, and `spec.suspend` is ignored. Change 4 implements the suspend side of this rule.

**Task ordering.** 3.1 and 3.2 are independent primitives, each with unit tests. 3.3 composes them and adds RBAC and admission. 3.4 is independent of 3.3 but shares the eligibility rule with change 4. Threat-model task 6.1 may start once 3.3 is written.

## Task ownership and acceptance

| Task | Role | Accepted when |
|---|---|---|
| 3.1 | controlplane-engineer | tenant-model "Deletion is blocked", scenario "Released prefixes are quarantined" (LC-3). Unit: quarantine 0 reuses the slot; quarantine > 0 does not; after expiry it does; concurrent Release/Allocate under conflicts |
| 3.2 | controlplane-engineer | tenant-database "Tenant database teardown" (all scenarios) |
| 3.3 | controlplane-engineer | tenant-model "Deletion is blocked" (LC-1, LC-2, LC-6, LC-7, SEC-9, not-owned scenarios); tenant-routing MODIFIED "Per-tenant route"; envtest for quiesce, grace expiry, failure at each step, and the two-reconciler single record |
| 3.4 | controlplane-engineer | shared-derp MODIFIED "Fan-out decision" (deleting, suspended and live scenarios); unit tests for each |

There is no core-engineer task. Headscale is scaled to 0 and its database dropped; headscale itself is not changed.

## Risks / Trade-offs

- [DROP runs as the Postgres admin] → The ownership guard, identifier validation (`hs_[a-z0-9_]+`) and quoting all apply. The threat model (6.1) and the security review (6.3) cover it.
- [Namespace delete is a broad verb] → Admission confines it by name prefix and label, with `failurePolicy: Fail`. SEC-9 checks the denial, the allowance and the binding.
- [The grace period exposes data] → Retained data stays in place, readable by cluster admins, for up to `--deletion-grace-period`. This is documented and covered in the threat model.
- [A deleted tenant's DERP sessions persist until reconnect] → Accepted risk A4. New admissions are denied from the moment of delete.
- [Namespace deletion hangs on a stuck finalizer of another controller] → The purge stays at step 2, with `Deleting` reason `Purging` and a message naming the wait. Prefixes are not released.

## Migration Plan

- **Existing Tenants:** they already carry the finalizer. A Tenant that was deleted under the old behavior (stuck with `DeletionNotSupported`) is picked up by the new flow on the first reconcile after upgrade, and its grace period starts at that first quiesce, not at its original `deletionTimestamp`. Such Tenants therefore get a full grace period after the upgrade before anything is purged; the docs tell operators to review them in that window.
- **Rollback:** reverting the operator restores the blocked-deletion behavior. Purges already completed cannot be undone.
