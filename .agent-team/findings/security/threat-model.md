# Tenant-isolation threat model — multi-tenant headscale control plane

Task: OpenSpec `tenant-isolation-acceptance` task 6.3.
Author: security-reviewer (claude-opus-5-5, context separate from the builders), 2026-11-11. Saved verbatim in substance by the lead; the lead independently confirmed B1 against `deploy/base/rbac/role.yaml` (cluster-wide `create` on configmaps/pvcs/pods/exec/secrets/services, deployments create/update/patch, namespaces patch, bound by a ClusterRoleBinding).
Reviewed at: branch `mtcp/multi-tenant-control-plane`, commits dcbeebca, 8ff8316b, 3ee1d956, 1a4b1db5, 5e841bab.
Status: pre-boundary (VLBV). Findings come from reading code and manifests; runtime claims are listed in section 6.

Result: 1 BLOCKING, 3 HIGH, 7 MEDIUM, 11 LOW.

## 1. Scope and assumptions

In scope: `controlplane/**`, `deploy/**`, `openspec/changes/*` specs and designs, the adopted contract (requiredSafetyChecks, SC-4..SC-7, SC-11). Context only: `hscontrol/**` (each tenant runs an unmodified headscale built from this tree).

Assumptions:
1. Only cluster administrators create Tenants; `TenantSpec` is empty (`controlplane/api/v1alpha1/tenant_types.go:135`), so the creator controls only the name. No tenant self-service API.
2. A tenant is a set of Tailscale clients plus whoever holds its admin or pre-auth key; tenants hold no Kubernetes credentials.
3. The CNI enforces NetworkPolicy (k3s kube-router). Load-bearing and unconfirmed (R1).
4. Postgres is operator-supplied and shared; the operator holds a superuser (decision 3a).
5. The derper is public on its LoadBalancer (`deploy/components/derper/service.yaml:17-18`); the tenant Gateway is public on :443.

Attackers: A-ext (Internet, no credentials); A-node (enrolled node in tenant X, incl. stolen device); A-tenant-pod (RCE in tenant X's headscale pod or malicious tenant image); A-ns (in-cluster user who can create/label namespaces and workloads, not cluster-admin); A-op (compromised operator pod or ServiceAccount token); A-mon (pod in a namespace carrying the monitoring label).

## 2. Assets

| ID | Asset | Location |
|---|---|---|
| AS1 | Tenant admin API key | Secret `tenant-<t>/headscale-admin` (`controller/adminkey.go:31-34`) |
| AS2 | Tenant pre-auth key | Secret `tenant-<t>/tenant-preauth` (`controller/preauth.go:20-34`) |
| AS3 | Tenant DB password | Secret `tenant-<t>/headscale-db` (`controller/database.go:240-258`) |
| AS4 | Postgres superuser credentials | `controlplane-system/postgres-admin`, `controlplane-postgres/postgres-superuser` (`hack/dev-secrets.sh:96-116`) |
| AS5 | Tenant DB contents | DB `hs_<t>` |
| AS6 | Tenant Noise private key | PVC `headscale-data` (`hsconfig/config.go:42-46`) |
| AS7 | Wildcard TLS key `*.know-me.tools` | `envoy-gateway-system/tenant-wildcard-tls` (`components/gateway/gateway.yaml:35-42`) |
| AS8 | derper TLS key; relay availability | `controlplane-derp/derp-tls` |
| AS9 | Operator ServiceAccount token (cluster-admin-equivalent today, see B1) | operator pod |
| AS10 | Address ledger and `headscale-image` setting | ConfigMaps in `controlplane-system` |
| AS11 | Tailnet membership and traffic metadata | headscale instances, derper |

## 3. Trust boundaries

```
                Internet (A-ext, tenant clients A-node)
          |  TB1: TLS :443 (*.know-me.tools)       |  TB2: TLS :443/:80, STUN :3478
          v                                         v
 +-----------------------------+         +------------------------------+
 | envoy-gateway-system        |         | controlplane-derp            |
 | Envoy "tenants" (shared,    |         | derper (1 replica, public)   |
 | wildcard cert AS7)          |         | -verify-client-url, fail-open=false
 +-------------+---------------+         +--------------+---------------+
   TB3: Host-routed HTTP :8080 (plain)     TB4: POST /verify :8081 (plain, NetworkPolicy-only auth)
               |                                        |
 +-------------v----------------+        +--------------v---------------------------+
 | tenant-<t> (default-deny)    |<-------| controlplane-system (NO default-deny,    |
 | headscale pod (no SA token)  | TB5:   | unrestricted egress)                     |
 |  :8080 /ts2021 /api/v1       | Bearer | operator: reconciler + /verify fan-out   |
 |        /verify /key          | plain  | ClusterRole => see B1                    |
 |  :9090 /metrics /debug       | HTTP + | reads postgres-admin (AS4)               |
 |  unix socket (local trust)   | TB6:   +----+------------------+------------------+
 +------+-----------------------+ pods/exec    | TB7: Kubernetes API |  TB8: Postgres superuser
        | TB9: Postgres 5432 (tenant role)      v                     v
        +------------------------------> +---------------------------------------+
                                         | controlplane-postgres (default-deny)  |
                                         | one server, hs_<t> DB + role per tenant|
                                         +---------------------------------------+
 TB10: namespace labels (tenancy.know-me.tools/tenant, managed-by, metrics-scraper)
       consumed by Gateway allowedRoutes, VAP, Postgres NetworkPolicy, metrics policy, adoption check
 TB11: monitoring namespaces -> tenant :9090
```

## 4. Threats

| ID | STRIDE | Component | Scenario | L | I | Existing control | Rec |
|---|---|---|---|---|---|---|---|
| T1 | E | Operator RBAC | A-op creates Secret `headscale-admin` of type service-account-token in kube-system for a privileged SA, reads it back by name → cluster-admin token | M | H | none (`role.yaml:17-26`, `:54-65`) | B1 |
| T2 | E | Operator RBAC | A-op creates/updates any Deployment cluster-wide, patches any Namespace's PSA labels, rewrites any NetworkPolicy/HTTPRoute | M | H | none (`role.yaml:27-36, 76-108`) | B1 |
| T3 | E/I | pods/exec | A-op execs into any pod with a shell | M | H | create-only; reconciler targets labelled tenant pod (`adminkey.go:196-218`) | A1 |
| T4 | S/T | Namespace labels | A-ns labels namespace `evil` as tenant alpha; HTTPRoute for alpha host with `/ts2021`,`/key` passes allowedRoutes+VAP and wins on specificity → MITM of alpha control plane, pre-auth key capture | L-M | H | label-only (`gateway.yaml:43-54`; `route-hostname-policy.yaml:30-39`) | H1 |
| T5 | E/I | Namespace adoption | A-ns pre-creates `tenant-bravo` with tenant label and own RoleBinding; operator adopts and writes AS1-AS3 | L-M | H | label check only (`controller/stages.go:68-75`) | H1 |
| T6 | D | /verify fan-out | A-ext floods derper with fresh keys; each is an uncached deny × N tenant calls; no global bound; operator (256Mi) OOMs → all tenants fail closed and reconciliation stops | M | H | per-call timeouts, body caps, 4s deadline | H2 |
| T7 | D | Postgres | one tenant pod or ~9 busy tenants (max_open_conns 10 × tenants vs max_connections 100) exhaust connections → other tenants NotReady, dropped from /verify | M | H | none (`provisioner.go:16`; `hsconfig/config.go:223-225`) | H3 |
| T8 | E | Shared derper | compromised tenant answers Allow:true for every key → open relay | L | M | fail-closed on errors only | M5/A2 |
| T9 | I | Shared derper | alpha node probes bravo node keys via DERP (presence oracle, queue flooding); payload encrypted, dropped | L | L | other tenants' keys absent from netmap (SC-4) | L7/A3 |
| T10 | E | Relay revocation | deleted/expired node keeps existing derper session (verify only at connect; headscale admits expired nodes, `handlers.go:191-193`); cache-TTL bound claims are wrong | M | M | 10s admit cache | M1 |
| T11 | I | Postgres | tenant role connects to `postgres`/`template1` (PUBLIC CONNECT) and enumerates roles/DBs/sessions | M | L-M | revoke only on own DB (`provisioner.go:207-221`) | M2 |
| T12 | S/R | Admin key | DB error → headscale 401 (`api/v1/api.go:151-153`) → operator mints new 90d key; old one never revoked | M | M | mint only on 401 | M3 |
| T13 | I/E | DB name reuse | re-created Tenant adopts existing `hs_<t>` and inherits old nodes/keys | L-M | H | none (`provisioner.go:122-194`) | M4 |
| T14 | I | Evidence | harness records argv/stdout incl. keys into evidence/e2e.json | H | L-M | harness not yet written | M6 |
| T15 | E/T | Operator namespace | no default-deny/egress; Role gets all Secrets; mutable `headscale-image` ConfigMap swaps every tenant's image | L | H | restricted PSA | M7 |
| T16 | I | Public routes | `PathPrefix /` exposes `/verify`, `/api/v1`, `/api/v2`, OpenAPI on every tenant host; node-key ownership oracle; no rate limit | M | L | upstream parity; Bearer on API | L8/A9 |
| T17 | I | Operator HTTP client | operator client follows redirects (`instance.go:121-128`) → blind SSRF; URL echoed into status | L | L-M | Bearer stripped cross-host | L1 |
| T18 | T/I | Drift detection | tenant Service edited (e.g. ExternalName) keeping spec-hash annotation; operator sends Bearer to attacker | L | M | needs tenant-ns write | L2 |
| T19 | I | Postgres TLS | sslmode require/disable, no cert verification | L | H | NetworkPolicy | L3 |
| T20 | T | Supply chain | base/runtime images pinned by tag; operator image `:dev`; derper pseudo-version | L | H | headscale image must be digest | L4 |
| T21 | I | Debug endpoints | headscale/derper `/debug` gated by CGNAT 100.64/10 allowlist (`hscontrol/debug.go:25-51`); exposed if pod/node CIDR is in that range | L | M | monitoring label selector | L5 |
| T22 | S | Pre-auth key | a live single-use join key always exists (re-minted every 24h) | L | M | single-use, non-ephemeral | L6/A7 |
| T23 | I | Secret hygiene | keys via logs/status/events/errors/exec output | L | H | adequate in code (podexec, headscaleapi, pgprovision scrubbing, names-only status, key prefixes) | R10 |
| T24 | S | Cross-tenant creds | alpha key presented to bravo | L | H | separate processes and DBs | R2/SC-6 |
| T25 | I | Tailnet isolation | cross-tenant netmap entries/routes | L | H | separate instances, disjoint prefixes, server_url/base_domain rule, `ts` reserved | R5/SC-4/SC-5 |

## 5. Findings by severity

### BLOCKING

**B1. Operator ClusterRole is cluster-admin-equivalent beyond what decision 1a accepted.** Decision 1a accepted cluster-wide `pods/exec` create only (`add-tenant-operator-foundation/design.md:37`). The generated ClusterRole, bound cluster-wide (`deploy/base/rbac/role_binding.yaml:8-18`), also grants: `secrets create` everywhere plus get/update/patch on Secrets named `headscale-admin|headscale-db|tenant-preauth` everywhere (mint any SA token, T1); `deployments` create/update/patch everywhere; `namespaces patch` (strip PSA labels, add tenant labels); networkpolicies/httproutes write everywhere; configmaps/services/pvcs create everywhere. The rationale comment (`tenant_controller.go:131-169`) only covers exec; `role_binding.yaml:2-6` comment is stale. Spec "least-privilege ClusterRole" (`tenant-model/spec.md:113-122`) is not met.
Fix: keep cluster-scoped only `namespaces create/get/list/watch`, `tenants*`, `pods get/list` if needed; move namespaced grants (Secrets, ConfigMaps, Services, PVCs, Deployments, NetworkPolicies, HTTPRoutes, pods/exec) into ClusterRole `controlplane-tenant-workload` bound per tenant namespace by RoleBinding at namespace creation (needs `rolebindings create` + `bind` on that role name); optionally a VAP denying operator-SA writes outside `tenant-*`; narrow the operator-namespace Role Secret `get` to `resourceNames: [postgres-admin]`. Not acceptable as-is under decision 1a.

### HIGH

**H1. Namespace labels are the only tenant identity/ownership proof.** allowedRoutes (`gateway.yaml:47-54`), the VAP (`route-hostname-policy.yaml:23-39`, never checks namespace name), adoption (`controller/stages.go:55-75`), Postgres ingress (`overlays/dev/postgres/networkpolicy.yaml:41-51`) and metrics policy (`workload/networkpolicy.go:205-216`) trust labels any namespace owner can set. Route hijack (T4) and namespace squatting (T5). Fix: VAP also requires `namespaceObject.metadata.name == 'tenant-' + tenant`, constrain parentRefs/backendRefs; a Namespace VAP so only the operator SA sets those labels and only on `tenant-<value>`; adoption requires an operator-written UID annotation. HIGH (not BLOCKING) only because A-ns is outside the stated tenant model.

**H2. /verify fan-out has no global bound (unauthenticated amplification).** Derper ingress open (`components/derper/networkpolicy.yaml:31-38`), no accept limits (`deployment.yaml:54-70`); denies never cached (`verify/fanout.go:176-177, 221-223`); per-decision semaphore only (`fanout.go:246`; `server.go:65-73`); 256Mi operator (`manager/deployment.yaml:99-104`) shares the process with the reconciler; design promises a worker limit (`design.md:26`); name-ordered targets starve late tenants (`lister.go:57`). Fix: global semaphore/token bucket with immediate deny when saturated; bounded short negative cache or per-Source rate limit; derper accept limits; separate Deployment or replicas>1; per-tenant circuit breaker; randomized target order.

**H3. Shared Postgres has no per-role connection limit.** No `CONNECTION LIMIT` (`pgprovision/provisioner.go:16, 135, 149`); pool size not rendered (`hsconfig/config.go:223-225`; headscale default 10, `hscontrol/types/config.go:617-618`); dev `max_connections=100`. Fix: `ALTER ROLE … CONNECTION LIMIT k`; render `max_open_conns <= k`; size and document capacity; SC-11-style k+1 check.

### MEDIUM

- **M1. Relay revocation not bounded by cache TTL** (`verify/fanout.go:23-25`, `verify/cache.go:8-13`, `design.md:28`; derper verifies only at connect; `handlers.go:191-193`). Fix: correct docs/spec; accept explicitly or evict at derper; R4 runtime check.
- **M2. Tenant roles keep CONNECT on `postgres`/`template1`** (`provisioner.go:207-221`). SC-11 oracle won't catch it. Fix: revoke from PUBLIC or document; extend SC-11.
- **M3. Any 401 mints a new 90-day admin key; old one never revoked** (`adminkey.go:96-121`; `instance.go:42`; `api/v1/api.go:151-153`). Fix: distinguish DB-down from bad key before minting; expire the previous key via the unix socket after replacement; shorter default.
- **M4. Database/role adopted on name reuse** (`provisioner.go:122-194`; `database.go:181-183`; `tenant_controller.go:38-39, 264-278`). Fix: record Tenant UID via `COMMENT ON DATABASE` and refuse adoption on mismatch.
- **M5. One tenant instance can open the shared relay** (`fanout.go:282-284`). Fix: accept (A2) with a per-tenant admit metric (`verify/metrics.go:67-75` has no tenant label), or require a second signal.
- **M6. Credentials can enter evidence** (contract `adopted-contract.json:56, 143`). Fix: pass keys via files/stdin; redact `hskey-`, `Bearer`, key-shaped strings; grep evidence (R10).
- **M7. Operator namespace under-protected** (no default-deny/egress, `manager/networkpolicy.yaml:1-9, 18-19`; namespace-wide Secret get, `role.yaml:156-160`; mutable image ConfigMap, `manager/deployment.yaml:72-76`, writable by the operator, `role.yaml:140-147`). Fix: default-deny + explicit egress; resourceNames; image under kustomize control or immutable ConfigMap.

### LOW

- L1. Operator→tenant client follows redirects (`instance.go:121-128`); set `CheckRedirect: http.ErrUseLastResponse` as `verify/fanout.go:136-141` does.
- L2. Spec-hash drift check trusts the annotation (`instance.go:350-389`); also compare type/selector/ports/externalName and Deployment image/SA/containers.
- L3. Postgres TLS does not verify (`pgprovision/admin.go:48`; `dev-secrets.sh:32-34`); require verify-full outside dev.
- L4. Images pinned by tag (`controlplane/Dockerfile:7,17`; `hack/derper/Dockerfile:24,26,30`; `postgres:17.6-alpine`; operator `:dev`); pin digests, record derper provenance.
- L5. Debug access depends on the CGNAT gate (`hscontrol/debug.go:25-51`); confirm CIDRs (R9).
- L6. A join credential always exists (`preauth.go:42-56`); accept (A7) or mint on demand.
- L7. Cross-tenant DERP presence oracle/unsolicited frames, no payload exposure; accept (A3).
- L8. Public `/verify` and `/api/v1` on tenant hosts (`workload/httproute.go:90-96`); optionally exclude `/verify`, add rate limit.
- L9. Operator metrics :8080 and probes :8082 open to all pods, unauthenticated (`manager/networkpolicy.yaml:31-35`); restrict or use secure serving.
- L10. Gateway comment wrong about wildcard matching one label (`gateway.yaml:11-12`); VAP compensates; fix comment.
- L11. Short reserved-name list (`naming/naming.go:33`; CRD CEL `tenant_types.go:204`); acceptable while only admins create Tenants.

Controls that look sound in code (need runtime proof): fixed exec command and output-free errors (`adminkey.go:47-54, 155-194`; `podexec/exec.go:97-112`); strict key parsing (`adminkey.go:42, 59-76`); client-side SCRAM and identifier validation (`provisioner.go:66-117`; `credentials.go:17, 55-99`); no SA token in tenant pods (`workload/deployment.go:63-64`); restricted PSA on tenant namespaces (`stages.go:25-38`); default-deny with drift repair (`stages.go:126-172`); verify body caps, strict key regex, no redirects/proxy, deadline below derper's 5s (`verify/protocol.go:35-101`; `fanout.go:79-96, 125-142`); `-verify-client-url-fail-open=false` (`components/derper/deployment.yaml:70`); prefix and server_url safety (`hsconfig/safety.go`).

## 6. Runtime confirmation at the boundary

| ID | Check | Maps to |
|---|---|---|
| R1 | CNI enforces NetworkPolicy: tenant-bravo pod cannot reach headscale.tenant-alpha:8080/9090; non-derper pod cannot reach operator :8081 | SC-5, SC-7, SC-11 prerequisite |
| R2 | alpha pre-auth key rejected by bravo; alpha admin key 401 at bravo; bravo's own succeed | SC-6 |
| R3 | alpha role denied on hs_bravo, admin succeeds; record alpha role access to `postgres`/`pg_roles` (M2) and connection counts (H3) | SC-11 |
| R4 | derper refuses when /verify unreachable and for unregistered keys; deleted node's existing DERP session after >10s (M1) | SC-7 |
| R5 | no bravo keys in alpha netmap; alpha→bravo fails over DERP | SC-4, SC-5 |
| R6 | `kubectl auth can-i --as=system:serviceaccount:controlplane-system:controlplane-operator` for create secrets/get secrets/headscale-admin/update deployments/patch namespace/create pods/exec in kube-system — "yes" today (B1), must be "no" after fix | security review |
| R7 | manually created service-account-token Secret is still populated on the target k8s version (confirms T1) | B1 |
| R8 | VAP rejects tenant-alpha route for bravo host; namespace `evil` labelled tenant=alpha with `/key` route attaches today (H1), rejected after fix | tenant-routing spec |
| R9 | pod/service/node CIDRs outside 100.64.0.0/10; `/debug/` returns 403 from monitoring pod and externally on derper | L5 |
| R10 | grep evidence/e2e.json and operator/headscale logs for key patterns finds nothing; Tenant status and Events clean | M6, T23 |
| R11 | Envoy forwards `Upgrade: tailscale-control-protocol`; no plaintext `/derp` on derper :80 | SC-1, SC-7 |
| R12 | Postgres stopped ~30s: does `/api/v1/health` return 401 with a valid key and does the operator re-mint? list API keys after | M3 |
| R13 | operator, derper, headscale, postgres image digests recorded | L4 |

## 7. Accepted-risk candidates (operator decision required)

| ID | Risk | Suggested position |
|---|---|---|
| A1 | Cluster-wide pods/exec create + pods get/list (decision 1a) | Accept only with the B1 narrowing (moving exec into the per-tenant RoleBinding removes it) |
| A2 | Any-admit-wins lets a compromised tenant open the shared relay (M5) | Accept for MVP with per-tenant admit metric |
| A3 | Cross-tenant DERP presence oracle, no payload exposure (L7) | Accept |
| A4 | Revocation lag (cache + non-re-verified sessions) (M1) | Accept only once docs/spec state the real bound |
| A5 | Plaintext in-cluster HTTP for admin Bearer and /verify, NetworkPolicy as authentication | Accept, conditional on R1 |
| A6 | 90-day admin key, no rotation schedule | Accept only with M3 revoke-on-replace |
| A7 | Live 24h single-use pre-auth key always present (L6) | Accept |
| A8 | Operator holds Postgres superuser (decision 3a) | Accept |
| A9 | Public /verify, /api/v1, API docs on tenant hosts (L8) | Accept, or exclude /verify from the route |
| A10 | Shared wildcard cert and Envoy fleet for all tenants | Accept (design) |

Certification gate: the phase cannot certify until B1 is fixed or explicitly accepted, and R1–R6 and R10 pass at the boundary. H1–H3 should be fixed before certification or explicitly accepted with a dated owner.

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
