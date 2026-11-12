# Tenant-isolation e2e harness

OpenSpec change `tenant-isolation-acceptance`, tasks 6.1 (bring-up), 6.2
(scenarios SC-1..SC-11 with negative controls and JSON evidence) and 6.5
(security checks SEC-1..SEC-8 from
`.agent-team/findings/security/review-6.4.md`, adopted contract digest
`2d31e402`). The
boundary packet of the adopted contract runs it exactly as:

```sh
bash controlplane/hack/e2e/run.sh --cluster mtcp-e2e \
  --evidence .kbd-orchestrator/phases/multi-tenant-control-plane/evidence/e2e.json
```

Exit status: `0` PASS, `1` FAIL, `2` BLOCKED, `3` usage error. Options:
`--keep` (leave the cluster running), `--k3s-image`, `--registry-port`
(default 5111). `run.sh --help` lists them.

## Prerequisites

Host tools (preflight records their versions; any missing tool or an
unreachable Docker daemon is **BLOCKED**, never FAIL): `docker`, `k3d` (v5),
`kubectl`, `helm`, `kustomize`, `go` (1.27.x), `jq`, `curl`, `perl`, `git`,
`shasum`, `base64`. bash 3.2 (macOS) is enough. Network access to Docker
Hub, gcr.io, ghcr.io, charts.jetstack.io and the Go module proxy. Budget
several GiB of RAM: the run hosts seven headscale instances (alpha, bravo,
sc8-1..sc8-5), Postgres, the operator, the derper, Envoy and cert-manager.

## What a run does

| Step | Class (failure verdict) | What |
|---|---|---|
| preflight | infra (BLOCKED) | tools, versions, Docker daemon |
| cluster | infra (BLOCKED) | deletes any previous `mtcp-e2e` and its registry, then `k3d registry create mtcp-e2e-registry.localhost --port 127.0.0.1:<port>` (`docker port` must show loopback-only bindings, recorded in `registry-binding.json`) and `k3d cluster create` (k3s v1.35.10 pinned by digest, Traefik disabled, 1 server + 1 agent, `--registry-use`) |
| upstream-images | infra (BLOCKED) | pulls `tailscale/tailscale:v1.104.4` and `curlimages/curl:8.11.1`, pins them by digest, recorded `pinnedBy: tofu-tag` in `images-upstream.jsonl` |
| build-images | product (FAIL) | builds from this tree and pushes to the k3d registry: headscale (`images/headscale.Dockerfile`, official-image layout), operator (`controlplane/Dockerfile`), derper (`controlplane/hack/derper/Dockerfile`), derpprobe (`images/derpprobe.Dockerfile`); derper and derpprobe at the root `go.mod`'s `tailscale.com` version; and derpflood (`images/derpflood.Dockerfile`, SEC-6); each pinned by digest only when the local push digest (`RepoDigests`) equals the registry's manifest digest (both recorded) |
| build-tools | product (FAIL) | `go build` of `hack/e2e/assert` and `hack/checkderpmap` |
| prerequisites | infra (BLOCKED) | Helm: cert-manager v1.21.3, Envoy Gateway v1.9.3 |
| spike-ts2021 | escalate (BLOCKED) | `controlplane/hack/spike-ts2021/run.sh`; anything but PASS stops the run and is escalated to the operator (spike README stop rule); afterwards only `tenant-spike` and `spike-client` are deleted, the shared Gateway objects stay |
| dev-overlay | product (FAIL) | generates `.work/<run>/overlay` (digest pins via kustomize `images:`; `headscale-image` through `configMapGenerator` `behavior: replace` when deploy/base generates the immutable operator config, else a ConfigMap patch; NetworkPolicy `controlplane-operator-apiserver-egress` patched from the dev overlay's 0.0.0.0/0 down to this cluster's `kubernetes` Service IP and endpoint IPs (controlplane-system is default-deny); operator `--zap-log-level=debug`), `kustomize build | kubectl apply`, then `controlplane/hack/dev-secrets.sh`; the Postgres superuser and admin passwords are registered for redaction right away |
| platform-ready | product (FAIL) | certificates Ready, Gateway Programmed, Postgres, operator and derper rolled out |
| harness | infra (BLOCKED) | namespaces `e2e-harness` (metrics-scraper label, toolbox pod) and `e2e-clients` (Pod Security `restricted`: clients and probes run as uid 1000, userspace networking); dev CA (public cert) into ConfigMap `e2e-ca` |
| dns | product (FAIL) | ConfigMap `kube-system/coredns-custom`: zone `know-me.tools` with explicit `hosts` entries, `alpha`/`bravo` → `envoy-tenants` ClusterIP, `derp` → derper ClusterIP; CoreDNS restarted and both names checked |
| tenants | product (FAIL) | Tenants `alpha` and `bravo` |
| join-clients | product (FAIL) | after SC-1 and SC-3's pre-join control: alpha-c1/bravo-c1 with the operator's `tenant-preauth` key, alpha-c2/bravo-c2 with keys minted over `/api/v1` with the admin key; all DERP-only (`TS_DEBUG_ALWAYS_USE_DERP=1`), userspace, dev CA trusted |

Then SC-2..SC-11 and SEC-1..SEC-8 in order. alpha-c3 is started only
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
| SEC-7 (R17/R18) | as alpha's role (k from `--tenant-db-connection-limit`, default 8) the (k+1)th session fails with 53300 "too many connections for role" while bravo stays Ready; alpha's role on database `postgres` → 42501; a canary table planted in template1 is absent from hs_sec7c, a tenant database created afterwards (the only meaningful check; hs_alpha and hs_bravo predate the canary and are recorded only, NL5); Tenant `sec7f` over an admin-created `hs_sec7f` with a foreign `tenant-uid` comment → `DatabaseRefused`, the role's password verifier and connection limit unchanged. Tenants are deleted without waiting and their deletion-guard finalizer dropped (the operator never removes it); `restore_sec7` is idempotent and also removes `tenant-sec7c`/`tenant-sec7f`, `hs_sec7c` and `hs_sec7f` (NB2) | k concurrent sessions of alpha's role existed; the admin connects to `postgres` |
| SEC-8 (R10/R21) | the unredacted Tenant status/annotations and controlplane-system + tenant-* events hold no registered secret (plain or base64) and no hskey-shaped string; at exit the run folder is redacted in place and scanned (`evidenceScan`), and a hit turns SEC-8 and the run FAIL | a scratch directory with a planted registered canary (plain and base64) and a synthetic hskey-shaped string is flagged; a file holding only a display prefix is not |

A scenario passes only when both its oracle and its control pass. Stop
conditions (adopted contract): FAIL or BLOCKED of an isolation scenario
(SC-4..SC-7, SC-11), or of SC-1 (the prerequisite of all others), and any
SEC FAIL stop the run; the remaining scenarios are recorded `NOT_EXERCISED`
with the reason. A failed bring-up step records every scenario
`NOT_EXERCISED`.

State a check weakens (SC-7's NetworkPolicy, SEC-3's policy binding and
namespace, SEC-5's stopped Postgres, SEC-7's canary, tenants, database and
role, probe and flood pods) is restored by the check itself and, on any
other exit path, by the EXIT trap (`restores` in `e2e.json`). Client key
Secrets carry `e2e.know-me.tools/key=true` and are deleted at exit.

## Evidence

`--evidence <dir>/e2e.json` makes `<dir>` the evidence root. Each run writes
a new folder `<dir>/<UTC timestamp>/` with `e2e.json`, `README.md`,
`scenarios/`, `commands.jsonl`, `steps.jsonl`, `logs/`, `spike-ts2021/`,
`overlay/` and the public dev CA certificate; earlier folders are never
touched. `<dir>/e2e.json` is then refreshed as a copy of the latest run.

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
or space (so JSON stays valid). The Postgres passwords are registered at
bring-up, each tenant's credentials as soon as it exists, and every
credential in the cluster once more before the final collection. The
/ts2021 spike creates its Secret from a mode-600 temp file and hands its key
to the harness through a private file. At exit every file of the run folder
(except the public CA certificate) is redacted in place and scanned; the
result is `evidenceScan` in `e2e.json`.

`make -C controlplane test-e2e-lib` runs `lib/redact_test.sh`: the four key
shapes, base64 registration, JSON-safe redaction, the scan with a planted
file, restores and the metric helper, without a cluster.

## Assertion helper

`outside` (SEC-4) checks that no prefix or address overlaps a range.

`assert/` is a small Go program in the controlplane module, so the live
check and its fixture-based control run the same code and SC-8 reuses the
allocator's own `ipam.CheckDisjoint`. Unit tests: `go test ./hack/e2e/assert`
from `controlplane/`.
