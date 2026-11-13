# Proposal: provision-tenant-headscale-instance

## Why

A Tenant is only useful once its own headscale instance is running, reachable and administrable, and a node can join it with a pre-auth key. Upstream headscale needs no change for this, but it has no way to seed the first API key except `headscale apikeys create` on the instance itself (`docs/ref/api.md`), so the operator must bootstrap it.

## What Changes

- Config renderer: `server_url` `https://<t>.know-me.tools`, `dns.base_domain` `<t>.ts.know-me.tools`, the tenant's allocated prefixes, Postgres from the tenant `headscale-db` Secret via `HEADSCALE_` environment variables, metrics on `:9090`, embedded DERP disabled and the shared DERP map (content defined by shared-derp-verify-fanout). It mirrors headscale's `server_url`/`base_domain` safety rule.
- Workload: ConfigMap, PVC for the noise private key, single-replica Deployment (Recreate, non-root, pinned image digest), Service with `http` and `metrics` ports labelled `tenant=<name>`.
- Admin API key bootstrap by exec'ing `headscale apikeys create` in the tenant pod (decision 1a) into a `headscale-admin` Secret; an existing key is verified through `/api/v1` and re-minted on 401.
- Through `gen/client/v1`: create the tenant user and a single-use pre-auth key, stored in a Secret whose name (never value) is recorded in status; set `Ready`.
- `deploy/components/monitoring`: optional ServiceMonitor and scrape annotations selecting the `tenant` label (decision 6a).
- envtest reconciler tests with fake exec and an httptest `/api/v1` server, covering restart idempotence.

## Capabilities

### New Capabilities

- `tenant-instance`: the per-tenant headscale instance (configuration, workload, persistence, admin bootstrap, tenant user and pre-auth key, readiness, metrics exposure).

### Modified Capabilities

None.

## Impact

- New code in `controlplane/` (renderer, workload builder, exec bootstrap, API client usage), `deploy/components/monitoring`.
- Uses `gen/client/v1` over HTTP; no headscale core change.
- The operator needs `create` on `pods/exec` cluster-wide (risk carried from add-tenant-operator-foundation).
- Depends on: add-tenant-operator-foundation, provision-tenant-database. Enables: route-tenant-hostnames, shared-derp-verify-fanout.
- Scenario ownership: SC-1 (task 3.4), SC-9 (task 3.2), SC-10 (task 3.5).
