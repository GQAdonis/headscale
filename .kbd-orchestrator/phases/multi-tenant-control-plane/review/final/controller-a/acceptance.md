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
# Spec Delta: tenant-database

## Purpose

Gives each tenant its own Postgres role and database on a shared, operator-supplied server, with credentials confined to the tenant's namespace.

## ADDED Requirements

### Requirement: Admin credentials by reference
The operator SHALL read Postgres admin connection settings only from a Secret named in its configuration, and MUST NOT accept admin credentials inline in manifests, flags or the Tenant resource.

#### Scenario: Missing admin Secret
- **WHEN** the configured admin Secret does not exist
- **THEN** each Tenant reports `DatabaseReady=False` with a reason naming the missing Secret reference, and no database is created

### Requirement: Per-tenant role and database
For each Tenant the system SHALL ensure a login role and a database both named `hs_<name>` (hyphens mapped to underscores), with the role owning the database and holding no superuser, create-database or create-role privilege. Provisioning MUST be idempotent.

#### Scenario: First reconcile
- **WHEN** Tenant `team-a` is reconciled for the first time
- **THEN** role `hs_team_a` and database `hs_team_a` exist and the role owns the database

#### Scenario: Repeated reconcile
- **WHEN** the same Tenant is reconciled again or the operator restarts
- **THEN** no error occurs, no second role or database is created, and the stored password still authenticates

### Requirement: Connect restricted to the owning role
Each tenant database MUST have `CONNECT` revoked from `PUBLIC`, so that no other tenant's role can connect to it.

#### Scenario: Cross-tenant connection denied
- **WHEN** alpha's role tries to connect to database `hs_bravo`
- **THEN** Postgres rejects the connection with a permission error

#### Scenario: Denial is role-specific
- **WHEN** the admin role connects to `hs_bravo`
- **THEN** the connection succeeds

### Requirement: Injection-safe identifiers
The provisioner MUST quote every SQL identifier and literal through the driver's quoting functions and MUST reject any derived identifier that does not match `hs_[a-z0-9_]+`.

#### Scenario: Unexpected identifier refused
- **WHEN** the provisioner is called with an identifier containing a quote or semicolon
- **THEN** it returns an error without executing any SQL

### Requirement: Tenant database credential Secret
The system SHALL store the tenant database connection settings and a random password of at least 32 bytes of entropy in a Secret named `headscale-db` in `tenant-<name>`, and MUST NOT write the password to logs, events or Tenant status.

#### Scenario: Secret written to tenant namespace only
- **WHEN** Tenant `alpha` is provisioned
- **THEN** Secret `headscale-db` exists in `tenant-alpha`, no copy exists in any other tenant namespace, and operator logs and the Tenant status contain no password

### Requirement: Database readiness
The system SHALL set a `DatabaseReady` condition on the Tenant: `True` after the role, database, revoke and Secret all succeed, otherwise `False` with a reason, and SHALL requeue on failure.

#### Scenario: Postgres unavailable
- **WHEN** the Postgres server is unreachable during reconcile
- **THEN** `DatabaseReady` is `False`, the Tenant is not Ready, and the reconcile is retried later

### Requirement: Dev Postgres overlay
`deploy/overlays/dev` SHALL run a single Postgres StatefulSet whose admin Secret is generated at install time by `controlplane/hack/dev-secrets.sh`; the repository MUST NOT contain that Secret's data.

#### Scenario: Dev overlay renders without credentials
- **WHEN** `kustomize build deploy/overlays/dev` runs
- **THEN** it succeeds and contains a Postgres StatefulSet and no Secret with `data` or `stringData`
# Spec Delta: tenant-routing

## Purpose

Routes each tenant hostname under `know-me.tools` over TLS to that tenant's headscale instance, including the Tailscale control-protocol upgrade, without ever reaching another tenant.

## ADDED Requirements

### Requirement: Per-tenant route
For each Tenant the system SHALL create exactly one route in `tenant-<name>` that matches hostname `<name>.know-me.tools` and forwards to that tenant's headscale Service.

#### Scenario: Route created
- **WHEN** Tenant `alpha` is reconciled
- **THEN** an HTTPRoute in `tenant-alpha` exists with hostname `alpha.know-me.tools` and a backend of alpha's Service, attached to the shared Gateway

### Requirement: Control protocol upgrade passes through
Requests to `/ts2021` carrying `Upgrade: tailscale-control-protocol` SHALL be upgraded end to end to the tenant instance, so a stock Tailscale client can register through the Gateway.

#### Scenario: Client registers through the Gateway
- **WHEN** a tailscale client runs `tailscale up --login-server https://alpha.know-me.tools` with alpha's pre-auth key
- **THEN** the client registers and appears as online in alpha's `/api/v1/node`

#### Scenario: Upgrade unsupported
- **WHEN** the routing layer cannot forward the `tailscale-control-protocol` upgrade
- **THEN** the change is reported BLOCKED to the operator and no alternative ingress controller is deployed without operator approval

### Requirement: Wildcard TLS for tenant hostnames
The Gateway SHALL terminate TLS for `*.know-me.tools` with a certificate issued by cert-manager; the dev overlay SHALL use a self-signed CA issuer.

#### Scenario: Dev TLS
- **WHEN** a client that trusts the dev CA connects to `https://alpha.know-me.tools`
- **THEN** the TLS handshake succeeds with a certificate valid for `alpha.know-me.tools`

### Requirement: Production issuer template
`deploy/` SHALL include a DNS-01 ClusterIssuer template for the wildcard certificate that references credentials by Secret name only and contains no provider credentials.

#### Scenario: Template renders without credentials
- **WHEN** the production gateway kustomization is built
- **THEN** it renders a DNS-01 ClusterIssuer and contains no Secret data

### Requirement: Host isolation
A request SHALL reach only the instance of the tenant named by its Host; a Host that matches no Tenant MUST NOT reach any tenant instance.

#### Scenario: Correct backend per host
- **WHEN** `GET /health` is sent to `alpha.know-me.tools` and to `bravo.know-me.tools`
- **THEN** each is answered by its own tenant instance

#### Scenario: Unknown host
- **WHEN** a request is sent with Host `nosuch.know-me.tools`
- **THEN** the Gateway returns 404 and no tenant backend receives it

### Requirement: Only tenant namespaces attach routes
The shared Gateway SHALL accept routes only from namespaces labelled as tenant namespaces by the operator, and no route SHALL claim a reserved hostname such as `derp.know-me.tools`.

#### Scenario: Route from a non-tenant namespace
- **WHEN** an HTTPRoute for `alpha.know-me.tools` is created in a namespace without the tenant label
- **THEN** the Gateway does not attach it and traffic to `alpha.know-me.tools` still reaches alpha's instance

#### Scenario: Reserved host not routed
- **WHEN** the Gateway's attached routes are listed
- **THEN** none has hostname `derp.know-me.tools`


# Security remediation specs (operator-approved fix list B1,H1-H3,M1-M7,N1,N4,N7; H2 without deny cache; derper accept flags removed because the pinned derper log.Fatal-s when they trip)
## (c) Remediation specs

### B1 — Narrow operator RBAC
Files: `tenant_controller.go` (markers), new `internal/tenantrbac/doc.go` (markers only), `controlplane/Makefile:31`, `deploy/base/rbac/*`, new `deploy/base/admission/operator-rolebinding-scope.yaml`, `deploy/base/kustomization.yaml`, `internal/controller/stages.go`.
1. ClusterRole `controlplane-operator` keeps only: tenants get/list/watch/update/patch, tenants/status get/update/patch, tenants/finalizers update; namespaces get/list/watch/create/patch (patch fenced by H1 VAP); networkpolicies, deployments, httproutes get/list/watch only; rolebindings create + get/update/patch `resourceNames=controlplane-operator`; clusterroles `bind` `resourceNames=controlplane-tenant-workload`. Remove all cluster-wide secrets/configmaps/services/pvcs/pods/pods-exec and the write verbs on deployments/networkpolicies/httproutes.
2. New ClusterRole `controlplane-tenant-workload` (markers in `internal/tenantrbac/doc.go`; second Makefile line `$(CONTROLLER_GEN) rbac:roleName=controlplane-tenant-workload paths=./internal/tenantrbac/... output:rbac:artifacts:config=$(DEPLOY_DIR)/base/rbac/tenant-workload`): secrets create + get/update/patch `resourceNames=headscale-admin;headscale-db;tenant-preauth`; configmaps create + get/update/patch `headscale-config`; services create + get/update/patch `headscale`; pvcs create + get/update/patch `headscale-data`; apps/deployments create/update/patch; networkpolicies create/update/patch; httproutes create/update/patch; pods get/list; pods/exec create. Add `rbac/tenant-workload/role.yaml` to the kustomization.
3. Namespaced Role in `controlplane-system`: secrets get `resourceNames=postgres-admin`; configmaps create + get/update `resourceNames=tenant-address-ledger`; leases, events as today. Document that renaming `--postgres-admin-secret`/`--ledger-configmap` needs an RBAC overlay.
4. `ensureNamespace` (`stages.go:85-89`): between `ensureNamespaceLabels` and `ensureDefaultDeny`, `ensureTenantRBAC(ctx, nsName, tenant)` upserts RoleBinding `controlplane-operator` in `tenant-<t>` → ClusterRole `controlplane-tenant-workload`, single subject ServiceAccount `controlplane-operator`/<POD_NAMESPACE>, tenant labels. roleRef mismatch → `NamespaceReady=False` reason `RBACConflict`, no auto-repair. Forbidden right after creation → requeueAfter 2s.
5. VAP `controlplane-operator-rolebinding-scope`: rbac/v1 rolebindings CREATE/UPDATE; matchConditions `request.userInfo.username == 'system:serviceaccount:controlplane-system:controlplane-operator'`; validations:
   - `request.namespace.startsWith('tenant-') && has(namespaceObject.metadata.labels) && 'tenancy.know-me.tools/tenant' in namespaceObject.metadata.labels && request.namespace == 'tenant-' + namespaceObject.metadata.labels['tenancy.know-me.tools/tenant']`
   - `object.roleRef.kind == 'ClusterRole' && object.roleRef.name == 'controlplane-tenant-workload'`
   - `size(object.subjects) == 1 && object.subjects[0].kind == 'ServiceAccount' && object.subjects[0].name == 'controlplane-operator' && object.subjects[0].__namespace__ == 'controlplane-system'`
   Binding `validationActions: [Deny]`. `hack/check-deploy.sh` checks kustomize does not namespace the cluster-scoped VAP.
6. Update `role_binding.yaml:1-6` and `tenant_controller.go:131-172` comments; exec now per-namespace (satisfies A1 condition).
Tests: `TestOperatorClusterRoleHasNoNamespacedWrites` (parse generated role.yaml); envtest `TestEnvtest_OperatorRBACScope` with RBAC authorization, generated roles and VAPs, impersonating the SA: Secret in kube-system Forbidden; Deployment in default Forbidden; RoleBinding in kube-system denied by VAP; full reconcile of alpha → Ready. Boundary: R6, R7.

### H1 — Namespace identity and route fence
Files: new `deploy/base/admission/tenant-namespace-identity.yaml`, `deploy/components/gateway/route-hostname-policy.yaml`, `stages.go`, `database.go`.
1. VAP `tenant-namespace-identity` (namespaces CREATE/UPDATE, failurePolicy Fail). Variables: `isOperator` (username as above); `newT`/`oldT` = tenant label on object/oldObject (guard `oldObject != null`); `newUID`/`oldUID` = annotation `tenancy.know-me.tools/tenant-uid`. Validations: `variables.isOperator || (variables.newT == variables.oldT && variables.newUID == variables.oldUID)`; `variables.newT == '' || object.metadata.name == 'tenant-' + variables.newT`; `!variables.isOperator || oldObject != null || object.metadata.name.startsWith('tenant-')`.
2. Route VAP additions (keep hostname rule; CEL escapes `namespace` as `__namespace__`): `request.namespace == 'tenant-' + variables.tenant`; `object.spec.parentRefs.all(p, p.name == 'tenants' && has(p.__namespace__) && p.__namespace__ == 'envoy-gateway-system' && (!has(p.kind) || p.kind == 'Gateway'))`; `!has(object.spec.rules) || object.spec.rules.all(r, !has(r.backendRefs) || r.backendRefs.all(b, (!has(b.kind) || b.kind == 'Service') && (!has(b.__namespace__) || b.__namespace__ == request.namespace) && b.name == 'headscale'))`.
3. Code: `ensureNamespace` stamps annotation `tenancy.know-me.tools/tenant-uid: <tenant.UID>`; adoption requires label == name AND annotation == UID, else `NamespaceConflict`; `tenantDatabasePassword` reuses a stored password only if the Secret's tenant-uid annotation equals the Tenant UID; `DatabaseSecret` and `keySecret` write that annotation (N7).
4. Fix comment `gateway.yaml:11-12` (L10).
Tests: `TestEnsureNamespace_RefusesLabelledNamespaceWithoutUID`; `TestEnsureNamespace_AdoptsMatchingUID`; `TestEnsureDatabase_IgnoresPasswordFromForeignSecret`; envtest `TestNamespaceIdentityPolicy` (non-operator adds label → denied; operator labels tenant-bravo with alpha → denied; operator creates kube-foo → denied; operator creates tenant-alpha label alpha → allowed); `TestRoutePolicy_NamespaceMustMatchLabel`. Boundary: R8, R20.

### H2 — Bound /verify globally
Files: `verify/{fanout.go,cache.go,metrics.go}`, `cmd/operator/main.go`, `deploy/components/derper/deployment.yaml`, `deploy/base/manager/deployment.yaml`.
1. Config: `GlobalInflight` (64, ≥1), `PerSourceRate` (2/s), `PerSourceBurst` (10), `NegativeTTL` (2s, 0–10s), `NegativeSize` (10000); validated.
2. `decide` order: positive cache → negative cache (`cached_deny`) → per-Source limiter (`golang.org/x/time/rate`, LRU-capped, invalid Source shares one bucket; `rate_limited`) → non-blocking acquire on global inflight channel (`overloaded`), released by defer → fan out → store only `ReasonAllDeny` in negative cache; fail-closed denies never cached.
3. Shuffle a copy of targets (`math/rand/v2`) before dispatch.
4. Metric reasons `overloaded`, `rate_limited`, `cached_deny`.
5. Derper `-accept-connection-limit=100 -accept-connection-burst=200` (confirm flags exist at the pinned version).
6. Operator replicas 2 + PDB minAvailable 1; memory limit 512Mi.
Tests: `TestFanout_GlobalInflightDeniesImmediately`; `TestFanout_PerSourceRateLimited`; `TestFanout_NegativeCacheOnlyForAllDeny`; `TestFanout_TargetOrderShuffled`; `TestConfigValidate_NewBounds`. Boundary: R14.

### H3 — Per-tenant Postgres connection budget
Files: `pgprovision/provisioner.go`, `hsconfig/config.go` + goldens, `controller/database.go`, `cmd/operator/main.go`.
1. `--tenant-db-connection-limit` (default 8, ≥2): `CREATE ROLE … CONNECTION LIMIT %d` (integer); lookup selects `rolconnlimit`, `ALTER ROLE … CONNECTION LIMIT %d` on drift.
2. Render `database.postgres.max_open_conns: k-1`, `max_idle_conns: min(2, k-1)` via `hsconfig.Params`.
3. Capacity check before creating a NEW role: `SHOW max_connections`, `SHOW superuser_reserved_connections`, count `pg_roles WHERE rolname LIKE 'hs\_%'`; refuse with `DatabaseRefused` when `(existing+1)*k > max − reserved − 5`. Document sizing.
Tests: `TestEnsure_CreateRoleSetsConnectionLimit`; `TestEnsure_ResetsDriftedConnectionLimit`; `TestRender_PoolBoundedByConnLimit` (golden `max_open_conns: 7`); `TestEnsureDatabase_RefusesBeyondCapacity`; integration `TestIntegration_ConnectionLimitEnforced` (k+1th session SQLSTATE 53300). Boundary: R17.

### M1 — State the real revocation bound
Files: `verify/fanout.go:23-25`, `verify/cache.go:8-13`, `openspec/changes/shared-derp-verify-fanout/design.md:28` (+ spec if it claims the bound), `deploy/components/derper/README.md`. Text: admission is checked only at derper connect; a removed node keeps an established DERP session until it disconnects and may reconnect within the admit-cache TTL (default 10s, max 60s); headscale admits every registered node including expired ones (`hscontrol/handlers.go:180-186`); force re-verification with `kubectl -n controlplane-derp rollout restart deployment/derper`. Test `TestCacheTTLIsTheOnlyCachedBound` (MaxCacheTTL ≤ 60s). Boundary: R4 session-persistence half, recorded as observed/accepted (A4).

### M2 — template1 inheritance and maintenance-DB access
File: `pgprovision/provisioner.go`. `CREATE DATABASE … OWNER … TEMPLATE template0`; `restrictConnect` also runs idempotently `REVOKE CONNECT, TEMPORARY ON DATABASE postgres FROM PUBLIC` and `REVOKE CONNECT ON DATABASE template1 FROM PUBLIC` (skip when admin dbname is not `postgres`, log at V(1)). Document residual catalog visibility. Tests: `TestEnsure_CreatesFromTemplate0`; `TestEnsure_RevokesMaintenanceConnect`; integration `TestIntegration_TenantRoleCannotConnectToPostgresDB` (42501). Boundary: R18.

### M3 — No mint on DB failure; revoke replaced keys
Files: `controller/adminkey.go`, `headscaleapi/client.go`, `internal/fakeheadscale/fakeheadscale.go`. `Client.Ready(ctx)` = unauthenticated `GET /health` (200 ⇒ DB reachable, `hscontrol/handlers.go:256-286`); on 401, if not Ready → `InstanceUnreachable`, no mint; record `oldID` (12-hex segment of `hskey-api-<id>-<secret>` or 7-char legacy prefix); after the new key verifies, `ExpireAPIKey(oldID)` via `/api/v1/apikey/expire`; persist annotations `tenancy.know-me.tools/admin-key-id` and, until expiry succeeds, `admin-key-pending-expire`; retry on later reconciles. Tests: `TestEnsureAdminKey_401WhileDBDown_NoMint`; `TestEnsureAdminKey_ReplacementExpiresOldKey`; `TestEnsureAdminKey_PendingExpireRetried`. Boundary: R12/R19.

### M4 — Bind the database to the Tenant UID
Files: `pgprovision/provisioner.go`, `controller/database.go` (`Ensure(ctx, name, password, ownerUID)`). Before `ensureRole`, if the DB exists read `pg_catalog.shobj_description(oid,'pg_database')`; unless exactly `tenancy.know-me.tools/tenant-uid=<uid>` return `ErrForeignDatabase` (→ `DatabaseRefused`, permanent) without touching the role. After create, `COMMENT ON DATABASE <ident> IS $1` (simple protocol, uid validated as UUID). Tests: `TestEnsure_RefusesDatabaseWithOtherUID_RoleUntouched`; `TestEnsure_StampsUIDOnCreate`; `TestEnsure_AcceptsSameUID`; integration equivalent. Boundary: R16.

### M5 — Observable any-admit-wins (A2 accepted)
`verify/fanout.go`, `verify/metrics.go`: `call` returns (tenant, outcome); on admit increment `controlplane_verify_tenant_admits_total{tenant}`; log admitting tenant + key prefix at V(0); update comment `metrics.go:41`. Test `TestFanout_CountsAdmitPerTenant`. Boundary: SC-7(b) also asserts per-tenant admits ≥ 2 for alpha and bravo.

### M6 — Harness evidence gaps (with N5)
Files: `hack/e2e/lib/common.sh`, `run.sh`, `lib/bringup.sh`, `lib/scenarios.sh`, `hack/spike-ts2021/run.sh`. `redact()`: replace `\S+` with `[^\s"\\,]+` for PGPASSWORD/TS_AUTHKEY/Bearer; add `s/hskey-(api|auth|client|oauthtok)-[0-9a-f]{12}-[0-9a-f]{64}/hskey-[REDACTED]/g`; `register_secret` also registers unwrapped base64; redact `attempted` in `part()`; in `finish()` before `rm -rf "${WORK}"`, redact every regular file under RUN_DIR except `dev-ca.crt`, then `grep -rIlF -f "${WORK}/secrets" "${RUN_DIR}"` and the hskey shape grep — any hit → OVERALL=FAIL with file list, recorded as `evidenceScan` in e2e.json; register superuser and every tenant DB password up front; spike uses `--from-file` from a 600 temp file and its `*.yaml` join the redaction loop. Test `hack/e2e/lib/redact_test.sh` via `make test-e2e-lib` (four key shapes, base64 secret, `"PGPASSWORD=abc","x":1` stays valid JSON, planted file fails the scan). Boundary: R10/R21.

### M7 — Harden the operator namespace
Files: `deploy/base/manager/networkpolicy.yaml`, `deploy/base/manager/config.yaml` → configMapGenerator, `deploy/base/kustomization.yaml`, RBAC (B1 point 3). `default-deny` (Ingress+Egress) in controlplane-system plus `controlplane-operator-egress`: kube-dns 53 UDP/TCP; controlplane-postgres `app.kubernetes.io/name=postgres` 5432; namespaces with tenant label + pods `app.kubernetes.io/name=headscale` 8080; API server via overlay-supplied ipBlock 6443/443. Metrics :8080 ingress only from `tenancy.know-me.tools/metrics-scraper=true` namespaces (L9); probes :8082 open. `configMapGenerator: [{name: controlplane-operator-config, literals: [headscale-image=], options: {immutable: true}}]`; harness overlay uses `behavior: replace`. Tests: check-deploy asserts default-deny and immutable ConfigMap; `TestOperatorRoleSecretsNamed`. Boundary: R1 extended.

### N1 — Bound tenant responses and reconcile time
`instance.go:121-128`, `headscaleapi/client.go:40-43` (`limitBodyTransport{max: 1<<20}`), `tenant_controller.go:175` (Reconcile timeout 2m), `adminkey.go:166` (Exec 30s), `pgprovision/admin.go` RuntimeParams statement_timeout 30s, lock_timeout 10s. Tests under N1.

### N3 — Security checks in the boundary
After a contract revision, add SEC-1..SEC-8 to `run.sh` via `run_scenario`, each with oracle and negative control, mapping to R1, R6/R7, R8/R20, R9, R12/R19, R14, R17/R18, R21.

### N4 — Registry and digest provenance
`bringup.sh:77` `--port "127.0.0.1:${REGISTRY_PORT}"`; `build_push` takes the local RepoDigests entry for `localhost:${REGISTRY_PORT}/${name}@`, fails if absent or different from `registry_digest`; record both in `images-built.jsonl`; upstream pins recorded `pinnedBy: tofu-tag`.

## (d) Boundary runtime checks
