# Security review 6.4 — multi-tenant control plane at HEAD d9a1e326

Author: security-reviewer (claude-opus-5-5, context separate from builders), 2026-11-11. Read-only review of controlplane/**, deploy/**, controlplane/hack/e2e/**, and hscontrol where tenants rely on core behaviour. Saved by the lead from the reviewer's report.

Bottom line: every fix-list finding (B1, H1–H3, M1–M7) holds at HEAD; M2's rationale and L5 were wrong/overstated and L6 needed correction. New: 1 HIGH (N3), 3 MEDIUM (N1, N4, N7), 4 LOW (N5, N6, N8, N9). The threat-model gate ("R1–R6 and R10 pass") cannot be met by the current harness (no R1, R6–R9, R12, no evidence scan).

## (a) Threat-model findings re-checked

| ID | Verdict | Evidence / notes |
|---|---|---|
| B1 | Holds, worse than stated | `deploy/base/rbac/role.yaml:17-26` cluster-wide create configmaps/pvcs/pods/exec/secrets/services; `:27-36` namespaces create/patch; `:54-65` named Secrets get/patch/update anywhere; `:76-108` deployments/httproutes/networkpolicies writable everywhere; bound by `role_binding.yaml:7-18` (comment `:1-6` stale). Deployments create in kube-system → run as any SA; namespaces patch → strip PSA; pods/exec → read mounted tokens. Rationale `tenant_controller.go:131-136` covers exec only. |
| H1 | Holds | Label-only checks: `gateway.yaml:47-54`; VAP `route-hostname-policy.yaml:23-39` never compares request.namespace with `tenant-<label>` nor constrains parentRefs/backendRefs; adoption `stages.go:68-75`; Postgres NP `overlays/dev/postgres/networkpolicy.yaml:41-51`; metrics NP `workload/networkpolicy.go:205-216`. Longer PathPrefix wins; wildcard cert makes clients trust attacker `/key`. See N7. |
| H2 | Holds | `verify/fanout.go:176-178, 220-223, 246`; `server.go:65-73`; `lister.go:57`; 256Mi `manager/deployment.yaml:99-104`; derper no accept limits `components/derper/deployment.yaml:54-70`. |
| H3 | Holds | `provisioner.go:16, 135, 149`; `hsconfig/config.go:223-225`; headscale default 10 (`hscontrol/types/config.go:617-618`); dev max_connections 100. |
| M1 | Holds | `verify/fanout.go:23-25`, `verify/cache.go:8-13`; derper verifies at connect only; headscale admits expired registered nodes (`hscontrol/handlers.go:180-186`). |
| M2 | Changed | Revoking CONNECT doesn't stop enumeration (shared catalogs readable from hs_<t>). Real vector: template1 poisoning — `CREATE DATABASE … OWNER` (`provisioner.go:169`) copies template1; on PG ≤14 PUBLIC has CREATE on template1.public; no server-version check. Dev postgres:17 not exploitable. |
| M3 | Holds | `adminkey.go:96-111`; 401 on DB error `hscontrol/api/v1/api.go:151-153`; old key never expired; 90d `instance.go:42`. |
| M4 | Holds + ordering bug | `provisioner.go:122-194`; `ensureRole` runs before `ensureDatabase` (`:104-108`), so the role password is reset even when a fix would refuse the DB. |
| M5 | Holds | `fanout.go:282-284`; no tenant label `verify/metrics.go:41, 67-75`. |
| M6 | Changed: largely mitigated | Keys via stdin/files and `redact()` (`hack/e2e/lib/common.sh:34-49, 292-314`; `bringup.sh:393-402`). Gaps in N5. |
| M7 | Holds | No default-deny/egress (`manager/networkpolicy.yaml:1-9, 18-19`); namespace-wide Secret get (`role.yaml:155-160`); unscoped ConfigMap create/get/update (`:140-147`); mutable image ConfigMap (`manager/deployment.yaml:72-76`). |
| L1 | Holds | `instance.go:121-128` no CheckRedirect; also unbounded bodies (N1). |
| L2 | Holds | `instance.go:350-389`. |
| L3 | Holds | `pgprovision/admin.go:48`; `dev-secrets.sh:34`. |
| L4 | Holds | Tags not digests in Dockerfiles; operator `:dev`. Harness pins what it uses (see N4). |
| L5 | Partly wrong | tsweb `/debug/*` uses loopback/CGNAT gate, but `/debug/statsviz` uses `protectedDebugHandler` which also admits RFC1918 (`hscontrol/debug.go:29-52`) — reachable from any pod admitted to :9090 (runtime stats only, LOW). `/debug/config` hides DB password (`types/config.go:221`). CGNAT risk concrete on EKS custom networking. |
| L6 | Holds with correction | Secret holds a used key until expiry (`preauth.go:75-76`); a live join key exists only from mint until first use. |
| L7–L11 | Hold | Unchanged. |

## (b) New findings

- **N3 — HIGH (blocks certification):** harness lacks the security evidence the gate requires. `run.sh:361-378` runs SC-1..SC-11 only; no `auth can-i`, no cross-namespace NetworkPolicy probes, no operator :8081 probe from non-derper pods, no squatting attempt, no CIDR check, no evidence scan, no Postgres-stop test. If kube-router does not enforce NetworkPolicy, SC-1..SC-11 can all pass on application-level isolation while A5's condition (R1) is unmet. Fix: add SEC-1..SEC-8 (section d) as recorded checks with oracle and negative control — requires a contract revision (operator-owned).
- **N1 — MEDIUM:** one compromised tenant instance can crash or stall the shared operator. Generated client `io.ReadAll` (`gen/client/v1/client.gen.go:5011`); operator client has no body cap/CheckRedirect (`instance.go:121-128`, `headscaleapi/client.go:40-43`); no reconcile deadline; exec stream unbounded (`adminkey.go:166-171`, `podexec/exec.go:100`); Postgres without statement/lock timeouts (`pgprovision/admin.go:53,152`); `--max-concurrent-reconciles` 2. Multi-GB `/api/v1/health` body OOMs the 256Mi operator (which also serves /verify → all tenants fail closed); a hanging `apikeys create` pins workers. Fix: `io.LimitReader` 1 MiB transport wrapper, `CheckRedirect: http.ErrUseLastResponse`, Reconcile timeout 2m, Exec 30s, `statement_timeout=30s`, `lock_timeout=10s`. Tests: `TestAPIClientRejectsOversizedBody`, `TestMintAdminKeyExecTimeout`.
- **N4 — MEDIUM:** harness image provenance can be substituted. Registry created with `--port ${REGISTRY_PORT}` (k3d defaults host to 0.0.0.0; plain HTTP, no auth) (`bringup.sh:77`); digest read back from the tag after push (`bringup.sh:111-121`) → LAN race deploys an attacker operator image recorded as built from this tree. `--keep` leaves it open; upstream pins are TOFU (`bringup.sh:146-155`); Helm charts version-pinned only (`:167-173`). Fix: bind `127.0.0.1`, take digest from local push/RepoDigests and compare with registry digest, record `pinnedBy: tofu-tag`.
- **N7 — MEDIUM (fix with H1):** adoption trusts pre-existing objects: `tenantDatabasePassword` reuses a stored password and re-asserts it on the role (`database.go:181-183` → `provisioner.go:154`); `upsert` adopts pre-existing ConfigMap/PVC/Service/Deployment/HTTPRoute (`instance.go:264-302`), PVC never updated (`:344-348`). A squatter sets bravo's DB password or supplies the PVC holding bravo's Noise key. Fix: H1 spec plus require `tenancy.know-me.tools/tenant-uid` annotation matching Tenant UID before reusing a stored password.
- **N5 — LOW:** evidence redaction gaps: raw `cp` into RUN_DIR (`scenarios.sh:43,162,434,459,470`; `bringup.sh:89,175`) contradicting `common.sh:15-16` (no secret found in them today); `attempted` unredacted (`common.sh:211`); greedy `\S+` regexes corrupt JSONL (`common.sh:46-47`); no post-run scan; bravo/sc8/superuser DB passwords not registered; spike passes a pre-auth key on argv (`spike-ts2021/run.sh:90`) and its yaml evidence skips redaction (`bringup.sh:192`).
- **N6 — LOW:** client/SC-6 probe pods run as root (`manifests/client.yaml:15-55`, `sc6-probe.yaml:13-46`); `e2e-clients` lacks PSA label (`harness.yaml:22-27`); key Secrets leak on early-return/abort (`bringup.sh:413-418`, `scenarios.sh:274-275`). SC-7 abort fails closed (not insecure) but restore isn't in the EXIT trap.
- **N8 — LOW:** Gateway-wide `requestTimeout: 0s` (`components/gateway/backendtrafficpolicy.yaml:34-36`) applies to non-upgraded requests; bounded only by 15m stream idle (`clienttrafficpolicy.yaml:27-30`). Document or move to a `/ts2021` route-level policy.
- **N9 — LOW:** reconcile amplification via `tenantForObject` (`tenant_controller.go:325-332`), limited by `managed-by` cache filters (`cmd/operator/main.go:432-438`). Note only.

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

| ID | Check | Proves | Harness at d9a1e326 |
|---|---|---|---|
| R1 | From tenant-bravo debug pod and e2e-clients: headscale.tenant-alpha:8080/health and :9090/metrics fail; POST controlplane-verify:8081/verify from e2e-clients fails. Control: scraper toolbox reaches :9090; derper reaches :8081 | A5, M7 | No |
| R2 | Alpha keys rejected by bravo | SC-6 | Yes |
| R3 | Alpha role denied on hs_bravo; admin allowed | SC-11 | Yes |
| R4 | Derper refuses when /verify unreachable and unregistered keys; deleted node's existing session after 15s recorded (expected to persist, A4) | SC-7, M1 | Partial |
| R5 | No bravo keys in alpha netmap; alpha→bravo ping fails | SC-4/5 | Yes |
| R6 | `auth can-i --as=system:serviceaccount:controlplane-system:controlplane-operator` create secrets/deployments/pods-exec, patch namespaces, get secrets/headscale-admin in kube-system and default → no; in tenant-alpha → yes for needed verbs; RoleBinding in kube-system as SA → VAP denied | B1 | No |
| R7 | (only while B1 unfixed) manual SA-token Secret populated on k3s 1.35 | T1 | No |
| R8 | Namespace `evil` labelled tenant=alpha denied by Namespace VAP; with that binding absent, `/ts2021` route for alpha host in `evil` denied by route VAP; operator's own route accepted | H1 | No |
| R9 | Pod/service/node CIDRs outside 100.64.0.0/10; `/debug/nodestore` 403 from toolbox and externally on derper; `/debug/statsviz` from toolbox recorded (LOW) | L5 | No |
| R10/R21 | finish() evidence scan: no registered secret (plain/base64) nor hskey shape under the run folder; status/events clean; planted file fails | M6 | No |
| R11 | Envoy forwards tailscale-control-protocol; no plaintext DERP on derper :80 | SC-1, SC-7 | Partial |
| R12/R19 | Postgres stopped 30s: no new admin key minted; after forced 401 the old key is listed expired | M3 | No |
| R13 | Image digests recorded, local == registry | L4, N4 | Partial |
| R14 | 300 concurrent fresh-key derpprobe connections: operator stays under limit with no restart; overloaded/rate_limited rises; alpha-c1→alpha-c2 DERP ping still succeeds | H2 | No |
| R15 | Registry bound to 127.0.0.1 only | N4 | No |
| R16 | Reused name with foreign-UID DB → DatabaseRefused, role password unchanged | M4 | No |
| R17 | k+1 sessions as alpha's role → 53300; bravo stays Ready | H3 | No |
| R18 | Alpha role → `postgres` DB denied; canary object planted in template1 absent from hs_bravo | M2 | No |

Certification gate: B1, H1–H3, M1–M7 fixed as specified; R1, R2, R3, R5, R6, R8, R10/R21, R12, R14, R17 PASS; R4 and R9 recorded against A4 and L5. N1 and N4 should be fixed before the certifying run (N4 affects provenance integrity of that run).
