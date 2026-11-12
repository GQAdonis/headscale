# Shared derper

One DERP relay for every tenant at `derp.know-me.tools` (OpenSpec change
`shared-derp-verify-fanout`, decision 7a). Every tenant's headscale config
lists only this relay (`derp.paths` with one region, `derp.urls: []`, embedded
DERP off); the derper admits only node keys registered in some Ready tenant by
asking the operator's `/verify` fan-out.

| Object | Namespace | Purpose |
|---|---|---|
| Namespace `controlplane-derp` | cluster | Restricted Pod Security; selected by the operator's ingress rule |
| Certificate `derp` | controlplane-derp | `derp.know-me.tools` into Secret `derp-tls`, from ClusterIssuer `tenant-wildcard` |
| Deployment `derper` | controlplane-derp | 1 replica, `-verify-client-url` → operator, fail closed |
| Service `derper` | controlplane-derp | LoadBalancer 443/tcp → 8443, 80/tcp → 8080, 3478/udp → 3478 |
| NetworkPolicies | controlplane-derp | default deny; ingress on the three ports; egress DNS and operator :8081 only |

Lives in `deploy/base` (operator side): Service
`controlplane-system/controlplane-verify:8081` and NetworkPolicy
`controlplane-operator-ingress`, which admits only these derper pods to 8081.

## Admission flow

```
client ──TLS──▶ derper ──POST /verify {"NodePublic","Source"}──▶ controlplane-verify:8081
                                                                     │ fan-out, Ready tenants only,
                                                                     │ ≤16 calls in flight, 2 s each, 4 s total
                                                                     ▼
                                              http://headscale.tenant-<t>.svc:8080/verify
```

Any admit → `{"Allow":true}`; otherwise any timeout/error/non-200 → deny and
`controlplane_verify_fail_closed_total{reason}`; all deny or no Ready tenant →
deny. Admits are cached per node key for 10 s; denies never. The derper's own
call times out after 5 s, and it refuses the client on a transport error
(`-verify-client-url-fail-open=false`), on any non-200 and on `Allow:false`.

Bounds (security review 6.4, H2): the derper runs WITHOUT
`-accept-connection-limit`/`-accept-connection-burst`. At the pinned
tailscale.com version its rate-limited listener returns a non-temporary
error when the limit trips and derper exits (`log.Fatal`), so a flood would
take the shared relay down for every tenant (observed in the boundary run,
SEC-6). The operator runs at most 64 fan-outs at once
and denies anything beyond that immediately
(`controlplane_verify_decisions_total{decision="deny",reason="overloaded"}`),
and allows 2 decisions per second per client address, burst 10
(`reason="rate_limited"`). Both are denies the client retries on reconnect;
neither is cached. Each admit is counted per admitting tenant in
`controlplane_verify_tenant_admits_total{tenant}` and logged with the tenant
and a node key prefix, so an admit by an unexpected tenant is visible
(review 6.4, M5).

The per-source limit is keyed on the client address the derper sees
(re-review 6.6, NL1). Clients behind one NAT or egress gateway share it: if
more than about 10 of them reconnect at once (for example after a derper
restart, see "Revocation bound"), the rest are denied with `rate_limited`
and admitted on later retries at 2 per second, so a large site can take
tens of seconds to reconnect fully. Watch
`controlplane_verify_decisions_total{reason="rate_limited"}` after a restart;
if large shared-address sites are expected, raise
`--verify-per-source-burst` (and `--verify-per-source-rate`) on the operator.

## Revocation bound

Admission is checked only when a client connects to the derper (security
review 6.4, M1):

- A node removed from its tenant keeps a DERP session it already holds until
  that session disconnects; no cache setting changes this.
- After it disconnects it may reconnect from the operator's admit cache for
  up to the cache TTL (`--verify-cache-ttl`, default 10 s, at most 60 s).
- headscale's `/verify` admits every registered node, expired ones included
  (`hscontrol/handlers.go`, `VerifyHandler`): expiring a node does not
  revoke relay access, deleting it does (at the next connect).

To force every client to be verified again, restart the derper:

```sh
kubectl -n controlplane-derp rollout restart deployment/derper
```

## Image

There is no official derper image. `controlplane/hack/derper/Dockerfile`
builds `tailscale.com/cmd/derper` at the `tailscale.com` version of the root
`go.mod` (currently `v1.105.0-pre.0.20261028221719-f7c1b8e52600`). The
Deployment references `localhost/derper-dev@sha256:SET-BY-E2E-HARNESS`, which
is not a digest; an overlay pins the built image:

```yaml
images:
  - name: localhost/derper-dev
    digest: sha256:<digest of the built image>
```

## DNS

`derp.know-me.tools` must resolve to the derper, never to the tenant Gateway:

- Production: an A/AAAA record to Service `controlplane-derp/derper`'s
  external address (separate from the `*.know-me.tools` Gateway record).
- e2e (k3d): CoreDNS maps `derp.know-me.tools` to the ClusterIP of
  `derper.controlplane-derp.svc` and `*.know-me.tools` tenant hostnames to the
  Gateway Service. CoreDNS runs plugins in its compiled order, not Corefile
  order, so do not rely on ordering: prefer one `hosts` block with explicit
  entries (`alpha.know-me.tools`, `bravo.know-me.tools` → Gateway IP,
  `derp.know-me.tools` → derper ClusterIP); if a wildcard `template` or
  `rewrite` is used for tenants, its pattern must exclude `derp`. SC-7 then
  asserts the resolved address.

## SC-7 procedures (for the e2e harness)

- **Rendered DERP map**: for each tenant,
  `kubectl -n tenant-<t> get configmap headscale-config -o json | (cd controlplane && go run ./hack/checkderpmap -host derp.know-me.tools)`.
- **Resolution and probe**: from a client pod, `derp.know-me.tools` resolves
  to the derper ClusterIP (compare with
  `kubectl -n controlplane-derp get svc derper -o jsonpath='{.spec.clusterIP}'`
  and with the Gateway's), and
  `curl --cacert ca.crt https://derp.know-me.tools/derp/probe` returns 200.
- **Verify unreachable fails closed**:
  `kubectl -n controlplane-derp delete networkpolicy derper-egress-verify`.
  The default deny then blocks only the operator call; DNS keeps working, so
  the derper's log shows a dial timeout to `controlplane-verify` and refuses
  the client. Pooled keep-alive connections from earlier verify calls can
  outlive the policy change on some CNIs; the operator closes idle
  connections after 60 s, so either wait 65 s or
  `kubectl -n controlplane-derp rollout restart deployment/derper` (and wait
  for Ready) before starting alpha-c3. Restore with
  `kubectl apply -f deploy/components/derper/networkpolicy.yaml`.
- **Unregistered node key**: run `derpprobe` from the same tailscale version
  with a file DERP map; its probe clients use fresh node keys registered in no
  tenant, so the derper refuses them while `/verify` is reachable:
  `go run tailscale.com/cmd/derpprobe@<version> -derp-map=file:///tmp/derpmap.json -once`
  with `SSL_CERT_FILE` pointing at the dev CA and `/tmp/derpmap.json`:
  `{"Regions":{"900":{"RegionID":900,"RegionCode":"know-me","Nodes":[{"Name":"900a","RegionID":900,"HostName":"derp.know-me.tools","STUNPort":3478,"DERPPort":443}]}}}`.
  The operator's `controlplane_verify_decisions_total{decision="deny",reason="all_deny"}`
  increases.

## Certificate renewal

The derper loads its certificate once at start (`-certmode=manual`). When
cert-manager renews Secret `derp-tls`, restart the Deployment
(`kubectl -n controlplane-derp rollout restart deployment/derper`) before the
old certificate expires; a reloader that restarts on Secret changes can
automate this. Not automated in this phase.

## Changing the base domain

Patch every line marked `# base-domain` in this component: the Certificate's
`dnsNames`, the derper's `-hostname` and the two projected certificate file
names (`<hostname>.crt`, `<hostname>.key`), and start the operator with the
same `--base-domain` (or `--derp-hostname`) so tenant DERP maps name it.
