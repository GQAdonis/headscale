# Proposal: shared-derp-verify-fanout

## Why

Tenants share one relay to avoid a derper per tenant, but `derper -verify-client-url` points at a single URL (`docs/ref/derp.md`). A shared derper therefore either runs unverified, an open relay for any node key, or asks a control-plane endpoint that knows every tenant. Decision 7a picks the second: a deployed derper plus a `/verify` fan-out in the operator.

## What Changes

- The operator serves `POST /verify` (derper's `DERPAdmitClientRequest`/`DERPAdmitClientResponse`) and fans out concurrently to each Ready tenant's headscale `POST /verify` (`hscontrol/app.go`).
- Decision table: any explicit admit → admit (cancel outstanding calls); otherwise any timeout or error → deny (fail closed, counted in a metric); all explicit deny → deny. Bounded concurrency, per-tenant timeout, short-TTL cache for admits only.
- `deploy/` derper: Deployment (pinned derper build), cert-manager Certificate for `derp.know-me.tools`, LoadBalancer for 443/tcp and 3478/udp, `-verify-client-url` pointing at the operator (not `-verify-clients`, which checks a local tailscaled and would refuse every client), `-verify-client-url-fail-open=false`; NetworkPolicy derper → operator `/verify` and operator → tenant :8080.
- Tenant configs get a `derp.paths` DERP map containing only the `derp.know-me.tools` region, with `derp.urls` empty (public DERP map disabled); included in the renderer golden tests.
- `derp.know-me.tools` resolves to the derper (its LoadBalancer in production, its Service in e2e CoreDNS), never to the tenant Gateway.

## Capabilities

### New Capabilities

- `shared-derp`: the shared relay, its client verification fan-out across tenants, and the DERP map every tenant uses.

### Modified Capabilities

None.

## Impact

- New: operator HTTP endpoint, derper manifests in `deploy/`, DERP map rendering in the tenant config renderer.
- Security-critical: a wrong decision admits foreign nodes to the relay; reviewed in tenant-isolation-acceptance (6.3/6.4).
- Depends on: provision-tenant-headscale-instance. Enables: tenant-isolation-acceptance.
- Scenario ownership: SC-7 (task 5.2).
