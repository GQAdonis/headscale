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
