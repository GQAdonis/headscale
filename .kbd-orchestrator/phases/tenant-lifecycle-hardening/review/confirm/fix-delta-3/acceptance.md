# Acceptance criteria for slice fix-delta-3 (phase tenant-lifecycle-hardening)

Scope: diff diff --git a/controlplane/hack/e2e/lib/common.sh b/controlplane/hack/e2e/lib/com...; tests are included.
# Spec Delta: tenant-instance

## ADDED Requirements

### Requirement: Admin API key expiration is positive
The operator MUST refuse to start when `--api-key-expiration` is zero or negative, in any accepted unit, and SHALL name the flag in the error.

#### Scenario: Zero expiration refused
- **WHEN** the operator is started with `--api-key-expiration=0d`
- **THEN** it exits with an error naming `--api-key-expiration` and does not reconcile any Tenant

#### Scenario: Positive expiration accepted
- **WHEN** the operator is started with `--api-key-expiration=90d`
- **THEN** it starts normally

### Requirement: Admin key write failure recovery
If writing Secret `headscale-admin` fails after a new admin API key was minted, the system MUST NOT leave that key valid and untracked. It SHALL expire the key, or record its non-secret prefix and expire it on the next reconcile, and the key value MUST NOT be logged.

#### Scenario: Secret write fails after mint
- **WHEN** the operator mints an admin key and the `headscale-admin` Secret write fails
- **THEN** that key is expired in the tenant instance before or during the next reconcile, the next successful reconcile leaves exactly one valid operator-minted admin key, and no log or event contains the key value

#### Scenario: Stable status after replacement
- **WHEN** an admin key has been replaced successfully and the Tenant is reconciled again without changes
- **THEN** the `AdminKeyReady` condition message and status are unchanged by that reconcile
# Spec Delta: tenant-instance

## ADDED Requirements

### Requirement: Per-tenant headscale image
The system SHALL run a tenant's instance with `spec.headscaleImage` when set, otherwise with the operator's default image, and MUST change no other tenant's workload. It SHALL report `InstanceReady=False` reason `Upgrading` during the rollout, and set `status.headscaleImage` only once the new image is running.

#### Scenario: Per-tenant upgrade rolls forward (LC-5 oracle)
- **WHEN** `spec.headscaleImage` on bravo is set to the second build's digest
- **THEN** only tenant-bravo's Deployment image changes, `status.headscaleImage` reports that digest after the rollout completes, bravo-c1 and bravo-c2 return online with the same node IDs, and alpha's headscale pod UID and image are unchanged

#### Scenario: Status not reported before rollout completes
- **WHEN** bravo's new image has been set but its pod is not yet available
- **THEN** `InstanceReady` is `False` with reason `Upgrading` and `status.headscaleImage` still holds the previous image

#### Scenario: Default fallback
- **WHEN** `spec.headscaleImage` is cleared on bravo
- **THEN** bravo's Deployment returns to the operator's `--headscale-image`, and `status.headscaleImage` reports it after the rollout
# Spec Delta: tenant-instance

## ADDED Requirements

### Requirement: Suspend and resume
While `spec.suspend` is true and the Tenant has no deletion timestamp, the system SHALL run its instance with 0 replicas, report `Suspended=True` and `Ready=False` reason `Suspended`, and MUST NOT mint or rotate keys. Clearing it SHALL restore one replica with the same PVC and stored keys. A deleting Tenant MUST stay at 0 replicas whatever `spec.suspend` says.

#### Scenario: Suspend (LC-4 oracle, first half)
- **WHEN** `kubectl patch tenant alpha --type merge -p '{"spec":{"suspend":true}}'` is run
- **THEN** within 60 seconds alpha shows `Suspended=True`, `Ready=False` with reason `Suspended`, and its Deployment has 0 replicas, and the admin-key and pre-auth conditions are not set to a failure reason

#### Scenario: Resume keeps nodes and keys (LC-4 oracle, second half)
- **WHEN** alpha is then patched to `spec.suspend: false`
- **THEN** alpha-c1 and alpha-c2 return online with the same node IDs and IPs and no re-auth, the alpha pre-auth key ID annotation is unchanged, no new pre-auth or admin key is created, and alpha returns to `Ready=True`

#### Scenario: Other tenants unaffected (LC-4 negative control)
- **WHEN** alpha is suspended
- **THEN** bravo-c1 pings bravo-c2 successfully and bravo's headscale pod UID is unchanged

#### Scenario: Delete takes precedence
- **WHEN** a Tenant with a deletion timestamp in its grace period is patched to `spec.suspend: false`
- **THEN** its Deployment stays at 0 replicas and its `Deleting` condition is unchanged
# Spec Delta: tenant-isolation-acceptance

## MODIFIED Requirements

### Requirement: Harness topology and bring-up
The harness SHALL create a k3d cluster with cert-manager, Envoy Gateway and the dev overlay, run two operator replicas with `--deletion-grace-period=90s` and `--prefix-quarantine=720h`, create tenants `alpha` and `bravo`, and join alpha-c1, alpha-c2, bravo-c1 and bravo-c2 with `TS_DEBUG_ALWAYS_USE_DERP=1`. CoreDNS SHALL map tenant hostnames to the Gateway and `derp.know-me.tools` to the derper Service. Teardown and the SEC-7 restore SHALL delete Tenants only through the operator, and MUST NOT edit finalizers.

#### Scenario: Bring-up and teardown
- **WHEN** `controlplane/hack/e2e/run.sh --cluster <name>` runs twice in a row
- **THEN** both runs bring up the same topology, every Tenant the harness created is removed through `kubectl delete tenant` without finalizer edits, and teardown leaves no cluster behind

#### Scenario: SEC-7 restore uses real deletion
- **WHEN** the SEC-7 restore deletes Tenants `sec7c` and `sec7f` through the operator
- **THEN** both Tenants disappear, `hs_sec7c` is purged, and the foreign `hs_sec7f` database and role still exist (skipped as not owned) until the harness removes its own fixture

### Requirement: Evidence record
The harness SHALL write one JSON evidence file per run, under a new dated folder of the current phase, recording per scenario the oracle result, the control result and a status, plus the freshness keys. A scenario SHALL pass only when both its oracle and its control behave as specified, and the run SHALL pass only when every scenario passes in that run.

#### Scenario: Control misbehaves
- **WHEN** a scenario's oracle passes but its negative control does not produce the expected result
- **THEN** the scenario is recorded as failed

#### Scenario: Final run covers every scenario
- **WHEN** the final evidence run completes
- **THEN** its file contains a PASS for each of SC-1..SC-11, SEC-1..SEC-9, LC-1..LC-7 and DB-1..DB-3, the overall verdict is PASS only if all of them pass, and no earlier evidence folder was modified

### Requirement: Threat model
A tenant-isolation threat model SHALL exist covering RBAC including cluster-wide `pods/exec`, Secrets, NetworkPolicy, derper verification, Postgres roles and API-key lifetime, plus a lifecycle section covering the destructive purge, prefix reuse, `spec.headscaleImage` as code execution, suspend and the relay, and grace-period data exposure, with each threat accepted or mitigated.

#### Scenario: Threat model coverage
- **WHEN** the threat model is reviewed
- **THEN** each listed area has at least one threat with a stated mitigation or explicit acceptance

#### Scenario: Lifecycle coverage
- **WHEN** the §lifecycle section is reviewed
- **THEN** it covers DROP run as the Postgres admin, the operator's namespace delete permission, prefix reuse, image override running code with the tenant's database credential, suspend and the relay, and data kept during the grace period, each with a mitigation or acceptance

## ADDED Requirements

### Requirement: LC-1 delete quiesces and holds data
Deleting a Tenant SHALL quiesce it and deny its relay admissions at once, while keeping its data for the grace period.

#### Scenario: Oracle
- **WHEN** `derpprobe` with gamma-c1's registered private node key is admitted (a `verify decision=admit` log for that key) and then `kubectl delete tenant gamma` is run
- **THEN** within 60 seconds gamma shows `Deleting=True` reason `GracePeriod` with `status.purgeAfter` about deletionTimestamp plus 90 s, its Deployment has 0 replicas, its HTTPRoute is gone, and `https://gamma.know-me.tools/health` no longer answers 200
- **AND** the `hs_gamma` database and role, namespace `tenant-gamma` and its PVC still exist, and the same probe with the same key is refused with a `verify decision=deny reason=tenant_deleting` log and that counter increased by at least 1

#### Scenario: Negative control
- **WHEN** in the same window a probe uses bravo-c1's registered key, and alpha-c1 pings alpha-c2
- **THEN** the bravo probe is admitted and the ping succeeds

### Requirement: LC-2 purge after grace releases everything
After the grace period, deleting a Tenant SHALL release its namespace, database, role and prefixes, and leave other tenants intact.

#### Scenario: Oracle
- **WHEN** gamma's `purgeAfter` has passed
- **THEN** Tenant `gamma` and namespace `tenant-gamma` are gone, `pg_database` and `pg_roles` contain no `hs_gamma`, and the IPAM ledger has no gamma allocation and exactly one quarantine record holding gamma's previous `/22` and `/64` with `releasedAt` set

#### Scenario: Negative control
- **WHEN** the other tenants are checked after gamma's purge
- **THEN** `hs_alpha` and `hs_bravo` still exist, alpha's role connects to `hs_alpha`, and alpha and bravo stay Ready

### Requirement: LC-3 released prefixes are quarantined
A new Tenant MUST NOT receive a quarantined prefix.

#### Scenario: Oracle
- **WHEN** just before Tenant `delta` is created the harness records the lowest IPv4 and IPv6 slots that are neither allocated nor quarantined, and asserts that gamma's quarantined `/22` and `/64` are below them
- **THEN** delta's `ipv4Prefix` and `ipv6Prefix` both differ from gamma's and equal the recorded slots

#### Scenario: Negative control
- **WHEN** the unit test in the boundary `go test` runs the same release-then-allocate sequence with quarantine 0
- **THEN** it returns gamma's slots, proving the check detects reuse

### Requirement: LC-4 suspend denies, resume restores
Suspending a Tenant SHALL stop it and deny its relay admissions, and resuming SHALL restore it with the same nodes and keys.

#### Scenario: Oracle
- **WHEN** `derpprobe` with alpha-c1's registered key is admitted and then `kubectl patch tenant alpha --type merge -p '{"spec":{"suspend":true}}'` is run
- **THEN** within 60 seconds alpha shows `Suspended=True`, `Ready=False` reason `Suspended` and 0 replicas, and the same probe is refused with `verify decision=deny reason=tenant_suspended` and that counter increased
- **AND** after patching `suspend:false`, alpha-c1 and alpha-c2 return online with the same node IDs and IPs and no re-auth, the alpha pre-auth key ID annotation is unchanged, and the probe is admitted again

#### Scenario: Negative control
- **WHEN** alpha is suspended
- **THEN** a probe with bravo-c1's key is admitted, bravo-c1 pings bravo-c2, and bravo's pod UID is unchanged

### Requirement: LC-5 per-tenant upgrade rolls forward
Changing one Tenant's headscale image SHALL upgrade only that tenant and keep its nodes.

#### Scenario: Oracle
- **WHEN** `spec.headscaleImage` on bravo is set to the second build's digest
- **THEN** only tenant-bravo's Deployment image changes, `status.headscaleImage` reports it after the rollout, bravo-c1 and bravo-c2 return online with the same node IDs, and alpha's pod UID and image are unchanged

#### Scenario: Negative control
- **WHEN** `spec.headscaleImage: headscale:tag-without-digest` is applied
- **THEN** admission (CEL) rejects it and the Tenant is unchanged

### Requirement: LC-6 purge with Postgres unreachable never half-releases
A purge that cannot reach Postgres MUST keep the finalizer, the namespace and the allocation, and SHALL complete once Postgres is reachable.

#### Scenario: Oracle
- **WHEN** Tenant `epsilon` is deleted and operator-to-Postgres egress is blocked by a NetworkPolicy patch before `purgeAfter`
- **THEN** after `purgeAfter` epsilon shows `Deleting=False` reason `PurgeFailed`, the finalizer remains, namespace `tenant-epsilon` still exists, and epsilon's allocation is still in the ledger and not quarantined

#### Scenario: Negative control
- **WHEN** egress to Postgres is restored
- **THEN** epsilon is purged as in the LC-2 oracle, so the failure is attributable to the blocked egress

### Requirement: LC-7 leader loss mid-purge releases exactly once
A leader change during a purge SHALL resume the purge and release the prefixes exactly once.

#### Scenario: Oracle
- **WHEN** with two operator replicas Tenant `zeta` is deleted and the harness kills the leader pod only after observing `hs_zeta` dropped while `tenant-zeta` still exists or is Terminating, recording the leader before and after and the purge step at kill time
- **THEN** zeta is fully purged as in the LC-2 oracle and the ledger has exactly one quarantine record for zeta's prefixes
- **AND** if the kill did not land mid-purge, the attempt is recorded INCONCLUSIVE and retried within the repair budget, never PASS

#### Scenario: Negative control
- **WHEN** the envtest in the boundary `go test` runs two reconcilers on one Tenant with a shared ledger, and again with the idempotency guard disabled by the test hook
- **THEN** the first yields exactly one quarantine record and the second yields a detected duplicate

### Requirement: SEC-9 operator namespace deletion is confined
The operator ServiceAccount MUST be able to delete only labelled `tenant-*` namespaces.

#### Scenario: Oracle
- **WHEN** `kubectl delete namespace <ns> --dry-run=server --as=system:serviceaccount:controlplane-system:controlplane-operator` is run for `default`, a non-tenant namespace `sec9-plain` and an unlabelled namespace `tenant-fake`
- **THEN** all three are refused; `sec9-plain` and `tenant-fake` are refused by policy `tenant-namespace-identity`, which has `failurePolicy: Fail` and a binding that exists and covers DELETE (Kubernetes protects `default` before admission)

#### Scenario: Negative control
- **WHEN** the same dry-run targets the labelled namespace `tenant-alpha`
- **THEN** it is allowed, proving the denial is policy-specific

### Requirement: LC-8 malformed ledger key never half-releases
A malformed quarantine record in the address ledger MUST stop a purge at the release step without releasing anything.

#### Scenario: Oracle
- **WHEN** a malformed `quarantine.x.0` value is merged into the ledger and Tenant `kappa` is deleted
- **THEN** after `purgeAfter` kappa reports `Deleting=False` reason `PurgeFailed` naming step 3, and kappa's allocation and the bad key remain in the ledger

#### Scenario: Negative control
- **WHEN** the bad key is removed
- **THEN** kappa purges completely, as in LC-2

### Requirement: LC-9 grace clock cannot be shortened
A `purge-after` annotation MUST never make the purge happen earlier than deletionTimestamp plus the grace period.

#### Scenario: Oracle
- **WHEN** Tenant `iota` is created carrying `purge-after: 2000-01-01T00:00:00Z`, deleted, and the annotation is patched back to that past time during grace
- **THEN** `status.purgeAfter` is at least deletionTimestamp plus 90 seconds and the operator's `Purged` event for iota is at least 90 seconds after its deletionTimestamp

#### Scenario: Negative control
- **WHEN** the grace period has passed
- **THEN** iota is purged, as in LC-2

### Requirement: SEC-10 to SEC-15 tamper-resistant purge
A tenant MUST NOT be able to wedge its own or another tenant's purge, and the operator MUST NOT run a non-allowlisted image or purge without its namespace-delete guard.

#### Scenario: SEC-10 nulled stamp
- **WHEN** tenant role `hs_eta` sets its database comment to NULL and `eta` is deleted
- **THEN** eta purges completely and a Warning `DatabaseStampMissing` is recorded; the fixture's read-back of NULL is the control

#### Scenario: SEC-11 cross-database grant
- **WHEN** `hs_bravo` grants a table in `hs_bravo` to `hs_theta` and `theta` is deleted
- **THEN** theta purges completely, role `hs_theta` is gone and bravo stays Ready; the recorded grant is the control

#### Scenario: SEC-12 non-allowlisted image
- **WHEN** `delta` is given a digest-pinned image from a repository outside `--allowed-image-repositories`
- **THEN** `InstanceReady=False` reason `ConfigInvalid` and its Deployment is unchanged; removing the override restores Ready

#### Scenario: SEC-13 purge guard
- **WHEN** the `tenant-namespace-identity` binding is removed before `sec13`'s purgeAfter
- **THEN** sec13 reports `PurgeFailed` naming the namespace delete guard, its database, role and namespace stay, and after the binding is restored unchanged sec13 purges

#### Scenario: SEC-14 forged foreign stamp
- **WHEN** tenant role `hs_sec10b` stamps its own database with another tenant's UID and `sec10b` is deleted
- **THEN** sec10b purges completely and a Warning `DatabaseStampForged` is recorded; the fixture's read-back is the control

#### Scenario: SEC-15 peer database settings
- **WHEN** `hs_bravo` sets `default_transaction_read_only`, `ALLOW_CONNECTIONS false` or `role` on `hs_bravo` before the purge of a tenant it granted to
- **THEN** each such tenant purges completely, the operator restores any database it reopened, and bravo's settings and Ready state are unchanged after the harness undoes the tamper

### Requirement: DB-1 to DB-3 debt scenarios
The boundary run SHALL check the ServiceMonitor relabel rule (DB-1), late Gateway API discovery (DB-2) and the controlplane CI workflow (DB-3), each with a negative control.

#### Scenario: DB-1 oracle and control
- **WHEN** `bash controlplane/hack/check_monitoring_render.sh` runs
- **THEN** it asserts that the `deploy/overlays/dev-monitoring` render has a final relabel rule with an explicit non-empty `regex` matching only an empty tenant label, and that the same check fails on `controlplane/hack/fixtures/servicemonitor-prefix.yaml`

#### Scenario: DB-2 oracle and control
- **WHEN** the envtest in the boundary `go test` starts the manager without Gateway API CRDs and installs them afterwards, and again with discovery disabled by the test hook
- **THEN** the first converges the route stage without a manager restart, and the second leaves it at reason `GatewayAPIUnavailable`

#### Scenario: DB-3 oracle and control
- **WHEN** `actionlint .github/workflows/controlplane.yml` and `actionlint controlplane/hack/fixtures/ci-broken-on.yml` run
- **THEN** the first exits 0 and the workflow's run steps contain the controlplane build, vet, test, lint and kustomize-render commands, and the second fails; a GitHub CI run is recorded NOT_EXERCISED unless a push is authorized

### Requirement: REG-1 previous scenarios still pass
SC-1..SC-11 and SEC-1..SEC-8 SHALL each pass in the same run as the lifecycle scenarios.

#### Scenario: Oracle
- **WHEN** the final evidence run completes
- **THEN** SC-1..SC-11 and SEC-1..SEC-8 each report PASS in that run, including SEC-7 with its restore done through real deletion

#### Scenario: Negative control
- **WHEN** each regression scenario runs
- **THEN** it keeps and passes its previous-phase negative control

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
