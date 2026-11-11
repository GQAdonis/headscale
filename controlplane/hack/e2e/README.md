# Tenant-isolation e2e harness

OpenSpec change `tenant-isolation-acceptance`, tasks 6.1 (bring-up) and 6.2
(scenarios SC-1..SC-11 with negative controls and JSON evidence). The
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
| cluster | infra (BLOCKED) | deletes any previous `mtcp-e2e` and its registry, then `k3d registry create mtcp-e2e-registry.localhost` and `k3d cluster create` (k3s v1.35.10 pinned by digest, Traefik disabled, 1 server + 1 agent, `--registry-use`) |
| upstream-images | infra (BLOCKED) | pulls `tailscale/tailscale:v1.104.6` and `curlimages/curl:8.11.1`, pins them by digest |
| build-images | product (FAIL) | builds from this tree and pushes to the k3d registry: headscale (`images/headscale.Dockerfile`, official-image layout), operator (`controlplane/Dockerfile`), derper (`controlplane/hack/derper/Dockerfile`), derpprobe (`images/derpprobe.Dockerfile`); derper and derpprobe at the root `go.mod`'s `tailscale.com` version; each pinned by the registry's manifest digest |
| build-tools | product (FAIL) | `go build` of `hack/e2e/assert` and `hack/checkderpmap` |
| prerequisites | infra (BLOCKED) | Helm: cert-manager v1.21.3, Envoy Gateway v1.9.3 |
| spike-ts2021 | escalate (BLOCKED) | `controlplane/hack/spike-ts2021/run.sh`; anything but PASS stops the run and is escalated to the operator (spike README stop rule); afterwards only `tenant-spike` and `spike-client` are deleted, the shared Gateway objects stay |
| dev-overlay | product (FAIL) | generates `.work/<run>/overlay` (digest pins via kustomize `images:`, `headscale-image` ConfigMap patch, operator `--zap-log-level=debug`), `kustomize build | kubectl apply`, then `controlplane/hack/dev-secrets.sh` |
| platform-ready | product (FAIL) | certificates Ready, Gateway Programmed, Postgres, operator and derper rolled out |
| harness | infra (BLOCKED) | namespaces `e2e-harness` (metrics-scraper label, toolbox pod) and `e2e-clients`; dev CA (public cert) into ConfigMap `e2e-ca` |
| dns | product (FAIL) | ConfigMap `kube-system/coredns-custom`: zone `know-me.tools` with explicit `hosts` entries, `alpha`/`bravo` → `envoy-tenants` ClusterIP, `derp` → derper ClusterIP; CoreDNS restarted and both names checked |
| tenants | product (FAIL) | Tenants `alpha` and `bravo` |
| join-clients | product (FAIL) | after SC-1 and SC-3's pre-join control: alpha-c1/bravo-c1 with the operator's `tenant-preauth` key, alpha-c2/bravo-c2 with keys minted over `/api/v1` with the admin key; all DERP-only (`TS_DEBUG_ALWAYS_USE_DERP=1`), userspace, dev CA trusted |

Then SC-2..SC-11 in order. alpha-c3 is started only inside SC-7's negative
control.

## Scenarios

| ID | Oracle | Negative control |
|---|---|---|
| SC-1 | `kubectl wait` Ready for alpha and bravo; status hostname, ipv4Prefix inside 100.64.0.0/10 (`assert prefix`), preAuthKeySecret; `GET /api/v1/health` through the Gateway with the admin key → 200 | apply Tenant `derp`: admission rejects (`reserved`), `get tenant derp` NotFound 10 s later |
| SC-2 | alpha-c1 `tailscale ping --until-direct=false` alpha-c2's IPv4 succeeds | ping an address of alpha's /22 assigned to no node (`assert prefix -unassigned`) fails |
| SC-3 | bravo `GET /api/v1/node`: exactly bravo-c1 and bravo-c2, online | same call before any bravo client joined: zero nodes |
| SC-4 | `tailscale status --json` of alpha-c1/alpha-c2 contains none of bravo's node keys (API + client view), and contains the other alpha node (`assert netmap-clean`) | same assertion on alpha-c1's live status with bravo-c1's real key injected → exit 1 |
| SC-5 | alpha-c1 `timeout 10 tailscale ping` bravo-c1's IPv4 fails | bravo-c2 pings bravo-c1 successfully in the same run |
| SC-6 | a probe device `tailscale up --login-server https://bravo… --auth-key=file:…` with a fresh, unused alpha key fails and bravo does not list it; alpha's admin key on bravo `/api/v1/node` → 401 | the same with a fresh bravo key succeeds and is listed; bravo's admin key → 200 |
| SC-7 | DERP-only pings in both tenants show `via DERP(know-me)`; operator log has an allow `verify decision` per connecting node key; `checkderpmap` passes for both tenant ConfigMaps; from alpha-c1 `derp.know-me.tools` resolves to the derper ClusterIP (not the Gateway); `/derp/probe` answers 200 from the derper's IP without an Envoy `server` header | (1) delete NetworkPolicy `derper-egress-verify`, restart the derper, start alpha-c3: its DERP-only ping to alpha-c1 fails and the derper logs `client <alpha-c3 key> rejected`; policy re-applied and derper restarted; (2) `derpprobe` with fresh unregistered keys while /verify is reachable: derper logs `rejected: admission controller`, `controlplane_verify_decisions_total{decision="deny",reason="all_deny"}` increases |
| SC-8 | five Tenants in one `kubectl apply` all Ready; every tenant's prefixes pairwise disjoint (`assert disjoint`, which calls `ipam.CheckDisjoint`) | `assert disjoint` on `assert/testdata/sc8-tenants-overlap.json` → exit 1; `go test -run TestInjectedConflictsStillDisjoint ./internal/ipam/` passes |
| SC-9 | delete alpha's headscale pod; alpha-c1/alpha-c2 return online with the same id, machine key, node key and IPs (`assert same-nodes`) | same assertion on `assert/testdata/sc9-nodes-after-no-pvc.json` → exit 1 |
| SC-10 | each tenant's `headscale` Service has `tenant=<name>` and its `:9090/metrics` (scraped from the metrics-scraper namespace) has `headscale_` series | `assert monitor-select` evaluates the committed ServiceMonitor selector over all Services: the decoy `e2e-harness/headscale-decoy` (no `tenant` label) is not selected, both tenant Services are |
| SC-11 | every Secret in `tenant-alpha` carries `tenant=alpha` and shares no credential value with `tenant-bravo`; alpha's role connects to `hs_alpha` (validity) but gets `permission denied` on `hs_bravo` | the admin role connects to `hs_bravo` |

A scenario passes only when both its oracle and its control pass. Stop
conditions (adopted contract): FAIL or BLOCKED of an isolation scenario
(SC-4..SC-7, SC-11), or of SC-1 (the prerequisite of all others), stops the
run; the remaining scenarios are recorded `NOT_EXERCISED` with the reason.
A failed bring-up step records every scenario `NOT_EXERCISED`.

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
passes `redact()` (registered secrets plus `hskey-…`/Bearer patterns).

## Assertion helper

`assert/` is a small Go program in the controlplane module, so the live
check and its fixture-based control run the same code and SC-8 reuses the
allocator's own `ipam.CheckDisjoint`. Unit tests: `go test ./hack/e2e/assert`
from `controlplane/`.
