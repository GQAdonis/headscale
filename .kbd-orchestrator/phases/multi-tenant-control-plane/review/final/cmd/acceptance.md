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
# Spec Delta: shared-derp

## Purpose

Provides one DERP relay shared by all tenants that admits only nodes registered in some tenant, failing closed, and makes it the only relay in every tenant's DERP map.

## ADDED Requirements

### Requirement: Verify endpoint
The operator SHALL serve `POST /verify` accepting the derper's admit-client request (node public key and source address) and answering with an admit-client response whose `Allow` field carries the decision.

#### Scenario: Malformed request
- **WHEN** `/verify` receives a body that is not a valid admit request or exceeds 4 KiB
- **THEN** it answers with `Allow: false` or an error status, and never admits

### Requirement: Fan-out decision
For each request the operator SHALL ask every Ready tenant's headscale `/verify` and decide: admit if any tenant admits; otherwise deny if any call timed out or failed; deny if all tenants deny; deny if no tenant is Ready.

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

### Requirement: Bounded and observable fan-out
The fan-out MUST bound concurrent tenant calls, apply a per-tenant timeout and an overall deadline shorter than the derper's verify timeout, and SHALL expose metrics for decisions and fail-closed denials.

#### Scenario: Slow tenant
- **WHEN** one tenant never answers and no tenant admits
- **THEN** the operator answers deny before the overall deadline

### Requirement: Admit-only caching
The operator SHALL cache only admit decisions, per node key, for a short bounded TTL, and MUST NOT cache deny decisions.

#### Scenario: Newly registered node
- **WHEN** a node is denied, then registers in a tenant, then reconnects
- **THEN** it is admitted on the reconnect without waiting for any cache expiry

### Requirement: Verify endpoint confinement
The `/verify` endpoint MUST be reachable only from derper pods and MUST NOT be routed through the tenant Gateway.

#### Scenario: Tenant pod calls verify
- **WHEN** a pod in a tenant namespace calls the operator's `/verify` port
- **THEN** the connection is refused or times out

### Requirement: Shared derper deployment
`deploy/` SHALL run a derper serving `derp.know-me.tools` with its own certificate, exposed by a LoadBalancer on 443/tcp and 3478/udp, with client verification enabled against the operator's `/verify` and `-verify-client-url-fail-open=false`.

#### Scenario: Verify unreachable fails closed
- **WHEN** a NetworkPolicy denies the derper's access to the operator's `/verify` and a new client alpha-c3 connects with `TS_DEBUG_ALWAYS_USE_DERP=1`
- **THEN** the derper refuses alpha-c3 (log shows it was not admitted) and its DERP-only ping to alpha-c1 fails

#### Scenario: Verified nodes relay
- **WHEN** clients run with `TS_DEBUG_ALWAYS_USE_DERP=1` and alpha-c1 pings alpha-c2 and bravo-c1 pings bravo-c2
- **THEN** both pings succeed via the `know-me` DERP region and the derper log shows a verify call for each connecting node

### Requirement: Relay hostname resolution
`derp.know-me.tools` SHALL resolve to the derper, and MUST NOT resolve to the tenant Gateway.

#### Scenario: Resolution from a client pod
- **WHEN** a client pod resolves `derp.know-me.tools` and requests `/derp/probe`
- **THEN** the address is the derper Service IP, not the Gateway's, and the probe is answered by the derper

### Requirement: Tenant DERP map
Every tenant configuration SHALL use a DERP map from `derp.paths` containing only the `derp.know-me.tools` region, with `derp.urls` empty and the embedded DERP server disabled.

#### Scenario: Rendered DERP map
- **WHEN** any tenant's rendered configuration is inspected
- **THEN** its DERP map has exactly one region whose node hostname is `derp.know-me.tools`, and `derp.urls` is empty
# Spec Delta: tenant-instance

## Purpose

Runs and bootstraps one headscale instance per tenant so that the tenant has its own control server, admin credential and pre-auth key, with state that persists and metrics attributable to the tenant.

## ADDED Requirements

### Requirement: Rendered tenant configuration
For Tenant `<t>` the system SHALL render a headscale configuration with `server_url` `https://<t>.know-me.tools`, `dns.base_domain` `<t>.ts.know-me.tools`, the Tenant's allocated IPv4 and IPv6 prefixes, Postgres settings from `headscale-db`, metrics on port 9090, and the embedded DERP server disabled.

#### Scenario: Config for alpha
- **WHEN** Tenant `alpha` with ipv4Prefix `100.64.4.0/22` is reconciled
- **THEN** the rendered config has `server_url: https://alpha.know-me.tools`, `dns.base_domain: alpha.ts.know-me.tools`, `prefixes.v4: 100.64.4.0/22`, and metrics listening on `:9090`

#### Scenario: Unsafe server URL refused
- **WHEN** rendering would produce a `server_url` host equal to or under `dns.base_domain`
- **THEN** the renderer returns an error and the Tenant is not Ready

#### Scenario: No credentials in the ConfigMap
- **WHEN** the rendered ConfigMap is inspected
- **THEN** it contains no database password or API key; database credentials reach the pod only through environment variables sourced from the Secret

### Requirement: Tenant workload
The system SHALL run each tenant instance in `tenant-<name>` as a single-replica Deployment with Recreate strategy, a non-root security context, an image pinned by digest, and a PersistentVolumeClaim holding the noise private key.

#### Scenario: Workload objects
- **WHEN** Tenant `alpha` is reconciled
- **THEN** `tenant-alpha` contains the ConfigMap, PVC, a 1-replica Recreate Deployment running as non-root with an `@sha256:` image reference, and a Service

### Requirement: Instance state survives restart
Deleting a tenant's headscale pod MUST NOT force joined nodes to re-authenticate or change their node IDs or addresses.

#### Scenario: Pod restart
- **WHEN** alpha's headscale pod is deleted and replaced
- **THEN** alpha-c1 and alpha-c2 return online with the same node IDs and IPs without re-auth

#### Scenario: Restart check detects lost state
- **WHEN** the restart check runs against a fixture where the instance restarted without its PVC
- **THEN** the check reports re-registration and fails

### Requirement: Admin API key bootstrap
The system SHALL obtain the tenant's first admin API key by executing `headscale apikeys create` inside the tenant's own pod, store it in Secret `headscale-admin` in `tenant-<name>`, verify it via `/api/v1` on each reconcile, and mint a replacement when the instance answers 401.

#### Scenario: First bootstrap
- **WHEN** a tenant instance becomes available and `headscale-admin` does not exist
- **THEN** the operator execs `headscale apikeys create` in that tenant's pod and writes the key to `headscale-admin`

#### Scenario: Revoked key re-minted
- **WHEN** the stored key gets 401 from the tenant's `/api/v1`
- **THEN** the operator mints a new key by exec and replaces the Secret value

#### Scenario: Health with admin key
- **WHEN** `GET https://alpha.know-me.tools/api/v1/health` is called with alpha's admin key
- **THEN** it returns 200

### Requirement: Tenant user and pre-auth key
Using the tenant's admin key and `/api/v1`, the system SHALL ensure a tenant user exists and SHALL create a single-use pre-auth key for it, stored in a Secret in `tenant-<name>` whose name is recorded in `status.preAuthKeySecret`.

#### Scenario: Pre-auth key issued
- **WHEN** the instance is bootstrapped
- **THEN** a pre-auth key Secret exists in `tenant-<name>`, `status.preAuthKeySecret` names it, and a tailscale client can join `https://<t>.know-me.tools` with that key

### Requirement: Idempotent reconcile
Reconciling an already-provisioned Tenant, including after an operator restart, MUST NOT create additional users, pre-auth keys, API keys or Secrets.

#### Scenario: Operator restart
- **WHEN** the operator restarts and reconciles a Ready Tenant
- **THEN** the tenant's user, pre-auth key Secret and admin key are unchanged and no new key is created

### Requirement: Secrets are never exposed
The system MUST NOT write API keys, pre-auth keys or database passwords to Tenant status, Kubernetes events or operator logs; status SHALL reference Secrets by name only.

#### Scenario: Status and logs inspected
- **WHEN** Tenant status, events and operator logs are searched for the admin key and pre-auth key values
- **THEN** neither value is found

### Requirement: Tenant readiness
A Tenant SHALL report `Ready=True` only when its database, instance, verified admin key and pre-auth key Secret are all in place, with status hostname `<t>.know-me.tools` and an ipv4Prefix inside `100.64.0.0/10`.

#### Scenario: Tenant create converges
- **WHEN** Tenant `alpha` is applied on a cluster with the operator installed
- **THEN** `kubectl get tenant alpha -o json` shows `Ready=True`, hostname `alpha.know-me.tools`, an ipv4Prefix inside `100.64.0.0/10`, and `preAuthKeySecret` set

#### Scenario: Reserved tenant never Ready
- **WHEN** a Tenant named `derp` is applied
- **THEN** admission rejects it and no instance is created

### Requirement: Tenant instance network exposure
Tenant instance pods SHALL accept ingress only from the Gateway data plane and the operator on the HTTP port, and from the monitoring namespace on the metrics port, and MUST NOT accept ingress from other tenant namespaces.

#### Scenario: Other tenant blocked
- **WHEN** a pod in `tenant-bravo` connects to alpha's headscale Service
- **THEN** the connection is refused or times out

### Requirement: Per-tenant metrics
Each tenant metrics Service SHALL expose headscale metrics and carry label `tenant=<name>`; the optional monitoring component SHALL select only Services carrying the `tenant` label.

#### Scenario: Scrape tenant metrics
- **WHEN** each tenant's metrics Service is scraped
- **THEN** the response contains `headscale_` metrics and the Service has label `tenant=<name>`

#### Scenario: Non-tenant Service not selected
- **WHEN** a Service without the `tenant` label exists in the cluster
- **THEN** the monitoring selector does not select it
