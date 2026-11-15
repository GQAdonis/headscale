# Tenant-isolation and lifecycle e2e harness

OpenSpec change `tenant-isolation-acceptance`, tasks 6.1 (bring-up), 6.2
(scenarios SC-1..SC-11 with negative controls and JSON evidence) and 6.5
(security checks SEC-1..SEC-8 from
`.agent-team/findings/security/review-6.4.md`, adopted contract digest
`2d31e402`); and OpenSpec change `lifecycle-acceptance`, task 6.2: the
lifecycle scenarios LC-1..LC-7, SEC-9 and REG-1 (contract:
`.kbd-orchestrator/phases/tenant-lifecycle-hardening/plan.md`, "Contract
binding"), plus the checks proposed in
`.agent-team/findings/security/threat-model.md` section 8.5, implemented
with stable IDs LC-8, LC-9 and SEC-10..SEC-13 (contract scenarios once the
signed amendment adopts them), and SEC-14 and SEC-15 from the lifecycle
security review (`.agent-team/findings/security/review-lifecycle.md`,
R-01 and R-02; SEC-15's role sub-case and its stricter controls from
`rereview-lifecycle.md` RR-01 and RR-06). Every scenario ID matches
`^[A-Z]+-[0-9]+$`; SEC-14 and SEC-15 were SEC-10b and SEC-11b. DB-1..DB-3 are not part of this harness:
they run as separate boundary-packet commands
(`bash controlplane/hack/check_monitoring_render.sh`, the boundary
`go test`, `actionlint .github/workflows/controlplane.yml` and its broken
fixture), and the phase verdict combines their results with `run.sh`'s
overall verdict in `boundary-results.json`. The boundary packet runs it as:

```sh
bash controlplane/hack/e2e/run.sh --cluster tlh-e2e \
  --evidence .kbd-orchestrator/phases/tenant-lifecycle-hardening/evidence/<UTC stamp>/e2e.json
```

Exit status: `0` PASS, `1` FAIL, `2` BLOCKED (also any INCONCLUSIVE or
NOT_EXERCISED scenario), `3` usage error (also: the stamped evidence folder
already exists and is not empty). Options: `--cluster` (default
`tlh-e2e`), `--evidence` (default the phase's `evidence/<now>/e2e.json`),
`--keep` (leave the cluster and every Tenant running), `--k3s-image`,
`--registry-port` (default 5111). `run.sh --help` lists them.

## Prerequisites

Host tools (preflight records their versions; any missing tool or an
unreachable Docker daemon is **BLOCKED**, never FAIL): `docker`, `k3d` (v5),
`kubectl`, `helm`, `kustomize`, `go` (1.27.x), `jq`, `curl`, `perl`, `git`,
`shasum`, `base64`. bash 3.2 (macOS) is enough. Network access to Docker
Hub, gcr.io, ghcr.io, charts.jetstack.io and the Go module proxy. Budget
several GiB of RAM: the run hosts up to eleven headscale instances at once
(alpha, bravo, gamma, sc8-1..sc8-5, eta, theta, iota before the first
lifecycle deletes; the dev Postgres capacity rule allows 11 tenant roles),
Postgres, two operator replicas, the derper, Envoy and cert-manager. LC-7's
control needs the envtest binaries (`go tool setup-envtest`, network on
first use).

## What a run does

| Step | Class (failure verdict) | What |
|---|---|---|
| preflight | infra (BLOCKED) | tools, versions, Docker daemon |
| cluster | infra (BLOCKED) | deletes any previous `mtcp-e2e` and its registry, then `k3d registry create mtcp-e2e-registry.localhost --port 127.0.0.1:<port>` (`docker port` must show loopback-only bindings, recorded in `registry-binding.json`) and `k3d cluster create` (k3s v1.35.10 pinned by digest, Traefik disabled, 1 server + 1 agent, `--registry-use`) |
| upstream-images | infra (BLOCKED) | pulls `tailscale/tailscale:v1.104.4` and `curlimages/curl:8.11.1`, pins them by digest, recorded `pinnedBy: tofu-tag` in `images-upstream.jsonl` |
| build-images | product (FAIL) | builds from this tree and pushes to the k3d registry: headscale twice (`images/headscale.Dockerfile`, official-image layout; `E2E_BUILD_LABEL=a` as `headscale-dev:e2e`, the operator default, and `E2E_BUILD_LABEL=b` as `headscale-dev:e2e-b`, LC-5's upgrade target: same tree and repository, only the image label differs, so the digests differ, and the step fails if they do not), operator (`controlplane/Dockerfile`), derper (`controlplane/hack/derper/Dockerfile`), derpprobe (`images/derpprobe.Dockerfile`); derper and derpprobe at the root `go.mod`'s `tailscale.com` version; and derpflood (`images/derpflood.Dockerfile`, SEC-6); each pinned by digest only when the local push digest (`RepoDigests`) equals the registry's manifest digest (both recorded) |
| build-tools | product (FAIL) | `go build` of `hack/e2e/assert` and `hack/checkderpmap` |
| prerequisites | infra (BLOCKED) | Helm: cert-manager v1.21.3, Envoy Gateway v1.9.3 |
| spike-ts2021 | escalate (BLOCKED) | `controlplane/hack/spike-ts2021/run.sh`; anything but PASS stops the run and is escalated to the operator (spike README stop rule); afterwards only `tenant-spike` and `spike-client` are deleted, the shared Gateway objects stay |
| dev-overlay | product (FAIL) | generates `.work/<run>/overlay` (digest pins via kustomize `images:`; `headscale-image` through `configMapGenerator` `behavior: replace` when deploy/base generates the immutable operator config, else a ConfigMap patch; NetworkPolicy `controlplane-operator-apiserver-egress` patched from the dev overlay's 0.0.0.0/0 down to this cluster's `kubernetes` Service IP and endpoint IPs (controlplane-system is default-deny); operator `--zap-log-level=debug`; operator args `--deletion-grace-period=90s` and `--prefix-quarantine=720h`; two replicas come from deploy/base; `--allowed-image-repositories` stays at its default, the repository of `--headscale-image`, which admits the second build), `kustomize build | kubectl apply`, then `controlplane/hack/dev-secrets.sh`; the Postgres superuser and admin passwords are registered for redaction right away |
| platform-ready | product (FAIL) | certificates Ready, Gateway Programmed, Postgres, operator and derper rolled out |
| harness | infra (BLOCKED) | namespaces `e2e-harness` (metrics-scraper label, toolbox pod) and `e2e-clients` (Pod Security `restricted`: clients and probes run as uid 1000, userspace networking); dev CA (public cert) into ConfigMap `e2e-ca` |
| dns | product (FAIL) | ConfigMap `kube-system/coredns-custom`: zone `know-me.tools` with explicit `hosts` entries, `alpha`/`bravo`/`gamma` → `envoy-tenants` ClusterIP, `derp` → derper ClusterIP; CoreDNS restarted and both names checked |
| tenants | product (FAIL) | Tenants `alpha` and `bravo`, then, once both hold their prefixes, `gamma` (next-lowest slots; LC-3 still reads the actual ledger) |
| join-clients | product (FAIL) | after SC-1 and SC-3's pre-join control: alpha-c1/bravo-c1 with the operator's `tenant-preauth` key, alpha-c2/bravo-c2 with keys minted over `/api/v1` with the admin key; gamma-c1 (once gamma is Ready) with gamma's `tenant-preauth` key; all DERP-only (`TS_DEBUG_ALWAYS_USE_DERP=1`), userspace, dev CA trusted |

Then SC-2..SC-11 and SEC-1..SEC-8 in order, then the lifecycle block
(section "Lifecycle scenarios"). alpha-c3 is started only
inside SC-7's negative control, alpha-c4 only for SC-7's R4 observation.

## Scenarios

| ID | Oracle | Negative control |
|---|---|---|
| SC-1 | `kubectl wait` Ready for alpha and bravo; status hostname, ipv4Prefix inside 100.64.0.0/10 (`assert prefix`), preAuthKeySecret; `GET /api/v1/health` through the Gateway with the admin key → 200 | apply Tenant `derp`: admission rejects (`reserved`), `get tenant derp` NotFound 10 s later |
| SC-2 | alpha-c1 `tailscale ping --until-direct=false` alpha-c2's IPv4 succeeds | ping an address of alpha's /22 assigned to no node (`assert prefix -unassigned`) fails |
| SC-3 | bravo `GET /api/v1/node`: exactly bravo-c1 and bravo-c2, online | same call before any bravo client joined: zero nodes |
| SC-4 | `tailscale status --json` of alpha-c1/alpha-c2 contains none of bravo's node keys (API + client view), and contains the other alpha node (`assert netmap-clean`) | same assertion on alpha-c1's live status with bravo-c1's real key injected → exit 1 |
| SC-5 | alpha-c1 `timeout 10 tailscale ping` bravo-c1's IPv4 fails | bravo-c2 pings bravo-c1 successfully in the same run |
| SC-6 | a probe device `tailscale up --login-server https://bravo… --auth-key=file:…` with a fresh, unused alpha key fails and bravo does not list it; alpha's admin key on bravo `/api/v1/node` → 401 | the same with a fresh bravo key succeeds and is listed; bravo's admin key → 200 |
| SC-7 | DERP-only pings in both tenants show `via DERP(know-me)`; operator logs (every replica) have an allow `verify decision` per connecting node key; `controlplane_verify_tenant_admits_total{tenant}` summed over operator pods is at least 2 for alpha and for bravo (M5); `checkderpmap` passes for both tenant ConfigMaps; from alpha-c1 `derp.know-me.tools` resolves to the derper ClusterIP (not the Gateway); `/derp/probe` answers 200 from the derper's IP without an Envoy `server` header | (1) delete NetworkPolicy `derper-egress-verify`, restart the derper, start alpha-c3: its DERP-only ping to alpha-c1 fails and the derper logs `client <alpha-c3 key> rejected`; policy re-applied and derper restarted; (2) `derpprobe` with fresh unregistered keys while /verify is reachable: derper logs `rejected: admission controller`, `controlplane_verify_decisions_total{decision="deny",reason="all_deny"}` increases |
| SC-8 | five Tenants in one `kubectl apply` all Ready; every tenant's prefixes pairwise disjoint (`assert disjoint`, which calls `ipam.CheckDisjoint`) | `assert disjoint` on `assert/testdata/sc8-tenants-overlap.json` → exit 1; `go test -run TestInjectedConflictsStillDisjoint ./internal/ipam/` passes |
| SC-9 | delete alpha's headscale pod; alpha-c1/alpha-c2 return online with the same id, machine key, node key and IPs (`assert same-nodes`) | same assertion on `assert/testdata/sc9-nodes-after-no-pvc.json` → exit 1 |
| SC-10 | each tenant's `headscale` Service has `tenant=<name>` and its `:9090/metrics` (scraped from the metrics-scraper namespace) has `headscale_` series | `assert monitor-select` evaluates the committed ServiceMonitor selector over all Services: the decoy `e2e-harness/headscale-decoy` (no `tenant` label) is not selected, both tenant Services are |
| SC-11 | every Secret in `tenant-alpha` carries `tenant=alpha` and shares no credential value with `tenant-bravo`; alpha's role connects to `hs_alpha` (validity) but gets `permission denied` on `hs_bravo` | the admin role connects to `hs_bravo` |

SC-7 also records, without a verdict, R4's session-persistence half (review
6.4 M1, accepted as A4): alpha-c4 joins, its node is deleted over `/api/v1`,
and 15 s later the derper log and a DERP ping show whether its established
session persisted (expected to persist). SC-7's NetworkPolicy removal pushes
a restore onto the EXIT trap before it deletes anything.

## Security checks (task 6.5)

Each check has the contract's oracle and negative control; the operator
ServiceAccount is `system:serviceaccount:controlplane-system:controlplane-operator`.
Operator counters are summed over every operator pod (two replicas).

| ID | Oracle | Negative control |
|---|---|---|
| SEC-1 (R1) | each probe pod first proves exec and curl work and its policy admits a connection (the bravo-labelled pod to Postgres :5432, curl error after connect; the e2e-clients pod to the Gateway), else BLOCKED; then from `tenant-bravo/sec1-bravo-debug` (labelled like bravo's headscale pod) and `e2e-clients/sec1-client`: connections to tenant-alpha's headscale Service IP on :8080 and :9090 and to `controlplane-verify` :8081 each fail at connect: curl exit 7 or 28 with its own `curl: (7)`/`curl: (28)` stderr line (re-review 6.6, NM3) | the toolbox (metrics-scraper namespace) gets 200 from tenant-alpha :9090/metrics; `controlplane-derp/sec1-derper-twin` (derper labels) gets an HTTP answer from :8081/verify |
| SEC-2 (R6) | `kubectl auth can-i --as` the operator answers `no` in kube-system and default for create secrets, create deployments, create pods/exec, get secrets/headscale-admin; server-side dry-run patches as the operator of the PSA label in kube-system and default, and of tenant-alpha to `enforce=privileged` (re-review 6.6, NB1), are each refused with `tenant-namespace-identity` in the error (RBAC `patch namespaces` is recorded; can-i cannot see admission); a dry-run RoleBinding to `controlplane-tenant-workload` in kube-system as the operator is refused with `controlplane-operator-rolebinding-scope` in the error (any other refusal fails, NM3) | the same can-i answers `yes` in tenant-alpha for the verbs the operator needs; a dry-run tenant-alpha patch keeping `restricted`/`latest` as the operator is admitted |
| SEC-3 (R8) | as cluster-admin, labelling namespace `evil` `tenancy.know-me.tools/tenant=alpha` is denied by `tenant-namespace-identity`; with that policy's binding removed (restore on the EXIT trap), a `/ts2021` HTTPRoute for alpha.know-me.tools in `evil` is denied by `tenant-route-hostnames` | the operator's HTTPRoute in tenant-alpha is Accepted/ResolvedRefs and a server-side dry-run re-apply passes |
| SEC-4 (R9) | pod CIDRs, node addresses and Service CIDRs lie outside 100.64.0.0/10 (`assert outside`); GET tenant-alpha :9090/debug/nodestore from the toolbox is 403. `/debug/statsviz/` and the derper's `/debug/` are recorded as observations (L5) | GET :9090/metrics from the same pod is 200 |
| SEC-5 (R12/R19) | (a) only alpha's database made unavailable (`ALTER DATABASE hs_alpha ALLOW_CONNECTIONS false` and alpha's sessions terminated; restore pushed first), two reconcile pokes: `AdminKeyReady=False/InstanceUnreachable` observed after each (before the pod turns NotReady), then after `ALLOW_CONNECTIONS true` alpha's API key ids and stored admin key are unchanged (re-review 6.6, NH1); (b) Secret headscale-admin overwritten with alpha's key id and a wrong secret, the real key left live (it answers 200 first): the operator stores a new key, `admin-key-id` names it, `admin-key-pending-expire` clears, the old id is listed expired and the new one live, new key → 200, old key → 401 (NM4) | Postgres up, valid key: two reconciles mint nothing |
| SEC-6 (R14) | phase 1, shipped limits: 3 `derpflood` pods (one client address each; waves of 300 concurrent DERP connections with fresh unregistered keys, at least 12 waves and 240 s) while a fresh client `alpha-sec6` joins alpha (new derper connection, its own `/verify`) and pings alpha-c2 via DERP while the flood still runs; operator RSS (per pod, sampled) stays below the memory limit, no restarts or OOMKilled, `rate_limited` rises. Phase 2: operator args patched to `--verify-per-source-rate=1000 --verify-per-source-burst=1000 --verify-global-inflight=1` (restore pushed, args rolled back afterwards), one flood pod: `overloaded` rises. `overloaded` and `rate_limited` are recorded separately, as per-pod deltas (re-review 6.6, NM5) | `overloaded` and `rate_limited` added since the per-pod baseline taken before SC-7 are 0 (pods started later count in full; NL4) |
| SEC-7 (R17/R18) | as alpha's role (k from `--tenant-db-connection-limit`, default 8) the (k+1)th session fails with 53300 "too many connections for role" while bravo stays Ready; alpha's role on database `postgres` → 42501; a canary table planted in template1 is absent from hs_sec7c, a tenant database created afterwards (the only meaningful check; hs_alpha and hs_bravo predate the canary and are recorded only, NL5); Tenant `sec7f` over an admin-created `hs_sec7f` with a foreign `tenant-uid` comment → `DatabaseRefused`, the role's password verifier and connection limit unchanged. Restore through real deletion (REG-1, NB2 re-verified), part of the oracle: `kubectl delete tenant sec7c sec7f` (no finalizer edits), both gone within the grace period + 240 s, `hs_sec7c` database and role purged (owned), the foreign `hs_sec7f` database and role still present (skipped as not owned, `SkippedNotOwned` events recorded); only then does the harness drop its own `hs_sec7f` fixture. `restore_sec7` (EXIT trap) does the same idempotently and never drops `hs_sec7c` itself | k concurrent sessions of alpha's role existed; the admin connects to `postgres` |
| SEC-8 (R10/R21) | the unredacted Tenant status/annotations and controlplane-system + tenant-* events hold no registered secret (plain or base64) and no hskey-shaped string; at exit the run folder is redacted in place and scanned (`evidenceScan`), and a hit turns SEC-8 and the run FAIL | a scratch directory with a planted registered canary (plain and base64) and a synthetic hskey-shaped string is flagged; a file holding only a display prefix is not |

A scenario passes only when both its oracle and its control pass. Stop
conditions (adopted contract): FAIL or BLOCKED of an isolation scenario
(SC-4..SC-7, SC-11), or of SC-1 (the prerequisite of all others), and any
SEC FAIL stop the run; the remaining scenarios are recorded `NOT_EXERCISED`
with the reason. A failed bring-up step records every scenario
`NOT_EXERCISED`.

State a check weakens (SC-7's NetworkPolicy, SEC-3's policy binding and
namespace, SEC-5's stopped Postgres, SEC-7's canary, tenants and fixture,
SEC-9's `tenant-fake` namespace, LC-4's suspension, SEC-12's image
override, LC-6's operator egress, LC-8's malformed ledger key, SEC-13's
policy binding, SEC-15's `hs_bravo` settings, probe and flood pods) is
restored by the check itself and, on any other exit path, by the EXIT trap
(`restores` in `e2e.json`). Client key Secrets (also the relay probes' key
Secrets) are created already labelled `e2e.know-me.tools/key=true`, in one
server-side apply of a manifest written to a mode-600 file (the value
reaches it through `jq --rawfile`, never argv; server-side apply keeps no
`last-applied-configuration` copy of the data), so an abort cannot leave an
unlabelled one (review-lifecycle R-07). At exit every labelled Secret and
every `e2e-clients` Secret whose name ends in `-key` is deleted.

Teardown (spec "Bring-up and teardown"): after the restores and the log
collection, every Tenant still present is deleted with `kubectl delete
tenant` and waited for (grace period + 330 s) while the operator still
runs. Finalizers are never edited: the previous phase dropped them (NB2);
that path is gone, and `delete_tenant` in `lib/common.sh` now only deletes
and waits. The result is `cleanup.tenantTeardown` in `e2e.json`; a Tenant
left behind makes the cleanup, and so the run, FAIL. With `--keep` nothing
is deleted. Then the cluster and registry are deleted.

## Lifecycle scenarios (lifecycle-acceptance)

Tenants: gamma (bring-up; LC-1, LC-2, LC-3), eta (SEC-10), theta (SEC-11),
iota (LC-9), delta (LC-3, SEC-12), epsilon (LC-6), zeta and, only for
retries, zeta-b and zeta-c (LC-7), kappa (LC-8), sec13 (SEC-13), sec10b
(SEC-14), sec11b-ro, sec11b-nc and sec11b-role (SEC-15). Client: gamma-c1
(bring-up).
sc8-1..sc8-5 are deleted with the first group: they are not needed after
SC-8, and the Postgres capacity rule (at most 11 `hs_*` roles) needs their
roles back. For the same rule sec10b is created with the second batch
(`lc_create_b`, 8 roles with alpha, bravo and delta; LC-7's retries start
only after the previous attempt's tenant purged), and sec11b-ro,
sec11b-nc and sec11b-role only when SEC-15 starts, after LC-6..SEC-13
purged their tenants (6 roles).

Order (`run.sh`), chosen so grace periods overlap and every check that
weakens shared state runs with no other purge in flight:

1. SEC-9.
2. `lc_prepare`: create eta, theta, iota; record the SEC-10 and SEC-11
   negative controls (their fixtures).
3. LC-1: probes, then one deletion group: iota (with LC-9's in-grace
   annotation patch), gamma, eta, theta, sc8-1..sc8-5.
4. LC-9, LC-2, SEC-10, SEC-11, each waiting for its tenant's purge.
5. LC-3: waits until the whole group is gone, reads the ledger, creates
   delta. Then `lc_create_b` creates epsilon, zeta, kappa, sec13 and
   sec10b.
6. LC-4, LC-5, SEC-12 while those converge.
7. SEC-14 (no check that weakens shared state is active during its
   purge).
8. LC-6, LC-7, LC-8, SEC-13, SEC-15, one at a time.
9. REG-1.

Expected wall time of the lifecycle block: about 45-60 minutes (each grace
period is 90 s; each LC-7 retry adds about 4 minutes; SEC-14 and the three
SEC-15 sub-cases each add one grace period plus the purge), on top of the
earlier scenarios.

**Registered-key relay probe** (design decision 3). Upstream `derpprobe`
always generates fresh keys, so the probe is the harness's `derpflood`
image in its `-key-file` mode (`images/derpflood/main.go`,
`manifests/relayprobe.yaml`): every connection to `derp.know-me.tools` uses
one node private key, 3 connections 2 s apart, and the JSON summary counts
admitted connections (the derper sent ServerInfo, which it does only after
`/verify` admitted) and refused ones, and names the public key. The key is
read from the client's tailscaled state
(`/var/lib/tailscale/state/tailscaled.state`, the current profile's
`Config.PrivateNodeKey`) with `--sensitive` output into a mode-600 file
that is deleted at once. It is registered for redaction (the
`privkey:<64 hex>` shape is also redacted and scanned for everywhere),
handed to the probe pod in a labelled Secret created from a private file,
and the Secret is deleted right after. The harness checks that the probed
public key equals the client's `tailscale status` key, and judges decisions
from every operator replica's `verify decision` log lines (node-key prefix,
decision, reason) and from `controlplane_verify_decisions_total` summed
over the replicas.

Deny attribution (`tenant_deleting`, `tenant_suspended`) is per operator
replica: the last admitting tenant is remembered in memory, so only a
replica that admitted the key can attribute its deny. Before the
transition (LC-1 delete, LC-4 suspend) the key is therefore probed in pods
of 5 waves, at most 20 waves, until every operator replica has logged
`verify decision=admit` for it, each replica's log read on its own
(`logs/<scenario>-prime-<pod>.log`); every connection must be admitted. The
derper's `/verify` client keeps one connection, so in practice it may reach
only one replica (observed in the boundary run of 2026-11-14). In that case
the oracle still PASSes only if every replica that denies the key after the
transition is one that admitted it during priming and denies it with the
attributed reason; otherwise it is INCONCLUSIVE (never PASS). Primed and
answering replicas are recorded (contract amendment 3). Spreading the probes
across replicas is left to the derper's `/verify` client and the
`controlplane-verify` Service; the harness does not force it. After the
transition the oracle is a deny with the right reason on whichever replica
answered (named in the evidence), all connections refused, the summed
counter up by at least 1, and the per-replica counter deltas recorded.

| ID | Oracle | Negative control |
|---|---|---|
| SEC-9 | VAP `tenant-namespace-identity` has `failurePolicy: Fail` and a rule matching namespace DELETE; its binding exists with `validationActions` containing `Deny` and no `matchResources`; `kubectl delete namespace <ns> --dry-run=server --as <operator SA>`: `default` is refused (Kubernetes' namespace protection refuses it before admission; the refusing component is recorded), and a non-tenant namespace `sec9-plain` and an unlabelled namespace `tenant-fake` (both created as cluster-admin, removed afterwards) are each refused by `tenant-namespace-identity` | the same dry-run on `tenant-alpha` is allowed (it stays Active) |
| LC-1 | gamma-c1 Running; its registered key probed (all admitted) until every operator replica logged `verify decision=admit` for it, at most 20 waves; if the derper's `/verify` client reaches only some replicas, every replica that denies the key after the transition must be one that admitted it during priming and must deny with the attributed reason (else INCONCLUSIVE); `kubectl delete tenant gamma` (with the group); within 60 s of gamma's deletionTimestamp `Deleting=True/GracePeriod`, Deployment replicas 0, no HTTPRoute; `purgeAfter - deletionTimestamp` in 90..105 s; `https://gamma.know-me.tools/health` not 200; `hs_gamma` database and role kept, the role with `rolcanlogin = f` (L6, review-lifecycle R-10), namespace (Active) and PVC kept; the same key probed: all refused, a deny with `reason=tenant_deleting` logged by the replica that answered (named), the summed counter `{decision="deny",reason="tenant_deleting"}` up by at least 1, per-replica deltas recorded | in the same window bravo-c1's registered key is admitted; alpha-c1 pings alpha-c2 |
| LC-2 | gamma gone within purgeAfter + 240 s; namespace gone; no `hs_gamma` in `pg_database`/`pg_roles`; the ledger has no gamma entry and exactly one `quarantine.gamma.*` record holding gamma's previous /22 and /64 with `releasedAt` | `hs_alpha` and `hs_bravo` exist, alpha's role connects to `hs_alpha`, alpha and bravo Ready |
| LC-3 | once the group is gone the ledger is read and `assert freeslot -below-ipv4 <gamma /22> -below-ipv6 <gamma /64>` records the lowest slots neither allocated nor quarantined (every record counts as quarantined: the run's quarantine is 720 h) and requires gamma's slots below them; delta is created, and its `ipv4Prefix`/`ipv6Prefix` equal those slots and differ from gamma's | `go test -count=1 -v -run '^TestRelease_ZeroQuarantineReusesReleasedSlot$' ./internal/ipam/` exits 0 with its `--- PASS` line (name and result recorded) |
| LC-4 | alpha-c1's registered key primed as in LC-1 (the same answered-by-primed rule, else INCONCLUSIVE); `kubectl patch tenant alpha -p '{"spec":{"suspend":true}}'`: within 60 s `Suspended=True/Suspended`, `Ready=False/Suspended`, replicas 0; the key refused, deny `reason=tenant_suspended` logged by the replica that answered (named), its counter +1, per-replica deltas recorded; `suspend:false`: alpha Ready, alpha-c1/alpha-c2 online with the same id, keys and IPs (`assert same-nodes`), the `tenant-preauth` `preauth-key-id` annotation unchanged, the key admitted again | while alpha is suspended: bravo-c1's key admitted, bravo-c1 pings bravo-c2, bravo's headscale pod UID unchanged |
| LC-5 | bravo's `spec.headscaleImage` set to the second build's digest: `status.headscaleImage` reports it and bravo is Ready; tenant-bravo's Deployment runs it; every other tenant Deployment present before keeps its image; alpha's pod UID and image unchanged; bravo-c1/bravo-c2 return online and keep id, keys and IPs | `spec.headscaleImage: headscale:tag-without-digest` rejected by the CRD's CEL rule ("pinned by digest"); resourceVersion and spec unchanged |
| LC-6 | epsilon deleted; before purgeAfter the Postgres rule of NetworkPolicy `controlplane-system/controlplane-operator-egress` is removed by a JSON patch (with a `test` op; saved as `lc6-egress-patch.json`) and the operator's open Postgres sessions are terminated; after purgeAfter `Deleting=False/PurgeFailed` with a message containing `1 (drop database and role hs_epsilon)` (the step-1 wording of `purge()` in `internal/controller/delete.go`: the failure is at step 1, review-lifecycle R-09), `hs_epsilon` still in `pg_database`, the finalizer kept, namespace tenant-epsilon Active, epsilon's allocation still in the ledger and no quarantine record | the saved rules merged back (restore pushed first), a poke: epsilon purges as in LC-2 |
| LC-7 | two ready operator replicas; zeta deleted; from just before purgeAfter an in-pod loop polls `pg_database` every 0.2 s; as soon as `hs_zeta` is gone while namespace tenant-zeta still exists (Active or Terminating), the pod holding Lease `controlplane.tenancy.know-me.tools` is force-deleted; the leader before and after and the step at kill time (database dropped, role count, namespace phase, allocation still in the ledger) are recorded; zeta then purges fully with exactly one quarantine record and another pod holds the Lease. A missed window (namespace already gone) is INCONCLUSIVE, recorded per attempt, and retried with zeta-b, then zeta-c; three misses leave the verdict INCONCLUSIVE (never PASS) | envtest, never skipped (`CONTROLPLANE_REQUIRE_ENVTEST=1`, assets from `go tool setup-envtest` as in the Makefile): `TestEnvtest_ConcurrentPurgeReleasesOnce` passes (two reconcilers, one record; guard disabled, a detected duplicate) |
| LC-8 (L7) | `quarantine.x.0` with a malformed value merged into the ledger (restore pushed first); kappa deleted; after purgeAfter `Deleting=False/PurgeFailed` with a message naming step `3 (release`, kappa's allocation and the bad key still in the ledger; live tenants' Ready recorded as an observation | the bad key removed (merge patch to null), a poke: kappa purges as in LC-2 |
| LC-9 (L5) | iota is created with `purge-after: 2000-01-01T00:00:00Z`; after `kubectl delete`, `status.purgeAfter >= deletionTimestamp + 90 s`; the annotation is patched back to 2000-01-01 inside the grace period (its read-back within 30 s is recorded); the operator's `Purged` event for iota is at least 90 s after the deletionTimestamp | the clock does run: iota is purged as in LC-2 |
| SEC-10 (L3) | eta deleted after the fixture; purged as in LC-2; a Warning `DatabaseStampMissing` event for eta | the fixture (recorded before the deletes): `hs_eta` carried eta's `tenant-uid` stamp, tenant role `hs_eta` ran `COMMENT ON DATABASE hs_eta IS NULL` successfully, the stamp reads NULL afterwards |
| SEC-11 (L4) | theta deleted after the fixture; purged as in LC-2 (role `hs_theta` gone); `hs_bravo` exists, bravo Ready, `/api/v1/health` 200; the harness then drops its fixture table | the fixture: as `hs_bravo` in `hs_bravo`, `CREATE TABLE e2e_sec11` and `GRANT SELECT … TO hs_theta`; `has_table_privilege` true and a `pg_shdepend` row of hs_theta in hs_bravo |
| SEC-12 (L14) | delta's `spec.headscaleImage` set to `registry.invalid/e2e/headscale@sha256:<64 a>` (digest-pinned, so CEL admits it; the repository is not allowlisted): `InstanceReady=False/ConfigInvalid`; the Deployment image and generation unchanged 10 s later | the override removed: delta back to `InstanceReady=True` and Ready |
| SEC-13 (L2) | sec13 deleted; 15 s before purgeAfter binding `tenant-namespace-identity` is saved and deleted (restore pushed first); `Deleting=False/PurgeFailed` naming the namespace delete guard; namespace tenant-sec13 Active without a deletionTimestamp; while the guard is broken `hs_sec13` is still in `pg_database` and `pg_roles` (count 1 each: the guard is checked before step 1 when the namespace exists, review-lifecycle R-04); the binding restored and its live `.spec` compared with the saved copy's `.spec` (equal, with `Deny`; R-11) before anything else runs. A failed restore or a `.spec` mismatch stops the run, and the EXIT trap retries it | after the restore, a poke: sec13 purges as in LC-2 |
| SEC-14 (R-01) | sec10b deleted after the fixture; purged as in LC-2 (`hs_sec10b` dropped, role gone) although its stamp names a foreign UID; a Warning `DatabaseStampForged` event for sec10b; the role's stamp and the database owner before the delete are recorded | the fixture, recorded before the delete: `hs_sec10b` carried sec10b's own stamp, tenant role `hs_sec10b` ran `COMMENT ON DATABASE hs_sec10b IS 'tenancy.know-me.tools/tenant-uid=00000000-0000-0000-0000-000000000000'` successfully, and the comment reads exactly that value |
| SEC-15 (R-02, RR-01) | three sub-cases, each with a fresh tenant created when SEC-15 starts: **ro** (sec11b-ro) as `hs_bravo` `ALTER DATABASE hs_bravo SET default_transaction_read_only = on`; then **nc** (sec11b-nc) `ALTER DATABASE hs_bravo ALLOW_CONNECTIONS false`; then **role** (sec11b-role) as `hs_bravo` `ALTER DATABASE hs_bravo SET role = 'hs_bravo'` (RR-01: the admin would assume that role at session start in hs_bravo and `DROP OWNED` would be denied). hs_bravo's `datallowconn` and database-level settings (including `role`) are recorded first; each tenant is deleted, the tamper applied 10 s before its purgeAfter (restore pushed first), the tenant purges as in LC-2 (role gone); the tamper is undone as the superuser as soon as the tenant is gone, and hs_bravo's `datallowconn` and settings must equal the recorded ones, bravo Ready (within 300 s) and `/api/v1/health` 200 before the next sub-case. ro: bravo's sessions opened under the tamper are terminated after the restore (they keep the read-only default). nc (RR-06): the state right after the purge must equal the state read back after the tamper (`datallowconn` false: the operator closed what it opened), and the tenant must have a Warning `DependentDatabaseReopened` event naming hs_bravo and no `DependentDatabaseLeftOpen` event. The last `Deleting` message seen (R-02 names the blocking database) is recorded. Each sub-case's verdict is recorded as observation `subcase.ro`, `subcase.nc`, `subcase.role`; SEC-15 is PASS only when all three pass. A failed restore stops the run | the fixtures: before the deletes, as `hs_bravo` in `hs_bravo`, `CREATE TABLE e2e_sec11b` and `GRANT SELECT … TO hs_sec11b_ro` / `hs_sec11b_nc` / `hs_sec11b_role` (privilege true, a `pg_shdepend` row each); before each purge the tamper reads back as the superuser (`default_transaction_read_only=on`; `datallowconn` false; `role=hs_bravo`) while the tenant still exists in `Deleting=True/GracePeriod`, so the tamper landed before the purge (RR-06). Postgres refuses `ALLOW_CONNECTIONS false` for the session's own database and a tenant role connects only to its own: when `hs_bravo` is refused, the superuser sets the same state and the evidence says so |
| REG-1 | SC-1..SC-11 and SEC-1..SEC-8 each PASS in this run (SEC-7 including its restore through real deletion) | each of them has a PASS negative control |

Stop conditions: an LC FAIL does not stop the run (each later scenario
checks its own preconditions, and the verdict needs all of them anyway);
any SEC FAIL, SEC-9..SEC-13, SEC-14 and SEC-15 included, stops it as
before. The overall verdict is PASS only when every scenario (SC, SEC
including SEC-14 and SEC-15, LC, REG) is PASS.

## Evidence

`--evidence <dir>/<UTC stamp>/e2e.json` (the boundary form, stamp
`YYYYMMDDTHHMMSSZ`) makes `<dir>/<UTC stamp>/` this run's folder; it must
not exist or must be empty (exit 3 otherwise), so earlier evidence is never
rewritten. Any other `--evidence <dir>/<file>` keeps the previous form:
`<dir>` is the evidence root, each run writes a new folder
`<dir>/<UTC timestamp>/` and `<dir>/<file>` is refreshed as a copy of the
latest run. The run folder holds `e2e.json`, `README.md` (overall verdict
and per-scenario verdicts), `scenarios/`, `commands.jsonl`, `steps.jsonl`,
`logs/`, `spike-ts2021/`, `overlay/`, ledger snapshots and the public dev CA
certificate.

`e2e.json` holds the freshness keys (contract digest as recorded and
recomputed, plan revision, per-change spec digests, git HEAD, the
`controlplane/` and `deploy/` tree hashes plus a digest of uncommitted
changes under them, built and running image digests, k3s, k3d, Envoy
Gateway, cert-manager and Kubernetes versions), tool versions, bring-up
steps, the spike verdict, per scenario the oracle and control
(attempted/observed/verdict) with every command's argv, exit code and
redacted stdout/stderr excerpt, the cleanup result and the overall verdict.

Credentials never reach the evidence: keys and passwords live in shell
variables and a private `mktemp -d` directory (mode 700, deleted on exit),
travel to pods only on an exec's stdin (`curl -K -`, `psql` via `read`) or
through short-lived Secrets created from files, and every recorded byte
passes `redact()`: registered secrets and their base64 form, the credential
shape `hskey-(api|auth|client|oauthtok)-<12 hex>-<64 hex>`, and
`Bearer`/`PGPASSWORD=`/`TS_AUTHKEY=` values up to a quote, comma, backslash
or space (so JSON stays valid), and tailscale private keys
(`privkey:<64 hex>`, also an evidence-scan shape). The Postgres passwords are registered at
bring-up, each tenant's credentials as soon as it exists, and every
credential in the cluster once more before the final collection. The
/ts2021 spike creates its Secret from a mode-600 temp file and hands its key
to the harness through a private file. At exit every file of the run folder
(except the public CA certificate) is redacted in place and scanned,
binary files included (`grep -a`, review-lifecycle R-08); the result is
`evidenceScan` in `e2e.json`.

`make -C controlplane test-e2e-lib` runs `lib/redact_test.sh`: the four key
shapes, base64 registration, JSON-safe redaction, the scan with a planted
file (text and binary), restores and the metric helper, without a cluster.

## Assertion helper

`outside` (SEC-4) checks that no prefix or address overlaps a range.
`freeslot` (LC-3) reads the ledger ConfigMap and prints the lowest IPv4 and
IPv6 slots of the default pool that are neither reserved, allocated nor in
a quarantine record; `-below-ipv4`/`-below-ipv6` require given slots to lie
below them.

`assert/` is a small Go program in the controlplane module, so the live
check and its fixture-based control run the same code and SC-8 reuses the
allocator's own `ipam.CheckDisjoint`. Unit tests: `go test ./hack/e2e/assert`
from `controlplane/`.
