# Proposal: route-tenant-hostnames

## Why

Tailscale clients and admins reach a tenant at `https://<t>.know-me.tools`. That needs TLS and Host-based routing to the right tenant instance, including the `/ts2021` Noise upgrade (`Upgrade: tailscale-control-protocol`, `hscontrol/app.go`), which the core already serves on its main listener.

## What Changes

- Task 4.1 spike first: stock headscale behind Envoy Gateway on k3d, with a real tailscale client registering through `/ts2021`. Envoy upgrades only `websocket` by default, so a policy or EnvoyPatchPolicy may be needed. If no configuration works, the change stops and escalates to the operator; it does not silently switch to ingress-nginx (decision 4a fallback needs operator approval).
- `deploy/` gateway resources (decision 4b): GatewayClass, a shared Gateway with an HTTPS listener for `*.know-me.tools`, a wildcard Certificate, a dev self-signed CA ClusterIssuer, an unvalidated prod DNS-01 ClusterIssuer template, and the upgrade policy recorded by the spike.
- The reconciler emits one HTTPRoute per Tenant (`<t>.know-me.tools` → the tenant Service) and the Gateway's namespace selector admits only tenant namespaces.

## Capabilities

### New Capabilities

- `tenant-routing`: TLS termination and Host-based routing of tenant hostnames, including the `/ts2021` upgrade, to the matching tenant instance.

### Modified Capabilities

None.

## Impact

- New: `deploy/` gateway manifests; reconciler code for HTTPRoute.
- Cluster prerequisites: Gateway API CRDs, Envoy Gateway, cert-manager. Production DNS-01 needs a DNS provider and credentials not yet named; real DNS-01 issuance is NOT_EXERCISED this phase (G-03 amendment).
- Depends on: provision-tenant-headscale-instance. Enables: tenant-isolation-acceptance.
- Scenario support: SC-1 (health via hostname), SC-2..SC-7 (clients join through `/ts2021`).
