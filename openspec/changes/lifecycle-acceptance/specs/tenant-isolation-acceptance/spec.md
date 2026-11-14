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
