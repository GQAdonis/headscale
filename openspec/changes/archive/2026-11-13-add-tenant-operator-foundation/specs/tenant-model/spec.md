# Spec Delta: tenant-model

## Purpose

Defines the Tenant resource that represents one isolated headscale tailnet, the identifiers derived from it, its per-tenant address space, and the operator packaging that manages it.

## ADDED Requirements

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
The system SHALL hold every Tenant with a finalizer. When deletion is requested it MUST leave the tenant's namespace, database, instance and Secrets in place and report reason `DeletionNotSupported` in status.

#### Scenario: Delete requested
- **WHEN** an operator runs `kubectl delete tenant alpha`
- **THEN** the Tenant remains with a deletion timestamp, its resources still exist, and a status condition carries reason `DeletionNotSupported`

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
