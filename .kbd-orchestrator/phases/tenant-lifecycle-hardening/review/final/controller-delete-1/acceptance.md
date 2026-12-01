# Acceptance criteria for slice controller-delete-1 (phase tenant-lifecycle-hardening)

Scope: diff diff --git a/controlplane/internal/controller/delete.go b/controlplane/internal/...; tests are included.
# Spec Delta: tenant-model

## ADDED Requirements

### Requirement: Suspend field
The Tenant SHALL accept an optional boolean `spec.suspend` that defaults to `false`, and its status SHALL expose a `Suspended` condition, with `Ready` reason `Suspended` while the Tenant is suspended.

#### Scenario: Default is not suspended
- **WHEN** a Tenant is applied without `spec.suspend`
- **THEN** the stored object has `spec.suspend: false`

#### Scenario: Suspend accepted
- **WHEN** `kubectl patch tenant alpha --type merge -p '{"spec":{"suspend":true}}'` is run
- **THEN** admission accepts it and the stored Tenant has `spec.suspend: true`

### Requirement: Per-tenant image field
The Tenant SHALL accept an optional `spec.headscaleImage`, and admission MUST reject any value not of the form `<repo>[:tag]@sha256:<64 lowercase hex>`. Status SHALL expose the observed image as `status.headscaleImage`.

#### Scenario: Digest-pinned image accepted
- **WHEN** `spec.headscaleImage` is set to `registry.local/headscale:v1@sha256:` followed by 64 hex characters
- **THEN** admission accepts it

#### Scenario: Tag-only image rejected (LC-5 negative control)
- **WHEN** `spec.headscaleImage` is set to `headscale:tag-without-digest`
- **THEN** admission rejects the request and the stored Tenant is unchanged

#### Scenario: Malformed digest rejected
- **WHEN** `spec.headscaleImage` ends in `@sha256:` followed by fewer than 64 hex characters or by uppercase hex
- **THEN** admission rejects the request

### Requirement: Lifecycle flags
The operator SHALL accept `--deletion-grace-period` (default `168h`, MUST be greater than 0) and `--prefix-quarantine` (default `720h`, MUST be 0 or greater, where 0 disables quarantine). It MUST refuse to start on an invalid value and name the flag.

#### Scenario: Defaults
- **WHEN** the operator starts without either flag
- **THEN** the deletion grace period is `168h` and the prefix quarantine is `720h`

#### Scenario: Zero grace period refused
- **WHEN** the operator is started with `--deletion-grace-period=0s` or a negative value
- **THEN** it exits with an error naming `--deletion-grace-period`

#### Scenario: Negative quarantine refused
- **WHEN** the operator is started with `--prefix-quarantine=-1h`
- **THEN** it exits with an error naming `--prefix-quarantine`

#### Scenario: Zero quarantine accepted
- **WHEN** the operator is started with `--prefix-quarantine=0s`
- **THEN** it starts normally, and released prefixes become reusable immediately
# Spec Delta: tenant-model

## MODIFIED Requirements

### Requirement: Deletion is blocked
The system SHALL hold every Tenant with a finalizer that blocks its removal until its resources are released. On deletion it MUST quiesce the tenant at once and keep its namespace, PVC, Secrets, database and role until `purgeAfter`, never earlier than deletionTimestamp plus `--deletion-grace-period`; an annotation may extend it, never shorten it. It SHALL then purge in this order: database and role, namespace, prefix release into quarantine, finalizer removal.

#### Scenario: Delete requested
- **WHEN** an operator runs `kubectl delete tenant alpha`
- **THEN** during the grace period the Tenant remains with a deletion timestamp and the finalizer, its namespace, database, PVC and Secrets still exist, and its `Deleting` condition is `True` with reason `GracePeriod` instead of `DeletionNotSupported`

#### Scenario: Delete quiesces and holds data (LC-1)
- **WHEN** an operator runs `kubectl delete tenant gamma`
- **THEN** within 60 seconds the Tenant still exists with `Deleting=True` reason `GracePeriod` and `status.purgeAfter` equal to its quiesce time plus the grace period (within 60 seconds of its deletionTimestamp plus the grace period), its Deployment has 0 replicas, and its HTTPRoute is gone
- **AND** database and role `hs_gamma`, namespace `tenant-gamma` and its PVC still exist, and no condition carries reason `DeletionNotSupported`

#### Scenario: Purge after grace releases everything (LC-2)
- **WHEN** `status.purgeAfter` of the deleted Tenant `gamma` has passed
- **THEN** Tenant `gamma` is gone, namespace `tenant-gamma` is gone, `pg_database` and `pg_roles` contain no `hs_gamma`, and the IPAM ledger has no gamma allocation and exactly one quarantine record holding gamma's previous `/22` and `/64` with `releasedAt` set
- **AND** `hs_alpha` and `hs_bravo` still exist, alpha's role still connects to `hs_alpha`, and Tenants `alpha` and `bravo` stay Ready

#### Scenario: Released prefixes are quarantined (LC-3)
- **WHEN** a new Tenant `delta` is created while gamma's prefixes are quarantined, and gamma's `/22` and `/64` are below the lowest slots that are neither allocated nor quarantined
- **THEN** delta's `ipv4Prefix` and `ipv6Prefix` both differ from gamma's and equal those lowest non-quarantined slots
- **AND** with `--prefix-quarantine` of 0, the same release-then-allocate sequence returns gamma's slots, and after `releasedAt` plus a non-zero quarantine has passed the slots are reusable again

#### Scenario: Purge with Postgres unreachable never half-releases (LC-6)
- **WHEN** Tenant `epsilon` is deleted and the operator cannot reach Postgres when `purgeAfter` passes
- **THEN** the Tenant shows `Deleting=False` reason `PurgeFailed`, the finalizer remains, namespace `tenant-epsilon` still exists, and epsilon's allocation is still in the ledger and not quarantined
- **AND** once Postgres is reachable again, the purge completes as in LC-2

#### Scenario: Leader loss mid-purge releases exactly once (LC-7)
- **WHEN** two operator replicas run, Tenant `zeta` is deleted, and the leader is killed after `hs_zeta` is dropped but while namespace `tenant-zeta` still exists or is terminating
- **THEN** the new leader resumes from the first unfinished step, `zeta` is fully purged as in LC-2, and the ledger holds exactly one quarantine record for zeta's prefixes

#### Scenario: Objects not owned are skipped
- **WHEN** a Tenant whose database and role `hs_<name>` were pre-existing and stamped by another owner (SEC-7's `sec7f`) is deleted
- **THEN** the Tenant is removed after the grace period, the skip is recorded as "skipped: not owned" in a Tenant event and the `Deleting` condition message, and the foreign database and role still exist

#### Scenario: Operator namespace deletion is confined (SEC-9)
- **WHEN** `kubectl delete namespace default --dry-run=server --as=system:serviceaccount:controlplane-system:controlplane-operator` is run, and the same for an unlabelled namespace `tenant-fake`
- **THEN** both are refused by admission policy `tenant-namespace-identity`, which has `failurePolicy: Fail` and a binding covering DELETE
- **AND** the same dry-run on the labelled namespace `tenant-alpha` is allowed
# Spec Delta: tenant-database

## MODIFIED Requirements

### Requirement: Connect restricted to the owning role
Each tenant database MUST have `CONNECT` revoked from `PUBLIC`, so that no other tenant's role can connect to it. On every reconcile the system SHALL also revoke `CONNECT` from any explicitly granted role other than the owning role and the admin role.

#### Scenario: Cross-tenant connection denied
- **WHEN** alpha's role tries to connect to database `hs_bravo`
- **THEN** Postgres rejects the connection with a permission error

#### Scenario: Denial is role-specific
- **WHEN** the admin role connects to `hs_bravo`
- **THEN** the connection succeeds

#### Scenario: Explicit cross-tenant grant removed
- **WHEN** `GRANT CONNECT ON DATABASE hs_bravo TO hs_alpha` is executed out of band and Tenant `bravo` is reconciled again
- **THEN** after the reconcile, alpha's role cannot connect to `hs_bravo`, and bravo's own role still can

## ADDED Requirements

### Requirement: Bounded provisioning lock wait
The provisioner MUST bound its wait for the provisioning advisory lock by the reconcile deadline, using a default bound when the reconcile has no deadline. A wait that hits the bound SHALL be reported as an error and retried later, and MUST NOT block indefinitely or be treated as success.

#### Scenario: Lock held by another session
- **WHEN** another session holds the provisioning advisory lock and does not release it while a Tenant is reconciled
- **THEN** the provisioner returns a lock-busy error within the bound, `DatabaseReady` is `False` with a reason naming lock contention, and the reconcile is requeued

#### Scenario: Deadline-free context still bounded
- **WHEN** the provisioner is called with a context that has no deadline while the lock is held elsewhere
- **THEN** it returns the lock-busy error after the default bound instead of waiting indefinitely

### Requirement: Serialized PUBLIC revoke
The system SHALL execute the `REVOKE CONNECT … FROM PUBLIC` step while holding the provisioning advisory lock, and SHALL retry a concurrent-update failure (SQLSTATE XX000) a bounded number of times with a log entry for each retry before reporting an error.

#### Scenario: Concurrent provisioning
- **WHEN** five Tenants are provisioned concurrently against one Postgres server
- **THEN** all five reach `DatabaseReady=True` and no XX000 error is surfaced as a failed condition

#### Scenario: Persistent failure surfaced
- **WHEN** the revoke fails with XX000 on every bounded retry
- **THEN** the provisioner returns an error and `DatabaseReady` is `False`; it never reports success
# Spec Delta: tenant-database

## ADDED Requirements

### Requirement: Tenant database teardown
When a Tenant is purged, the system SHALL terminate the sessions on its database and then drop the database and its role, under the provisioning advisory lock with a bounded wait. It MUST NOT drop a database or role whose ownership stamp lacks this Tenant's UID, and SHALL report such objects as "skipped: not owned" rather than as an error.

#### Scenario: Owned objects dropped
- **WHEN** Tenant `gamma`, whose `hs_gamma` database and role carry gamma's UID stamp, is purged while a session is connected to `hs_gamma`
- **THEN** the session is terminated, and database `hs_gamma` and role `hs_gamma` no longer exist

#### Scenario: Foreign or unstamped objects skipped
- **WHEN** the teardown runs for a Tenant whose `hs_<name>` database or role carries another UID or no stamp
- **THEN** those objects still exist afterwards and the result is "skipped: not owned", not an error

#### Scenario: Already absent
- **WHEN** the teardown runs again after the database and role were already dropped
- **THEN** it succeeds without executing a drop

#### Scenario: Lock timeout surfaced
- **WHEN** the provisioning advisory lock is held elsewhere beyond the bound during teardown
- **THEN** the teardown returns an error, nothing is dropped, and the Tenant's purge reports `PurgeFailed`

#### Scenario: Other tenants unaffected
- **WHEN** Tenant `gamma` is purged
- **THEN** databases and roles `hs_alpha` and `hs_bravo` still exist and alpha's role still connects to `hs_alpha`
# Spec Delta: tenant-routing

## ADDED Requirements

### Requirement: Late Gateway API discovery
The operator SHALL detect Gateway API resources installed after it started, and the route stage SHALL converge once they exist, without an operator restart. Until they exist, the route stage MUST report `RouteReady=False` with reason `GatewayAPIUnavailable`.

#### Scenario: CRDs installed after start (DB-2 oracle)
- **WHEN** the manager starts without the Gateway API CRDs, a Tenant is created, and the CRDs are installed afterwards
- **THEN** the Tenant's route stage converges to `RouteReady=True` without the manager restarting

#### Scenario: Discovery disabled (DB-2 negative control)
- **WHEN** the same sequence runs with re-discovery disabled by the test hook
- **THEN** the route stage stays at `RouteReady=False` with reason `GatewayAPIUnavailable`

### Requirement: Server-defaulted route fields are not drift
The route stage MUST compare only the fields the operator sets, and SHALL treat values that the API server fills in by default as matching. A route that differs from the desired route only in server-defaulted fields MUST NOT be updated.

#### Scenario: Defaulted route left alone
- **WHEN** a Tenant's HTTPRoute holds server-defaulted values in compared fields (for example backendRef `group`, `kind` or `weight`) and the Tenant is reconciled repeatedly
- **THEN** no update is issued to the HTTPRoute and its `resourceVersion` does not change

#### Scenario: Real drift corrected
- **WHEN** the HTTPRoute's hostname is edited out of band
- **THEN** the next reconcile restores hostname `<name>.know-me.tools`
# Spec Delta: tenant-routing

## MODIFIED Requirements

### Requirement: Per-tenant route
For each Tenant the system SHALL create exactly one route in `tenant-<name>` that matches hostname `<name>.know-me.tools` and forwards to that tenant's headscale Service. When the Tenant's deletion starts, the system SHALL delete that route and MUST NOT recreate it while the Tenant has a deletion timestamp.

#### Scenario: Route created
- **WHEN** Tenant `alpha` is reconciled
- **THEN** an HTTPRoute in `tenant-alpha` exists with hostname `alpha.know-me.tools` and a backend of alpha's Service, attached to the shared Gateway

#### Scenario: Route removed at deletion start
- **WHEN** `kubectl delete tenant gamma` is run
- **THEN** within 60 seconds the HTTPRoute in `tenant-gamma` is gone, `https://gamma.know-me.tools/health` no longer answers 200, and namespace `tenant-gamma` still exists during the grace period
# Spec Delta: shared-derp

## MODIFIED Requirements

### Requirement: Bounded and observable fan-out
The fan-out MUST bound concurrent tenant calls, apply a per-tenant timeout and an overall deadline shorter than the derper's verify timeout, and SHALL expose metrics for decisions and fail-closed denials. The per-tenant call metric SHALL count every tenant call dispatched, including calls cancelled because a decision was reached early.

#### Scenario: Slow tenant
- **WHEN** one tenant never answers and no tenant admits
- **THEN** the operator answers deny before the overall deadline

#### Scenario: Early admit still counts every call
- **WHEN** three tenants are called for one request and the first answer is an admit, so the other two calls are cancelled
- **THEN** the tenant-call metric increases by three for that request
# Spec Delta: shared-derp

## MODIFIED Requirements

### Requirement: Fan-out decision
For each request the operator SHALL ask every Ready tenant that is neither deleting (non-zero `metadata.deletionTimestamp`) nor suspended (`spec.suspend: true`) and decide: admit if any of them admits; otherwise deny if any call timed out or failed; deny if all deny; deny if no such tenant exists. Eligibility MUST be read from those fields, not from status conditions.

#### Scenario: Admit plus timeout
- **WHEN** one tenant admits and another times out
- **THEN** the result is admit and outstanding calls are cancelled

#### Scenario: Deny plus timeout
- **WHEN** one tenant denies and another times out
- **THEN** the result is deny and the fail-closed metric increments

#### Scenario: All errors
- **WHEN** every tenant call errors
- **THEN** the result is deny

#### Scenario: All deny
- **WHEN** every tenant explicitly denies
- **THEN** the result is deny

#### Scenario: Unregistered node key
- **WHEN** a node key registered in no tenant connects to the derper while `/verify` is reachable
- **THEN** the derper refuses the client

#### Scenario: Deleting tenant's key denied
- **WHEN** gamma-c1's registered node key was admitted before `kubectl delete tenant gamma`, and the same key is presented after the delete
- **THEN** the derper refuses it, the operator logs `decision=deny reason=tenant_deleting` for that key, and `controlplane_verify_decisions_total{decision="deny",reason="tenant_deleting"}` increases by at least 1
- **AND** in the same window bravo-c1's registered key is admitted

#### Scenario: Suspended tenant's key denied
- **WHEN** alpha-c1's registered node key was admitted and Tenant `alpha` is then patched to `spec.suspend: true`
- **THEN** the same key is refused with `decision=deny reason=tenant_suspended` and that counter increases, while bravo-c1's key is still admitted

#### Scenario: Cached admit not honored after delete
- **WHEN** a key was admitted by tenant `gamma` within the admit-cache TTL and `gamma` then gets a deletion timestamp
- **THEN** the next verify for that key is denied without waiting for the cache entry to expire

# Security findings this code must close (threat model section 8, review-lifecycle, rereview-lifecycle)
## 8. Lifecycle (tenant-lifecycle-hardening)

Task: OpenSpec `lifecycle-acceptance` task 6.1.
- **Author:** security-reviewer (claude-opus-5-5, separate context), 2026-11-14. Read-only; saved by the lead.
- **Reviewed at:** branch `tlh/tenant-lifecycle-hardening`, working tree after 67c58371, before the boundary run (VLBV).
- **Status at save time:** suspend has since landed (e4f71cb6). The per-tenant image is in progress (change 5).
- **L15:** the RBAC delta was confirmed by the lead with `git diff 7f83cd05 -- deploy/base/rbac`: `namespaces delete` and `httproutes delete` (resourceNames `headscale`) were added.

Result: 0 BLOCKING, 1 HIGH, 6 MEDIUM, 7 LOW, plus one privilege-delta entry.

### 8.1 New assets and actors

| ID | Asset | Location |
|---|---|---|
| AS12 | Purge authority: superuser DROP DATABASE/ROLE, cluster-wide `namespaces delete` | `pgprovision/drop.go:95-166`; `rbac/role.yaml:7-17` |
| AS13 | Ownership stamps: role/DB comment `tenant-uid=<uid>`, namespace label plus `tenant-uid` annotation | `pgprovision/ownership.go:24,164-179`; `delete.go:218-220` |
| AS14 | Grace clock: annotation `tenancy.know-me.tools/purge-after` | `tenant_types.go:177-182`; `delete.go:147-179` |
| AS15 | Quarantine records `quarantine.<t>.<n>` in the address ledger (extends AS10) | `ipam/ledger.go:47-176`; `release.go:26-98` |
| AS16 | Relay eligibility: admit cache, attribution record | `verify/lister.go:38-85`; `cache.go:9-193`; `fanout.go:298-382` |
| AS17 | Per-tenant image reference `spec.headscaleImage` | `tenant_types.go:196-203` |

New actors:
- **A-tadmin:** a principal with Tenant `update`/`patch`. Assumed to be a cluster admin; the operator SA also holds it.
- **A-ledger:** anyone who can write ConfigMaps in `controlplane-system`.

A-tenant-pod now explicitly includes a tenant role that owns its own database.

### 8.2 Threats

**L1. Superuser DROP targets the wrong object (T/E, AS12). LOW. Accept.**
- **Path:** the name is validated and quoted. The drop happens only when the comment is exactly `OwnerComment(uid)` with a UUID, under the advisory lock. `WITH (FORCE)` needs PG ≥ 13.
- **Mitigation:** an unstamped or foreign object is skipped, never inferred from its owner.
- **Residual:** data dropped by `DROP DATABASE` survives in WAL/PITR backups and on the volume until reused. Document this as purge semantics.

**L2. `namespaces delete` is confined only by admission (E, AS12). MEDIUM. Fix before boundary.**
- **Path:** the ClusterRole grants `namespaces delete` cluster-wide. The only confinement is rule 5 of `tenant-namespace-identity`.
- **What `failurePolicy: Fail` covers:** evaluation errors only. If someone deletes the VAP or binding, switches `validationActions` to Warn/Audit, or the cluster is below 1.30, a stolen operator token can delete any namespace.
- **Code-path mitigation:** the operator itself checks label, UID and a UID precondition. Nothing checks that the policy and binding are present.
- **Fix:**
  1. Grant read-only `get` on the named VAP and binding.
  2. Before purge step 2, require the policy (with `failurePolicy=Fail`) and the binding (with `validationActions` containing Deny). Otherwise PurgeFailed (fail closed).
  3. SEC-9 asserts the same.

**L3. A tenant can forge its own database stamp and wedge its purge (T/D, AS13). MEDIUM. Fix or accept with a runbook.**
- **Path:** the tenant role owns `hs_<t>` and can run `COMMENT ON DATABASE hs_<t> IS NULL`. The role stamp cannot be forged (`NOCREATEROLE`).
- **Effect:** at purge, `ErrRoleOwnsRetainedDatabase` is returned and nothing is dropped. The namespace, PVC, Secrets and allocation are retained indefinitely. There is no cross-tenant effect.
- **Fix:** for Drop, treat "role stamped ours AND db.owner == role" as ownership, keeping the DB stamp as a second signal. Alternatively, make the admin the DB owner. If neither, document the error as a tamper indicator.

**L4. `DROP OWNED BY` revokes only in the maintenance DB; a cross-database grant blocks another tenant's purge (D, AS12). MEDIUM. Fix.**
- **Path:** `dropRole` runs `DROP OWNED BY` connected to the admin DB. Object-level grants inside other databases remain.
- **Attack:** bravo's owner role runs `GRANT SELECT ON ALL TABLES IN SCHEMA public TO hs_alpha`. On alpha's purge, `DROP ROLE` fails with 2BP01, and the purge loops forever, retaining alpha's namespace, Secrets and allocation.
- **Fix:** before `DROP ROLE`, find the databases with `pg_shdepend` dependencies on the role, connect to each and run `DROP OWNED BY`. Also `ALTER ROLE … NOLOGIN` first.

**L5. The grace clock is trusted from a mutable annotation (T, AS14). HIGH. Fix before boundary.**
- **Path:** `ensurePurgeAfter` returns any parseable existing `purge-after` without bounds, even on a Tenant that was never deleted.
- **Concrete accident:** a re-applied Tenant manifest captured during a grace period carries a past value. The next delete purges with zero grace. Any patch during grace can shorten the clock. An unparseable value holds the purge forever.
- **Fix:**
  1. `purgeAfter = max(annotation, deletionTimestamp + grace)`.
  2. Ignore and overwrite an annotation that was present before `deletionTimestamp`.
  3. Optionally, a VAP so that only the operator sets it, only after deletion, and never decreases it.

**L6. Credentials stay live during grace and suspend (I, AS1–AS3, AS6). LOW. Fix (cheap) or accept.**
- **Path:** quiesce scales to 0 and removes the route. The role keeps LOGIN, the admin key stays valid, and the Secrets, PVC and Postgres NetworkPolicy remain. A pod started out of band is not undone.
- **Fix:** `ALTER ROLE … NOLOGIN` at quiesce. Document that suspend keeps credentials live by design.

**L7. The ledger is an unauthenticated integrity asset (T/D, AS15). MEDIUM. Accept with M7, plus a harness check.**
- **Deleting a quarantine key:** the slot can be reused immediately.
- **A far-future `releasedAt`:** the slot is withheld forever.
- **One malformed key:** every Allocate and Release fails closed, so all purges stall (no false release). Live tenants' address stage may fail too.
- **Deleting the whole ledger:** `Allocated` returns false and quarantine is lost.
- **Fix:**
  - finish M7;
  - reject `releasedAt > now + 1m` at decode;
  - treat a missing ledger as an error during purge if Tenant status still carries prefixes.

**L8. Allocations are keyed by name, not UID (T, AS15). LOW. Document.** After the emergency finalizer removal, a new Tenant with the same name inherits the old prefixes without quarantine. There is no data crossover, because the namespace UID annotation refuses it.

**L9. Prefix reuse after quarantine (I, AS11). LOW. Accept, with the arithmetic documented.** External allowlists, logs and firewall rules that use old addresses then attribute or admit the new tenant. `--prefix-quarantine=0` is unsafe outside tests.

**L10. `/verify` fail-closed behaviour and eligibility (S/E, AS16). LOW. Accept; one hardening.**
- **Sound:** eligibility reads fields, not status; cached admits are honoured only while their tenant is eligible; lister errors deny; attribution never admits and is LRU-bounded at 10k.
- **New cost path:** `cachedAdmit` runs before the rate limiter and semaphore, and deep-copies every Tenant on each cache hit.
- **Fix:** use an indexed Get or a per-request snapshot, and run the limiter first.

**L11. What is still reachable while suspended or deleting (I/E, AS11). MEDIUM residual. Accept as A4, extended.** Established DERP sessions and direct peer-to-peer WireGuard persist, so suspend is not a data-plane cutoff. State this in `limitations.md`.

**L12. Namespace deletion cascades, and data lingers on volumes (I/D, AS6). LOW. Document.** Admin-added objects in `tenant-<name>` are deleted too. A `Retain` reclaim policy keeps the PV, including the noise key.

**L13. Not-yet-written lifecycle code (status). MEDIUM. Fix before boundary.** Suspend was not yet implemented at review time (it has since landed in e4f71cb6). `spec.headscaleImage` is accepted but ignored until change 5. LC-4 and LC-5 must PASS.

**L14. `spec.headscaleImage` is code execution in the tenant's trust domain (E/I, AS17). MEDIUM. Fix (allowlist) or accept.**
- **Path:** the image runs with the tenant DB credential and the noise key. It can serve arbitrary netmaps, answer Allow to every `/verify` call, and feed crafted output to key minting.
- **Contained by:** no SA token, restricted PSA, CONNECT revokes, NetworkPolicy.
- **Digest pinning** guarantees immutability only; any registry is accepted.
- **Fix:** add `--allowed-image-repositories`, defaulting to the repository of `--headscale-image`, enforced for the override. Emit an Event on image change.

**L15. Operator privilege delta vs 7f83cd05 (E, AS9/AS12). Informational.**
- **Kubernetes:** `+namespaces delete` (cluster-wide, VAP-confined) and `+httproutes delete` (resourceNames `headscale`). Tenant patch now writes the clock and removes the finalizer. Events are created in `controlplane-system`.
- **Postgres:** no new grant, but it now exercises `pg_terminate_backend`, `DROP DATABASE WITH (FORCE)`, `DROP OWNED` and `DROP ROLE`.
- **Net:** the operator moved from "can disrupt" to "can irreversibly destroy" tenant data.

### 8.3 Accepted-risk updates

- **A4:** extend to suspend and to delete during grace (L11).
- **A2:** conditional on the L14 allowlist.
- **A8:** keep; L1 is the safety argument.
- **New candidates:**
  - A11: data remanence after purge (L1, L12);
  - A12: a forged quarantine or ledger by A-ledger (L7), conditional on M7;
  - A13: suspend is not a data-plane cutoff (L11).

### 8.4 Must fix before the boundary run

1. **L5 (HIGH):** clamp `purgeAfter` to at least `deletionTimestamp + grace`, and ignore a pre-deletion annotation.
2. **L2:** require the policy and binding before the namespace delete (fail closed), and extend SEC-9.
3. **L13:** suspend (done) and the image override (change 5).

Strongly recommended before certification: L4, L3, L7.

### 8.5 E2E coverage (proposed)

| Threat | Covered by | New or extended check |
|---|---|---|
| L1 | LC-2, REG-1/SEC-7 | none |
| L2 | SEC-9 | SEC-9 extended: VAP `failurePolicy=Fail`, binding `validationActions=[Deny]`; operator holds PurgeFailed when the binding is absent |
| L3 | none | SEC-10: tenant role nulls its DB comment, then delete. Must not partially release; post-fix, the purge completes |
| L4 | none | SEC-11: a cross-database grant to the deleted tenant's role; the purge completes, and the other tenant is intact |
| L5 | LC-1 | LC-1 extended: a pre-deletion past `purge-after` and a patch during grace do not shorten the grace period |
| L6 | LC-1 | if fixed: `rolcanlogin=false` during grace |
| L7 | LC-3, LC-6, LC-7 | LC-8: a malformed quarantine key gives PurgeFailed at step 3 with the allocation intact |
| L10 | LC-1, LC-4 | unit: cached admit dropped on eligibility change; lister error on the cache path |
| L11 | LC-4, SC-7 | record established-session and direct-path persistence as evidence |
| L12 | LC-2 | record the PV and reclaim policy before and after |
| L13 | LC-4, LC-5 | none |
| L14 | LC-5 | LC-5 extended: override from a non-allowlisted repository refused |
| L15 | R6 | extend R6 can-i checks |
# Security review: tenant lifecycle (task 6.3, lifecycle-acceptance)

- **Author:** security-reviewer (claude-opus-5-5, separate context), 2026-11-14. Read-only; saved by the lead.
- **Scope:** `7f83cd05..a7bcdd8f`, read from the working tree (nothing built or run).
- **Result:** 0 BLOCKING, 0 HIGH, 2 MEDIUM, 10 LOW.
- **Not confirmed:** the Postgres behaviour R-02 relies on was not checked against a running server. SEC-11b is the check.

## Verdicts L1–L15

| ID | Verdict | Evidence or residual |
|---|---|---|
| L1 | Accepted, holds | `drop.go:145-151,196`; remanence is A11 |
| L2 | Closed (sentinel) | `delete_hardening.go:55-120`; R-03, R-04 |
| L3 | Partial | `drop.go:102-115`; R-01 |
| L4 | Partial | `drop.go:242-303`; R-02 |
| L5 | Closed | `delete_hardening.go:193-207`, `delete.go:149-190`; R-06 doc |
| L6 | Closed for delete; suspend by design | `delete.go:202-205`, `login.go`; R-10 |
| L7 | Closed for the stated items | `ledger.go:136-169`, `delete.go:528-545`; R-05 |
| L8 | Accepted / document | plus the prefix-release interplay after an emergency finalizer removal |
| L9 | Accepted | — |
| L10 | Closed | `fanout.go:311-370`, `lister.go:94-110` |
| L11 | Accepted (A4/A13) | — |
| L12 | Document | — |
| L13 | Closed in code | needs LC-4/LC-5 PASS |
| L14 | Closed | `image.go:53-73`; R-12 |
| L15 | Informational; no over-grant | `role.yaml`, `tenant-workload/role.yaml:82-89` |

## Findings

- **R-01 MEDIUM: a forged foreign-looking DB stamp wedges the tenant's own purge** (`drop.go:103,117-120`; `delete.go:412-416`).
  - **Attack:** role `hs_alpha` comments its own DB with a prefixed foreign UID. Drop returns `ErrRoleOwnsRetainedDatabase` and drops nothing, and PurgeFailed repeats forever.
  - **Why the fix is safe:** `checkOwnership` never allows a UID2 role to own a UID1 DB, so this state cannot be legitimate.
  - **Fix:** when our role is stamped and owns the DB, drop it, setting `DatabaseStampForged` and a Warning event. Add SEC-10b.
- **R-02 MEDIUM: a peer tenant blocks another tenant's role drop** (`drop.go:67,278-302`; `admin.go:155-182`). After granting to `hs_alpha`, bravo either:
  - **(a)** sets `ALLOW_CONNECTIONS false`, which removes the DB from the dependency list, so `DROP ROLE` fails 2BP01; or
  - **(b)** sets `default_transaction_read_only = on` on its DB, which makes `DROP OWNED` fail.

  The superuser is opening sessions under GUCs the tenant controls. **Fix:**
  1. Pin the startup parameters `default_transaction_read_only=off` and `search_path=pg_catalog`.
  2. Remove the `datallowconn` filter: temporarily allow connections as superuser, then restore; or fail naming the DB.
  3. Name the blocking DB in PurgeFailed.
  4. Add SEC-11b.
- **R-03 LOW: the L2 guard checks the policy's shape, not its effect.** `matchConditions`, `excludeResourceRules`, selectors and validations are not checked. **Fix:** require those to be empty and the rule-5 expression present, and check at startup.
- **R-04 LOW: the guard runs after the irreversible step 1** (`delete.go:320-329` vs `:475`), so a broken guard leaves a half-purged tenant. **Fix:** check the guard before `purgeDatabase` when the owned namespace exists. SEC-13 then requires the DB to be intact.
- **R-05 LOW, L7 residuals:**
  - **(a)** a deleted allocation key passes step 3 with no quarantine record;
  - **(b)** replica clock skew beyond 1 minute fails closed cluster-wide.

  **Fix:** require a matching quarantine record when status lists prefixes, and document or raise the skew limit.
- **R-06 LOW: stale API doc on the `purge-after` annotation** (`tenant_types.go:180-185`).
- **R-07 LOW (harness): a key Secret can survive an abort.** It is created, then labelled in a second step (`bringup.sh:627-630`). **Fix:** create it labelled in one apply.
- **R-08 LOW (harness): the evidence scan skips binary files** (`common.sh:93,95` `grep -rIl`). **Fix:** use `-a`.
- **R-09 LOW (harness): the LC-6 oracle does not prove the failure was at step 1.** **Fix:** require the message `1 (drop database` and `hs_epsilon` still present.
- **R-10 LOW (harness): L6 is not exercised.** **Fix:** LC-1 requires `rolcanlogin=f` for `hs_gamma` during grace.
- **R-11 LOW (harness): SEC-13's restore does not compare the binding spec with the saved copy.**
- **R-12 LOW: allowlist breadth.** A host-only entry admits the whole registry. **Fix:** refuse entries without a path component.

## No defect found

- **Delete ordering and idempotency.**
- **Suspend/delete precedence.**
- **Two-replica serialisation:** the advisory lock and the CAS.
- **Secrets in logs and events:** scrubbed.
- **Debt fixes:** no regression in W-02, W-03, W-06, W-13, W-15 or W-21.
- **L8 interplay:** after an emergency finalizer removal, a recreated same-name Tenant's purge releases name-keyed prefixes while the orphaned old instance may still use them. Document it.

## Fix before the boundary run

- **Must:** R-01, R-02.
- **Strongly recommended:** R-04, R-09, R-10, R-07, R-06.
- **Document or defer:** R-03, R-05, R-08, R-11, R-12.
# Security re-review: lifecycle remediation (task 6.4 confirmation)

- **Author:** security-reviewer (claude-opus-5-5, separate context), 2026-11-14. Read-only; saved by the lead.
- **Scope:** commit `c3b08909`.
- **Not confirmed:** the Postgres behaviour behind RR-01 and RR-02 was not checked against a running server.

## Verdicts

| ID | Verdict |
|---|---|
| R-01 | CLOSED. Only `hs_<t>` is considered. Tenants are NOCREATEDB/NOCREATEROLE, so a tenant cannot redirect the drop. |
| R-02 | CLOSED for (b). (a) is CLOSED for a single tenant; see RR-02 for the colluding case. **No regression in Ensure:** its statements do not resolve names through `public`. New vector: RR-01. |
| R-03 | CLOSED. Overlays do not touch the policy; the expressions match. **Residual LOW:** the rule check accepts a rule whose `apiGroups`, `resourceNames` or `scope` exclude core namespaces. |
| R-04 | CLOSED |
| R-05a | CLOSED; wedge residual RR-05 |
| R-05b | CLOSED; stale docs RR-04 |
| R-06 | CLOSED |
| R-07 | CLOSED |
| R-08 | CLOSED |
| R-09 | CLOSED |
| R-10 | CLOSED |
| R-11 | CLOSED |
| R-12 | CLOSED |

## New findings

- **RR-01 MEDIUM: a peer tenant sets `role` on its own database and wedges another tenant's role drop.**
  - **Path:** `ALTER DATABASE hs_bravo SET role = 'hs_bravo'` makes the admin's `dropOwnedIn` session run as `hs_bravo`, so `DROP OWNED` is denied.
  - **Fix:**
    1. `SET ROLE NONE` before `DROP OWNED`.
    2. Assert `current_user = session_user`.
    3. Optionally pin `role=none` at startup.
    4. Add a SEC-11b `role` sub-case.
- **RR-02 LOW: R-02(a) is reachable with a colluding tenant** (a CONNECT grant plus racing ALTER). Accept and document; PurgeFailed names the database.
- **RR-03 LOW: a failed ALLOW_CONNECTIONS restore leaves the database open**, while the event says it was closed again. **Fix:** report restore success per database and word the event from it; document the manual fix.
- **RR-04 LOW (docs):** the troubleshooting text is stale (the skew is now 5 min; new step-3 message; the guard now fails at step 1 with new refusals). `install.md` lacks the R-12 path rule.
- **RR-05 LOW: wedge on resume after quarantine expiry**, if step 4 fails for longer than the quarantine. **Fix:** a status marker, or document that emergency finalizer removal is safe after release.
- **RR-06 LOW (harness): SEC-11b does not assert the operator's own restore, or that the tamper landed before the purge.**

## Does anything block the boundary run?

No BLOCKING or HIGH finding. RR-01 is recommended before the run; RR-06 and RR-04 are cheap.
