# Shared tenant Gateway

Routes `https://<tenant>.know-me.tools` to the tenant's headscale instance,
including the `/ts2021` Tailscale control-protocol upgrade (OpenSpec change
`route-tenant-hostnames`, decision 4b: Gateway API + Envoy Gateway +
cert-manager).

| Object | Namespace | Purpose |
|---|---|---|
| GatewayClass `headscale-tenants` | cluster | Envoy Gateway controller, used by this Gateway only |
| EnvoyProxy `tenants` | envoy-gateway-system | Fixes the proxy Service name to `envoy-tenants` |
| Gateway `tenants` | envoy-gateway-system | One HTTPS listener `https`, `*.know-me.tools`, routes only from tenant namespaces |
| Certificate `tenant-wildcard` | envoy-gateway-system | `*.know-me.tools` and `know-me.tools` into Secret `tenant-wildcard-tls` |
| ClientTrafficPolicy `tenants-https` | envoy-gateway-system | ALPN `http/1.1` only, no HTTP/3, stream idle timeout |
| BackendTrafficPolicy `tenants-upgrade` | envoy-gateway-system | `httpUpgrade: [websocket, tailscale-control-protocol]`, no `requestBuffer`, route timeout off |
| ValidatingAdmissionPolicy `tenant-route-hostnames` | cluster | A route in `tenant-<t>` may only claim `<t>.know-me.tools` |

The operator creates one HTTPRoute `headscale` per tenant in `tenant-<t>`
(hostname `<t>.know-me.tools` → Service `headscale:8080`, parent
`envoy-gateway-system/tenants`, section `https`). The issuer is a separate
component: `../gateway-issuer-dev` (self-signed CA chain) or
`../gateway-issuer-prod` (unvalidated ACME DNS-01 template).

`derp.know-me.tools` is never routed here. The derper has its own Service and
LoadBalancer (change `shared-derp-verify-fanout`); `derp` is a reserved tenant
name, and the admission policy rejects any tenant route claiming it.

## Prerequisites (installed separately, pinned)

Not vendored. Install in this order; the e2e harness (change
`tenant-isolation-acceptance`) does the same.

| Component | Version | Install |
|---|---|---|
| cert-manager | v1.21.3 | `helm install cert-manager cert-manager --repo https://charts.jetstack.io --version v1.21.3 -n cert-manager --create-namespace --set crds.enabled=true --wait` |
| Envoy Gateway (includes the Gateway API CRDs, v1.6.1) | v1.9.3 | `helm install eg oci://docker.io/envoyproxy/gateway-helm --version v1.9.3 -n envoy-gateway-system --create-namespace --wait` |
| Kubernetes | 1.30 or later | ValidatingAdmissionPolicy v1 is required |

The operator is built against `sigs.k8s.io/gateway-api` v1.6.3 (HTTPRoute
`gateway.networking.k8s.io/v1`), the same minor as the CRDs Envoy Gateway
v1.9.3 installs. If the CRDs are missing when the operator starts, it still
runs: tenants report `RouteReady=False` with reason `GatewayAPIUnavailable`
and HTTPRoutes are not watched until the operator restarts.

Then apply an overlay that includes this component, for example
`kubectl apply -k deploy/overlays/dev`. On the first apply the Certificate
may be created before its ClusterIssuer is ready; cert-manager retries.

## Why this configuration (task 4.1)

- headscale's reverse-proxy guide: the proxy must forward an `Upgrade` named
  `tailscale-control-protocol`, sent on a POST to `/ts2021`.
- Envoy upgrades only the types listed in the route's `upgrade_configs`;
  Envoy Gateway's default is `websocket`. `BackendTrafficPolicy.spec.httpUpgrade`
  replaces that list (Envoy Gateway `buildUpgradeConfig`), so both types are
  listed. `requestBuffer` would disable upgrades (envoyproxy/gateway#8578).
- `requestTimeout: 0s` removes Envoy's 15 s route timeout; with the listener's
  `streamIdleTimeout` set, an idle `/ts2021` stream still closes after 15 min.
- ALPN `http/1.1` only and no HTTP/3: a field report saw a shared h2/h3
  listener strip the upgrade. The tailscale client sends no ALPN.
- No `:80` listener: the client tries `http://<host>:80/ts2021` first and falls
  back to `:443` when that fails; captive-portal probes go to DERP nodes.

`controlplane/hack/spike-ts2021/` holds the manifests and procedure that prove
this with a stock headscale and a real tailscale client; the boundary run
executes it. If the upgrade fails there, the change is BLOCKED and escalated
to the operator. No other ingress controller replaces Envoy Gateway without
operator approval.

## Changing the base domain

Kustomize cannot template, so `know-me.tools` is written out where marked
`# base-domain` (`grep -rn base-domain deploy/components`). A deployment for
`example.org` adds, in its own overlay:

```yaml
patches:
  - target: {group: gateway.networking.k8s.io, kind: Gateway, name: tenants}
    patch: |
      - op: replace
        path: /spec/listeners/0/hostname
        value: "*.example.org"
  - target: {group: cert-manager.io, kind: Certificate, name: tenant-wildcard}
    patch: |
      - op: replace
        path: /spec/dnsNames
        value: ["*.example.org", "example.org"]
  - target: {group: admissionregistration.k8s.io, kind: ValidatingAdmissionPolicy, name: tenant-route-hostnames}
    patch: |
      - op: replace
        path: /spec/variables/0/expression
        value: "'example.org'"
  # with gateway-issuer-prod, also:
  - target: {group: cert-manager.io, kind: ClusterIssuer, name: tenant-wildcard}
    patch: |
      - op: replace
        path: /spec/acme/solvers/0/selector/dnsZones
        value: ["example.org"]
```

and starts the operator with `--base-domain=example.org` (patch the args in
`deploy/base/manager/deployment.yaml`). DNS: `*.example.org` points at the
`envoy-tenants` LoadBalancer; `derp.example.org` gets its own record pointing
at the derper.
