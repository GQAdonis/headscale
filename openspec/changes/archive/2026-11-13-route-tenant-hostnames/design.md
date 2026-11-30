# Design: route-tenant-hostnames

## Context

See proposal.md. Headscale serves GET and POST `/ts2021`; the native client sends POST with `Upgrade: tailscale-control-protocol`, the browser client a WebSocket GET. Envoy's HTTP connection manager only upgrades types listed in `upgrade_configs` (default `websocket`). `derp.know-me.tools` is a reserved name and is served by the derper's own LoadBalancer, never by the Gateway (shared-derp-verify-fanout).

## Goals / Non-Goals

**Goals:** a proven `/ts2021` path through Envoy Gateway; one wildcard certificate; per-tenant routes that cannot capture another tenant's hostname.

**Non-Goals:** validated production DNS-01 issuance; ingress-nginx support; routing for the derper or the operator `/verify` endpoint.

## Decisions

1. **Gateway API + Envoy Gateway + cert-manager (4b).** Rejected without operator approval: ingress-nginx (4a), the documented fallback only.
2. **Spike gate (task 4.1).** The spike must show a real client registering via `/ts2021` and record the exact upgrade configuration (for example an EnvoyProxy/ClientTrafficPolicy or an EnvoyPatchPolicy adding `tailscale-control-protocol` to `upgrade_configs`). If no configuration works within the spike, the change is BLOCKED and escalated to the operator with evidence; implementation tasks 4.2 and 4.3 do not start, and no other ingress is substituted.
3. **One shared Gateway with a `*.know-me.tools` wildcard certificate.** Dev uses a self-signed CA ClusterIssuer, whose CA the e2e harness trusts in client pods; prod ships an unvalidated DNS-01 ClusterIssuer template with the provider left as a placeholder. Rejected: per-tenant certificates (HTTP-01 rate limits, more objects).
4. **HTTPRoute lives in the tenant namespace** and references the tenant Service directly, so no ReferenceGrant is needed. The Gateway's `allowedRoutes` uses a namespace selector matching the tenant label set by the operator, so routes in non-tenant namespaces are not attached. Each route's hostname is exactly `<t>.know-me.tools`.
5. **No catch-all route.** Unknown hosts get Envoy's 404, never a tenant backend.

## Task ownership and acceptance

| Task | Role | Accepted when (spec requirement) |
|---|---|---|
| 4.1 | controlplane-engineer | Control protocol upgrade passes through (spike evidence) |
| 4.2 | controlplane-engineer | Wildcard TLS for tenant hostnames; Production issuer template |
| 4.3 | controlplane-engineer | Per-tenant route; Host isolation; Only tenant namespaces attach routes |

No core-engineer task.

## Risks / Trade-offs

- [Envoy cannot forward `tailscale-control-protocol`] → Spike first, escalate on failure; never a silent ingress switch.
- [Envoy idle/stream timeouts cut long-lived Noise connections] → Spike records the timeout settings needed; e2e SC-9 and long pings exercise them.
- [DNS-01 template untested] → Marked NOT_EXERCISED; docs (change 7) state it.
- [Wildcard certificate private key shared across tenants at the Gateway] → Accepted: TLS terminates in a shared, operator-owned data plane; threat model 6.3 records it.

## Migration Plan

Greenfield. Rollback: remove HTTPRoutes and Gateway; tenant instances keep running but are unreachable.

## Spike outcome and stop rule (task 4.1)

Under VLBV the spike was not run while the code was written (execution.md, "Task 4.1 documentation research"). The configuration below was settled from documentation and from the pinned sources of Envoy Gateway v1.9.3 and tailscale.com. `controlplane/hack/spike-ts2021/` (manifests, `run.sh`, README) is the executable proof. The boundary run executes it before SC-1..SC-7.

**Chosen configuration** (`deploy/components/gateway`):

- Envoy Gateway **v1.9.3** (Helm `oci://docker.io/envoyproxy/gateway-helm`), which installs the Gateway API CRDs **v1.6.1**. cert-manager **v1.21.3** (Helm repo `https://charts.jetstack.io`, `crds.enabled=true`). The operator's Go client is `sigs.k8s.io/gateway-api` **v1.6.3**, HTTPRoute `gateway.networking.k8s.io/v1`. Kubernetes 1.30 or later, for ValidatingAdmissionPolicy v1.
- GatewayClass `headscale-tenants`. Gateway `envoy-gateway-system/tenants` with one listener, `https` (HTTPS :443, hostname `*.know-me.tools`, TLS Terminate with Secret `tenant-wildcard-tls`). `allowedRoutes` admits only HTTPRoutes from namespaces labelled `app.kubernetes.io/managed-by=headscale-controlplane` that also carry `tenancy.know-me.tools/tenant`. EnvoyProxy `tenants` fixes the proxy Service name to `envoy-tenants`.
- `BackendTrafficPolicy tenants-upgrade` targets the Gateway, with `httpUpgrade: [{type: websocket}, {type: tailscale-control-protocol}]`, no `requestBuffer`, and `timeout.http.requestTimeout: 0s`. Envoy Gateway writes `httpUpgrade` into each route's `upgrade_configs` (`buildUpgradeConfig`). A list replaces the websocket default, so websocket stays in it. `requestBuffer` would disable upgrades.
- `ClientTrafficPolicy tenants-https` targets the `https` listener: `tls.alpnProtocols: [http/1.1]`, no `http3`, `timeout.http.streamIdleTimeout: 15m`, `idleTimeout: 1h`. With a listener stream idle timeout set, Envoy Gateway does not replace it with the disabled route timeout, so idle upgraded streams still close.
- **No HTTP (:80) listener.** tailscale's controlhttp dials `http://<host>:80/ts2021` first and falls back to `:443` as soon as `:80` fails (`dialHostOpt`). A missing listener makes that failure immediate. The client clears TLS `NextProtos`, so it negotiates no ALPN and Envoy serves HTTP/1.1. The captive-portal probe (`/generate_204` on :80) targets DERP nodes, which the derper serves, not this Gateway. Wildcard issuance uses DNS-01, so HTTP-01 never needs :80.
- Certificate `tenant-wildcard` (`*.know-me.tools`, `know-me.tools`) from ClusterIssuer `tenant-wildcard`:
  - dev (`deploy/components/gateway-issuer-dev`): selfSigned ClusterIssuer → CA Certificate `cert-manager/controlplane-dev-ca` → CA ClusterIssuer.
  - prod (`deploy/components/gateway-issuer-prod`, rendered by `deploy/overlays/prod-gateway`): an ACME DNS-01 template whose solver is the placeholder `dns01: {}`. cert-manager rejects it until a provider is filled in. Credentials are referenced by Secret name only. NOT_EXERCISED this phase.
- ValidatingAdmissionPolicy `tenant-route-hostnames` (defence in depth): an HTTPRoute or GRPCRoute in a namespace with a tenant label may claim only `<tenant>.<base-domain>`. It cannot claim another tenant's host, `derp.*` or a wildcard.

**Stop rule.** The boundary run executes `run.sh` first. If its verdict is FAIL, this change is BLOCKED:

- The evidence is kept and the failure is escalated to the operator.
- No other ingress controller (ingress-nginx, decision 4a) is deployed, and nothing in `deploy/` changes, without operator approval.
- The only pre-agreed next candidate is still Envoy Gateway: `controlplane/hack/spike-ts2021/envoypatchpolicy-fallback.yaml`, which needs EnvoyPatchPolicy enabled. Its outcome also goes to the operator before it is adopted.

A PRECONDITION verdict (missing CRDs or controllers) is a harness problem, not a routing result.

**Open points the run must record:**

- whether the Envoy access log shows `101` for `POST /ts2021`;
- whether the upgraded connection survives the soak (`SPIKE_SOAK`) and SC-9.

## Implementation notes (tasks 4.2, 4.3)

- **Components, not a base.** The Gateway is cluster infrastructure with CRD prerequisites that the operator base does not have, and its issuer differs per environment. So it ships as kustomize Components: `gateway`, plus exactly one of `gateway-issuer-dev` or `gateway-issuer-prod`, both producing ClusterIssuer `tenant-wildcard`. Components compose into the dev overlay and into a gateway-only `prod-gateway` render without duplicating the Gateway. The base domain is written out where marked `# base-domain`; `deploy/components/gateway/README.md` lists the overlay patches to change it.
- **RouteReady stage**, after InstanceReady. The operator emits HTTPRoute `headscale` in `tenant-<name>`, labelled with the tenant label and no owner reference. It has hostname `<name>.<base-domain>`, one PathPrefix `/` rule to Service `headscale:8080`, and parent `--gateway` (default `envoy-gateway-system/tenants`) with section `--gateway-listener` (default `https`). Every field the API server defaults is set explicitly. Drift is judged only on parentRefs, hostnames and the rules' matches, filters and backends, so defaulted or newer fields never cause a rewrite loop.
- **RouteReady reasons.** RouteReady is True only when the Gateway reports `Accepted` and `ResolvedRefs` True for that parent. Otherwise it reports one of:
  - `RouteProgressing`: no report yet; polled every 10 s, and watched.
  - `RouteNotAccepted`: the Gateway's reason is copied in.
  - `GatewayAPIUnavailable`: the CRDs are missing; requeued after 5 min.
  - `ConfigInvalid`: a bad Gateway reference.
- **HTTPRoute watch.** The operator watches HTTPRoutes (label-filtered cache) only if the Gateway API was served at start, so a cluster without the CRDs still runs.
- **NetworkPolicy Gateway seam closed.** `--gateway-namespace=envoy-gateway-system`, where Envoy Gateway runs the proxies whatever the Gateway's namespace. `--gateway-pod-selector=gateway.envoyproxy.io/owning-gateway-name=tenants,gateway.envoyproxy.io/owning-gateway-namespace=envoy-gateway-system`, the labels Envoy Gateway puts on the proxy pods. The `tenancy.know-me.tools/seam` annotation is replaced by a `tenancy.know-me.tools/peers` description.
- **Headscale image carry-over** (operator decision 2026-11-11): `--headscale-image` has no default and is required. The base reads it from ConfigMap `controlplane-operator-config` (key `headscale-image`, empty in the base) through `$(HEADSCALE_IMAGE)`, because kustomize image transformers do not rewrite flag values. The dev overlay sets the placeholder `localhost/headscale-dev@sha256:SET-BY-E2E-HARNESS`, which is rejected on purpose until the e2e harness patches in the digest of the image it builds from this tree.
