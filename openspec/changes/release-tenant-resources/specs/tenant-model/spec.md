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
