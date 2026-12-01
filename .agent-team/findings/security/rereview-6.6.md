# Re-review 6.6 — security remediations (6e7ae92d harness, 541c28d9 operator/deploy)

Author: security-reviewer (claude-opus-5-5, separate context), 2026-11-12. Read-only; nothing built or run (VLBV). Judged against review-6.4.md section (c), contract 42a0762c, and approved deviations (no deny cache for H2; SEC-2 namespace patch judged by admission dry-run; VAP rule 3 for CREATE and UPDATE). Saved by the lead.

## Verdicts

| ID | Verdict | Remaining |
|---|---|---|
| B1 | PARTIAL | Roles, bindings and rolebinding-scope VAP match the spec (`deploy/base/rbac/role.yaml:7-88,90-133`, `rbac/tenant-workload/role.yaml:7-89`, `role_binding.yaml:20-43`, `admission/operator-rolebinding-scope.yaml:22-58`; `check_rendered.py:131-151` catches namespaced VAPs). Remains NB1. |
| H1 | CLOSED | Namespace VAP (`tenant-namespace-identity.yaml:37-65`), route VAP (`route-hostname-policy.yaml:52-71`), UID adoption (`stages.go:95-119`). Label trust for Postgres NP, allowedRoutes and operator egress is now sound because only the operator sets tenant labels on `tenant-<t>`. `metrics-scraper` unfenced (accepted LOW). Filters unconstrained (NL2). |
| N7 | CLOSED | `database.go:224-230, 282-289`; `adminkey.go:445-455`. |
| H2 | CLOSED (approved deviation) | `fanout.go:253-292`, `limiter.go`, derper accept flags (`components/derper/deployment.yaml:76-77`, flags confirmed in pinned derper), replicas 2 + PDB + 512Mi. Runtime proof weak (NM5). |
| H3 | CLOSED | `provisioner.go:211-252`, `ownership.go:128-148`, golden `max_open_conns: 7`. Minor capacity-count race (not filed). |
| M1 | CLOSED | `fanout.go:25-36`, derper README, design.md. |
| M2 | CLOSED | `provisioner.go:262, 310-315`; `database.go:138-141`. |
| M3 | CLOSED in code; runtime proof missing | `adminkey.go:146-206`; SEC-5 does not prove it (NH1, NM4). |
| M4 | CLOSED, robustness defect | Owner check before `ensureRole` (`provisioner.go:137-148`); non-atomic stamp (NM1). |
| M5 | CLOSED | `fanout.go:382-385`. |
| M6/N5 | CLOSED | `common.sh:43-59`, `run.sh:242-270, 415-428`, `bringup.sh:388-395, 498-508`, `spike-ts2021/run.sh:94-101`, `redact_test.sh`. |
| M7 | CLOSED | `manager/networkpolicy.yaml`, `bringup.sh:280-303, 319-330`. |
| N1 | CLOSED | `headscaleapi/client.go:76-137`, `tenant_controller.go:235-247`, `adminkey.go:351-357`. |
| N4 | CLOSED | `bringup.sh:79-104, 145-166`. |
| N6 | CLOSED except restore_sec7 (NB2) | |

Regression sweep: no missing RBAC for any client call; informers only for Tenants, Namespaces, NetworkPolicies, Deployments, HTTPRoutes (cluster-wide list/watch granted); exec SPDY fallback needs only `create`; operator egress covers DNS, Postgres, tenant :8080, API server. Gap: `TestEnvtest_OperatorRBACScope` uses uncached clients, so manager start-up under the new RBAC is proven only at the boundary.

## New / regressed findings

- **NB1 — BLOCKING.** Namespace VAP doesn't constrain Pod Security labels; operator keeps `namespaces patch/create` and `deployments` writes in tenant namespaces → patch `tenant-*` to `enforce=privileged`, run a privileged hostPath pod, read node credentials → cluster-admin. SEC-2 only dry-runs kube-system/default. Fix: validation `!variables.isOperator || (has(object.metadata.labels) && 'pod-security.kubernetes.io/enforce' in object.metadata.labels && object.metadata.labels['pod-security.kubernetes.io/enforce'] == 'restricted')` (optionally pin enforce-version latest); envtest case; SEC-2 dry-run privileged patch of tenant-alpha refused by tenant-namespace-identity.
- **NB2 — BLOCKING for the boundary.** `restore_sec7` (`security.sh:648-650`) and cleanup (`:838`) delete Tenants with `--wait=true --timeout=300s`, but the deletion-guard finalizer is never removed (`tenant_controller.go:212-216, 297-311`) → restore fails, RESTORE_FAILED → overall FAIL (`run.sh:233-236`). Fix: patch finalizers to null before delete, or leave the Tenants and restore only the canary/hs_sec7f objects; non-waiting delete.
- **NH1 — HIGH.** SEC-5(a) cannot fail: scaling Postgres to 0 makes `ensureDatabase` fail first, so `ensureAdminKey` never runs (`tenant_controller.go:140-149`, `provisioner.go:123-126`). Fix: make only hs_alpha unavailable (`ALTER DATABASE hs_alpha ALLOW_CONNECTIONS false` + terminate alpha sessions, restored via restore_push), poke twice, assert `AdminKeyReady=False/InstanceUnreachable` and unchanged key list.
- **NM1 — MEDIUM.** `CREATE DATABASE` and `COMMENT ON DATABASE` are separate (`provisioner.go:262-264`); empty comment refused (`ownership.go:106-111`) → an interruption leaves the tenant permanently DatabaseRefused; pre-change databases/namespaces are refused after upgrade. Fix: stamp the role first (`COMMENT ON ROLE`), accept an unstamped DB only when owned by that role carrying this UID, then stamp; document the upgrade path.
- **NM2 — MEDIUM.** tenant-workload `services create/update` allows externalIPs/LoadBalancer/NodePort/ExternalName (CVE-2020-8554 class; public :9090). Fix: VAP on services in tenant-labelled namespaces: `object.spec.type == 'ClusterIP' && !has(object.spec.externalIPs)`.
- **NM3 — MEDIUM.** SEC-1 passes on any exec/curl failure (`security.sh:156,159,162`); SEC-2 patch passes on any non-zero exit (`:228-230`); RoleBinding accepts any "forbidden" (`:240-241`). Fix: require curl exit 7/28 with a `curl:` stderr line (and prove the oracle pod can make an HTTP request); grep `tenant-namespace-identity`; grep `controlplane-operator-rolebinding-scope`.
- **NM4 — MEDIUM.** SEC-5(b) expires the key itself then asserts it expired (`security.sh:501, 531`). Fix: write a key with the stored id and a wrong secret (old key stays live), poke, require old id listed expired and new key live.
- **NM5 — MEDIUM.** SEC-6 floods from one Source (all `rate_limited` after burst 10); the ping uses pre-established DERP sessions. Fix: start/restart a fresh alpha client during the flood and require its DERP ping; multiple flood pods or a raised per-source-rate phase requiring `overloaded` to rise; record both reasons separately.
- **NL1 — LOW.** per-source 2/s burst 10 can deny clients behind one NAT reconnecting together (e.g. after the M1 derper restart). Document or raise burst.
- **NL2 — LOW.** Route VAP ignores filters (requestMirror backendRef, extensionRef, backendRef filters) → mirror decrypted `/api/v1` traffic. Fix: require `!has(r.filters)` (and no backendRef filters).
- **NL3 — LOW.** Cluster-wide deployments get/list/watch exposes inline env credentials in other Deployments. Document.
- **NL4 — LOW.** SEC-6 negative control requires counters exactly 0 since start (`security.sh:579-583`); earlier bursts cause false FAIL. Use deltas / baseline before SC-7.
- **NL5 — LOW.** SEC-7 template1 canary only meaningful for hs_sec7c; label the observation.
- **NL6 — LOW.** Base operator egress hard-codes Postgres in controlplane-postgres; document overlay for external Postgres.

## Boundary must still prove

1. Renders: VAPs and bindings not namespaced by kustomize.
2. Manager start-up under new RBAC: 2 replicas Ready, informers synced, no Forbidden; alpha/bravo Ready via per-namespace RoleBinding; exec works with create only.
3. SEC-1 (A5): kube-router enforces ingress and egress incl. API-server ipBlock (with NM3 fix).
4. SEC-2 incl. privileged-PSA dry-run on tenant-alpha refused (NB1).
5. SEC-3 refusals attributed; binding restored.
6. SEC-5 with NH1 and NM4 fixes.
7. SEC-6 with NM5 fix; operator RSS and restarts recorded.
8. SEC-7 incl. NB2 fix.
9. SEC-8 clean scan; planted-file control flags exactly three files.
10. SC-7 with two operator replicas: admits from either replica; per-tenant admits ≥2 summed; non-leader's first Tenant list within the 4s deadline.
11. Run hygiene: restores PASS, cleanup PASS, registry loopbackOnly, digestsMatch for every built image.
