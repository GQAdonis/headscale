# tenant-model Specification

## Purpose
Defines the Tenant resource that represents one isolated headscale tailnet, the identifiers derived from it, its per-tenant address space, and the operator packaging that manages it.

## Requirements

### Requirement: Tenant resource
The system SHALL expose a cluster-scoped `Tenant` custom resource in API version `v1alpha1`. Each Tenant represents exactly one tenant tailnet served by its own headscale instance.

#### Scenario: Tenant is cluster-scoped
- **WHEN** an operator applies a Tenant named `alpha` without a namespace
- **THEN** the API server stores it as a cluster-scoped object retrievable with `kubectl get tenant alpha`

### Requirement: Tenant name validation
The system MUST accept a Tenant name only if it is a lowercase RFC 1123 DNS label (`[a-z0-9]([-a-z0-9]*[a-z0-9])?`) of at most 40 characters, and MUST reject other names at admission.

#### Scenario: 40-character name accepted
- **WHEN** a Tenant with a valid 40-character lowercase name is applied
- **THEN** admission accepts it

#### Scenario: 41-character name rejected
- **WHEN** a Tenant with a 41-character name is applied
- **THEN** admission rejects it and no namespace or allocation is created

#### Scenario: Uppercase or underscore rejected
- **WHEN** a Tenant named `Alpha` or `a_b` is applied
- **THEN** admission rejects it

### Requirement: Reserved tenant names
The system MUST reject at admission any Tenant named `derp`, `api`, `ts`, `www`, `auth`, `admin` or `controlplane`, because those names are reserved hostnames under `know-me.tools`.

#### Scenario: Reserved name rejected
- **WHEN** a Tenant named `derp` is applied
- **THEN** admission rejects it, no Tenant object exists, and it never becomes Ready

### Requirement: Derived identifiers in status
For a Tenant named `<name>` the system SHALL derive and record in status: namespace `tenant-<name>`, database identifier `hs_<name>` with hyphens replaced by underscores, hostname `<name>.know-me.tools`, and MagicDNS base domain `<name>.ts.know-me.tools`.

#### Scenario: Identifiers for a hyphenated name
- **WHEN** a Tenant named `team-a` is reconciled
- **THEN** status shows namespace `tenant-team-a`, hostname `team-a.know-me.tools` and magicDNSBaseDomain `team-a.ts.know-me.tools`, and the database identifier used is `hs_team_a`

### Requirement: Tenant namespace
The system SHALL create a namespace `tenant-<name>` for each Tenant, labelled with the tenant name, and SHALL treat it as the only namespace holding that tenant's workloads and Secrets.

#### Scenario: Namespace created and labelled
- **WHEN** a Tenant named `alpha` is reconciled
- **THEN** namespace `tenant-alpha` exists with a label identifying tenant `alpha`

### Requirement: Disjoint per-tenant address allocation
The system SHALL allocate each Tenant an IPv4 `/22` inside `100.64.0.0/10` and an IPv6 `/64` inside `fd7a:115c:a1e0::/48`, record them as `status.ipv4Prefix` and `status.ipv6Prefix`, and MUST NOT allocate overlapping prefixes to two Tenants.

#### Scenario: Prefixes recorded
- **WHEN** a Tenant is reconciled
- **THEN** its status holds an IPv4 `/22` within `100.64.0.0/10` and an IPv6 `/64` within `fd7a:115c:a1e0::/48`

#### Scenario: Allocation stable across operator restart
- **WHEN** the operator restarts and reconciles an already-allocated Tenant
- **THEN** the Tenant keeps the same prefixes

### Requirement: Concurrent allocation safety
The allocator MUST persist allocations with optimistic concurrency so that concurrent reconciles never record the same prefix twice; a write conflict SHALL cause a re-read and retry, not a duplicate.

#### Scenario: Five concurrent creates
- **WHEN** five Tenants are applied in one `kubectl apply`
- **THEN** all five become Ready with pairwise-disjoint ipv4Prefix and ipv6Prefix values

#### Scenario: Injected write conflicts
- **WHEN** the allocator test injects resourceVersion conflicts with retries enabled
- **THEN** every returned prefix is still disjoint from every other

#### Scenario: Disjointness check detects duplicates
- **WHEN** the disjointness assertion is fed a fixture with two Tenants sharing an ipv4Prefix
- **THEN** the assertion fails

### Requirement: Allocation exhaustion
When no free prefix remains, the system SHALL leave the Tenant not Ready with a condition stating that the address pool is exhausted, and MUST NOT reuse a prefix held by another Tenant.

#### Scenario: Pool exhausted
- **WHEN** a Tenant is reconciled and the pool has no free `/22`
- **THEN** the Tenant reports a not-Ready condition with reason indicating pool exhaustion and has no ipv4Prefix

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

### Requirement: Readiness conditions
The Tenant status SHALL expose a `Ready` condition plus per-stage conditions, and `Ready` MUST be `True` only when every stage this phase defines has succeeded.

#### Scenario: Stage failure keeps Tenant not Ready
- **WHEN** any provisioning stage fails
- **THEN** `Ready` is `False` and the failing stage's condition names the reason

### Requirement: Control plane module boundary
The control plane SHALL be a separate Go module under `controlplane/` that imports from the headscale module only `github.com/juanfont/headscale/gen/client/v1`, and SHALL require no headscale core changes.

#### Scenario: Import guard
- **WHEN** the module's imports are listed
- **THEN** no package from `github.com/juanfont/headscale` other than `gen/client/v1` appears

### Requirement: Module-scoped verification
The repository SHALL run build, vet, tests, race tests and lint inside `controlplane/`, and `kustomize build` for every entry point under `deploy/`, in a CI job that is not part of upstream PR workflows.

#### Scenario: Broken control plane code fails CI
- **WHEN** a change breaks compilation in `controlplane/`
- **THEN** the module-scoped CI job fails even though root `go build ./...` passes

### Requirement: Operator packaging
`deploy/base` SHALL render the CRD, ServiceAccount, a least-privilege ClusterRole and the operator Deployment, and MUST contain Secret references only, never Secret data.

#### Scenario: Base renders without credentials
- **WHEN** `kustomize build deploy/base` runs
- **THEN** it succeeds and the output contains no Secret with `data` or `stringData`

#### Scenario: Exec permission is limited
- **WHEN** the operator ClusterRole is inspected
- **THEN** `pods/exec` grants only `create` and no wildcard verbs or resources are present

### Requirement: Default-deny tenant network policy
Every tenant namespace SHALL receive a default-deny NetworkPolicy for ingress and egress; only explicitly declared flows are allowed.

#### Scenario: Cross-tenant pod traffic denied
- **WHEN** a pod in `tenant-alpha` connects to a pod in `tenant-bravo` on a port with no explicit allow
- **THEN** the connection is refused or times out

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
